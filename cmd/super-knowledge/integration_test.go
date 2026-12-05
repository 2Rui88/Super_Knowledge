package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"superknowledge/config"
	"superknowledge/internal/agent"
	"superknowledge/internal/corpus"
	"superknowledge/internal/db"
	"superknowledge/internal/demo"
	"superknowledge/internal/httpapp"
	"superknowledge/internal/ingestion"
	"superknowledge/internal/jobs"
	"superknowledge/internal/kb"
	"superknowledge/internal/memory"
	"superknowledge/internal/model"
	"superknowledge/internal/postgres"
	"superknowledge/internal/rediscache"
	"superknowledge/internal/run"
	"superknowledge/internal/worker"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

type testEnv struct {
	ctx       context.Context
	knowledge kb.Service
	sql       postgres.Runs
	memory    memory.Store
	redis     *redis.Client
	principal run.Key
	settings  config.Settings
	pdfReader kb.PDFReader
	pdfVision kb.PDFVision
}

func integrationEnv(t *testing.T) testEnv {
	t.Helper()
	url := os.Getenv("SK_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set SK_TEST_DATABASE_URL to run the PostgreSQL integration tests")
	}
	settings, err := config.Defaults()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var cache *redis.Client
	if url := os.Getenv("SK_TEST_REDIS_URL"); url != "" {
		options, err := redis.ParseURL(url)
		if err != nil {
			t.Fatal(err)
		}
		options.ContextTimeoutEnabled = true
		cache = redis.NewClient(options)
		t.Cleanup(func() { _ = cache.Close() })
		if err := cache.Ping(ctx).Err(); err != nil {
			t.Fatal(err)
		}
	}
	principal := run.Key{Tenant: "test-" + run.ID(), Actor: "test-user", Agent: "test-agent"}
	store := postgres.Runs{Pool: pool}
	history := memory.Store{History: store, Settings: settings.Memory}
	if cache != nil {
		history.Cache = rediscache.Cache{Client: cache, Timeout: settings.Redis.OperationTimeout, HistoryTTL: settings.Redis.HistoryTTL, SummaryTTL: settings.Redis.SummaryTTL}
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, query := range []string{
			"DELETE FROM sk_dead_letters WHERE job_id IN (SELECT id FROM sk_jobs WHERE tenant=$1)",
			"DELETE FROM kb_uploads WHERE tenant=$1",
			"DELETE FROM sk_jobs WHERE tenant=$1",
			"DELETE FROM sk_citations WHERE tenant=$1",
			"DELETE FROM sk_history WHERE tenant=$1",
			"DELETE FROM sk_events WHERE run_id IN (SELECT id FROM sk_runs WHERE tenant=$1)",
			"DELETE FROM sk_steps WHERE run_id IN (SELECT id FROM sk_runs WHERE tenant=$1)",
			"DELETE FROM sk_runs WHERE tenant=$1",
			"DELETE FROM sk_sessions WHERE tenant=$1",
			"DELETE FROM kb_index_entries WHERE tenant_id=$1",
			"DELETE FROM kb_chunks WHERE tenant_id=$1",
			"DELETE FROM kb_documents WHERE tenant_id=$1",
			"DELETE FROM kb_libraries WHERE tenant_id=$1",
		} {
			if _, err := pool.Exec(cleanup, query, principal.Tenant); err != nil {
				t.Error(err)
			}
		}
	})
	return testEnv{ctx: ctx, sql: store, memory: history, redis: cache, principal: principal,
		settings: settings, knowledge: kb.Service{Repository: postgres.Knowledge{Pool: pool}, Embedder: demo.Embedder{}, Settings: settings.Knowledge}}
}

func (e testEnv) seed(t *testing.T) {
	t.Helper()
	dir := filepath.Join("..", "..", "testdata", "knowledge")
	items, err := corpus.Ingest(e.ctx, directIngest{e.knowledge, postgres.Knowledge{Pool: e.sql.Pool}}, e.knowledge.Embedder.ID(), e.principal.Tenant, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 6 || items[0].Chunks != 6 || items[0].IndexRows != 7 {
		t.Fatalf("unexpected corpus: %+v", items)
	}
}

func (e testEnv) search(t *testing.T, libs []string, query, mode string) kb.SearchResult {
	t.Helper()
	result, err := e.knowledge.Search(e.ctx, kb.Scope{Tenant: e.principal.Tenant, Libraries: libs}, kb.SearchArgs{Query: query, Mode: mode})
	if err != nil {
		t.Fatalf("search %q: %v (%+v)", query, err, result)
	}
	return result
}

type failingEmbedder struct{ demo.Embedder }

func (failingEmbedder) Embed(context.Context, []string) ([][]float32, error) {
	return nil, errors.New("test embedding failure")
}

func TestPostgresRetrieval(t *testing.T) {
	e := integrationEnv(t)
	e.seed(t)
	dual := e.search(t, []string{"finance"}, "境内差旅 餐费 报销上限 计算口径", "hybrid")
	if len(dual.Branches) != 1 || dual.Branches[0].TopK != 150 ||
		dual.Branches[0].VectorHits == 0 || dual.Branches[0].KeywordHits == 0 || len(dual.Results) == 0 {
		t.Fatalf("dual retrievers did not run: %+v", dual)
	}
	if !strings.Contains(dual.Results[0].Body, "500 元") {
		t.Fatalf("unexpected first result: %+v", dual.Results[0])
	}
	ids := map[string]bool{}
	for _, hit := range dual.Results {
		if ids[hit.ID] || strings.Contains(hit.Body, "9999") {
			t.Fatalf("duplicate or unauthorized result: %+v", hit)
		}
		ids[hit.ID] = true
	}
	grouped := e.search(t, []string{"finance", "product"}, "报销", "hybrid")
	if len(grouped.Branches) != 1 || grouped.Branches[0].TopK != 300 || grouped.Branches[0].Hydrated > 30 {
		t.Fatalf("incorrect grouped topK: %+v", grouped.Branches)
	}
	keyword := e.search(t, []string{"product"}, "ERR_4012", "keyword")
	if len(keyword.Results) == 0 || !strings.Contains(keyword.Results[0].Body, "ERR_4012") || keyword.Branches[0].VectorHits != 0 {
		t.Fatalf("wrong keyword recall: %+v", keyword)
	}
	semantic := e.search(t, []string{"finance"}, "伙食费用封顶", "semantic")
	if len(semantic.Results) == 0 || semantic.Branches[0].VectorHits == 0 || semantic.Branches[0].KeywordHits != 0 ||
		!strings.Contains(semantic.Results[0].Body, "500 元") {
		t.Fatalf("semantic recall missed the paraphrase: %+v", semantic)
	}
	fallback := e.search(t, []string{"operations"}, "物流", "semantic")
	if len(fallback.Fallbacks) == 0 || len(fallback.Results) == 0 || fallback.Branches[0].VectorHits != 0 {
		t.Fatalf("single-index fallback missing: %+v", fallback)
	}
	miss := e.search(t, []string{"product"}, "长颈鹿", "keyword")
	if len(miss.Results) != 0 || len(miss.Failures) != 0 {
		t.Fatalf("expected a successful empty result: %+v", miss)
	}
	scope := kb.Scope{Tenant: e.principal.Tenant, Libraries: []string{"finance"}}
	if _, err := e.knowledge.Search(e.ctx, scope, kb.SearchArgs{Query: "报销", LibraryIDs: []string{"restricted"}}); !errors.Is(err, kb.ErrForbidden) {
		t.Fatalf("explicit forbidden scope: %v", err)
	}
	invalid := e.knowledge
	invalid.Embedder = failingEmbedder{}
	partial, err := invalid.Search(e.ctx, scope, kb.SearchArgs{Query: "报销", Mode: "hybrid"})
	if err != nil || len(partial.Failures) != 1 || len(partial.Fallbacks) != 1 || len(partial.Results) == 0 {
		t.Fatalf("embedding fault did not retain keyword hits: %+v %v", partial, err)
	}
	if result, err := invalid.Search(e.ctx, scope, kb.SearchArgs{Query: "报销", Mode: "semantic"}); !errors.Is(err, kb.ErrSearch) || len(result.Failures) == 0 {
		t.Fatalf("expected failed semantic request: %+v %v", result, err)
	}
	scope.Documents = []string{"international-travel"}
	scope.Tags = []string{"差旅"}
	empty, err := e.knowledge.Search(e.ctx, scope, kb.SearchArgs{Query: "差旅", Mode: "keyword"})
	if err != nil || len(empty.Results) != 0 {
		t.Fatalf("tag and document constraints were not intersected: %+v %v", empty, err)
	}
	scope.Documents, scope.Tags = nil, nil
	old := dual.Results[0].Chunk
	document := kb.Document{ID: "travel-policy", Library: "finance", Title: "差旅报销制度",
		Markdown: "## 餐费\n\n餐费报销上限改为 550 元。", Tags: []string{"差旅"}}
	published, err := e.publish(t, e.knowledge, scope.Tenant, document)
	if err != nil {
		t.Fatal(err)
	}
	updated := e.search(t, []string{"finance"}, "餐费报销上限", "keyword")
	if len(updated.Results) == 0 || !strings.Contains(updated.Results[0].Body, "550 元") {
		t.Fatalf("the new version is not searchable: %+v", updated)
	}
	if _, err := e.knowledge.ReadAround(e.ctx, scope, old.ID, 1); !errors.Is(err, kb.ErrForbidden) {
		t.Fatalf("a stale chunk was accepted as current: %v", err)
	}
	prior, err := e.knowledge.Chunk(e.ctx, scope, old.ID, false)
	if err != nil || !strings.Contains(prior.Body, "500 元") {
		t.Fatalf("old citation was not retained: %+v %v", prior, err)
	}
	reconfigured := e.knowledge
	reconfigured.Settings.ChunkRunes = 12
	rechunked, err := e.publish(t, reconfigured, scope.Tenant, document)
	if err != nil || rechunked.Version == published.Version || rechunked.Chunks <= published.Chunks {
		t.Fatalf("chunking configuration did not produce a distinct layout: %+v %v", rechunked, err)
	}
	restored, err := e.publish(t, e.knowledge, scope.Tenant, document)
	if err != nil || restored != published {
		t.Fatalf("returning to the original configuration changed the prior version: %+v %v", restored, err)
	}
}

type httpEvent struct {
	ID   int64
	Kind string
	Data json.RawMessage
}

func (e testEnv) app(t *testing.T, work bool) *httptest.Server {
	t.Helper()
	return e.appWithModel(t, work, demo.Model{})
}

func (e testEnv) appWithModel(t *testing.T, work bool, chat model.Chat) *httptest.Server {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	libs := []string{"finance", "product", "operations"}
	settings := e.settings.Queues
	settings.DeliveryInterval = 100 * time.Millisecond
	settings.ReconcileInterval = 500 * time.Millisecond
	for name, pool := range settings.Pools {
		queues := make(map[string]int)
		for queue, weight := range pool.Queues {
			queues[e.principal.Tenant+"-"+queue] = weight
		}
		pool.Queues = queues
		settings.Pools[name] = pool
	}
	for kind, task := range settings.Tasks {
		task.Queue = e.principal.Tenant + "-" + task.Queue
		settings.Tasks[kind] = task
	}
	queue := e.queue(t, settings, logger)
	workers := worker.Worker{Queue: queue, Principal: e.principal, Libraries: libs, Log: logger, Runs: e.sql,
		Executor:       agent.Engine{Chat: chat, Knowledge: e.knowledge, History: e.memory, Recorder: e.sql, Settings: e.settings.Agent},
		CacheCommitted: e.memory.CacheCommitted, SummaryThreshold: e.settings.Memory.SummaryThreshold,
		RefreshSummary: func(ctx context.Context, k run.Key) (bool, error) {
			return e.memory.Refresh(ctx, k, chat, agent.SummaryPrompt)
		}}
	workers.Register()
	store := postgres.Knowledge{Pool: e.sql.Pool}
	imports := ingestion.Service{Queue: queue, Knowledge: e.knowledge, Store: store, PDF: kb.PDFPipeline{
		Reader: e.pdfReader, Vision: e.pdfVision, Embedder: e.knowledge.Embedder,
	}}
	imports.Register()
	if work {
		stop, err := queue.Start(e.ctx, e.pdfVision != nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(stop)
	}
	app := httpapp.App{Store: e.sql, Knowledge: e.knowledge, Runs: workers, Queue: queue, Ingestion: imports, PDF: store, Principal: e.principal,
		Libraries: libs, Token: "integration-test-token", ModelName: "demo", Log: logger, Ping: e.sql.Pool.Ping, StreamPoll: e.settings.HTTP.StreamPoll, StreamHeartbeat: e.settings.HTTP.StreamHeartbeat}
	server := httptest.NewServer(app.Handler())
	t.Cleanup(server.Close)
	return server
}

func (e testEnv) queue(t *testing.T, settings jobs.Settings, logger *slog.Logger) *jobs.Scheduler {
	t.Helper()
	url := os.Getenv("SK_TEST_QUEUE_REDIS_URL")
	if url == "" {
		url = os.Getenv("SK_TEST_REDIS_URL")
	}
	if url == "" {
		t.Skip("set SK_TEST_REDIS_URL to run queue-backed integration tests")
	}
	queue, err := jobs.New(e.sql.Pool, url, settings, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(queue.Close)
	return queue
}

func send(t *testing.T, ctx context.Context, method, path string, body any, headers map[string]string, authorized bool) (int, io.ReadCloser) {
	t.Helper()
	var input io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		input = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, path, input)
	if err != nil {
		t.Fatal(err)
	}
	if authorized {
		req.Header.Set("Authorization", "Bearer integration-test-token")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	reply, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return reply.StatusCode, reply.Body
}

func readJSON(t *testing.T, body io.ReadCloser, dst any) {
	t.Helper()
	defer body.Close()
	if err := json.NewDecoder(body).Decode(dst); err != nil {
		t.Fatal(err)
	}
}

func start(t *testing.T, e testEnv, url, session, requestID, question string) (run.Run, int) {
	t.Helper()
	status, body := send(t, e.ctx, "POST", url+"/api/sessions/"+session+"/agent-runs",
		map[string]any{"question": question, "client_request_id": requestID}, nil, true)
	var r run.Run
	readJSON(t, body, &r)
	return r, status
}

func events(t *testing.T, e testEnv, url, id string, cursor int64) []httpEvent {
	t.Helper()
	status, body := send(t, e.ctx, "GET", url+"/api/agent-runs/"+id+"/events", nil,
		map[string]string{"Last-Event-ID": strconv.FormatInt(cursor, 10)}, true)
	defer body.Close()
	if status != 200 {
		t.Fatalf("SSE status %d", status)
	}
	var stream []httpEvent
	var next httpEvent
	scanner := bufio.NewScanner(body)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "id: "):
			next.ID, _ = strconv.ParseInt(line[4:], 10, 64)
		case strings.HasPrefix(line, "event: "):
			next.Kind = line[7:]
		case strings.HasPrefix(line, "data: "):
			next.Data = []byte(line[6:])
		case line == "" && next.ID > 0:
			if next.ID != cursor+1 || !json.Valid(next.Data) {
				t.Fatalf("invalid event sequence: %+v, after %d", next, cursor)
			}
			stream = append(stream, next)
			cursor = next.ID
			next = httpEvent{}
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return stream
}

type finalEvent struct {
	Status    string
	Answer    string
	Citations []map[string]string
}

func completion(t *testing.T, stream []httpEvent) finalEvent {
	t.Helper()
	if len(stream) == 0 || stream[len(stream)-1].Kind != "complete" {
		t.Fatalf("run did not complete: %+v", stream)
	}
	var final finalEvent
	if err := json.Unmarshal(stream[len(stream)-1].Data, &final); err != nil {
		t.Fatal(err)
	}
	return final
}

func TestAgentHTTPKnowledgeChain(t *testing.T) {
	e := integrationEnv(t)
	e.seed(t)
	app := e.app(t, true)
	r, status := start(t, e, app.URL, "trip", "request-one", "报销上限是多少？")
	if status != 202 || r.ID == "" {
		t.Fatalf("expected queued run: %d %+v", status, r)
	}
	stream := events(t, e, app.URL, r.ID, 0)
	final := completion(t, stream)
	if !strings.Contains(final.Answer, "每人每天 500 元") || len(final.Citations) != 2 {
		t.Fatalf("answer did not combine indexed amount and adjacent scope: %+v", final)
	}
	var sizes []int
	for _, event := range stream {
		if event.Kind != "model_round" {
			continue
		}
		var round struct{ Messages int }
		if err := json.Unmarshal(event.Data, &round); err != nil {
			t.Fatal(err)
		}
		sizes = append(sizes, round.Messages)
	}
	if !reflect.DeepEqual(sizes, []int{2, 4, 6}) {
		t.Fatalf("message counts: %v", sizes)
	}
	steps, err := e.sql.Steps(e.ctx, r.ID)
	if err != nil || len(steps) != 2 || steps[0].Call.Function.Name != "search_knowledge" || steps[1].Call.Function.Name != "read_document" {
		t.Fatalf("unexpected persisted steps: %+v %v", steps, err)
	}
	latest, err := e.sql.Get(e.ctx, r.ID, e.principal.Tenant, e.principal.Actor, e.principal.Agent)
	if err != nil || latest.Answer != final.Answer || latest.Status != "completed" || latest.Usage.Requests != 3 {
		t.Fatalf("completion was not saved before notification: %+v %v", latest, err)
	}
	var sources []kb.Chunk
	for _, ref := range final.Citations {
		status, body := send(t, e.ctx, "GET", app.URL+"/api/citations/"+ref["id"], nil, nil, true)
		var chunk kb.Chunk
		readJSON(t, body, &chunk)
		if status != 200 || chunk.StartLine <= 0 {
			t.Fatalf("citation broken: %d %+v", status, chunk)
		}
		sources = append(sources, chunk)
	}
	if !strings.Contains(sources[0].Body, "500 元") || !strings.Contains(sources[1].Body, "每人每天") ||
		sources[1].Ordinal != sources[0].Ordinal+1 || sources[0].Version != sources[1].Version {
		t.Fatalf("citations did not resolve to adjacent source passages: %+v", sources)
	}
	resumed := events(t, e, app.URL, r.ID, stream[len(stream)-2].ID)
	if len(resumed) != 1 || resumed[0].Kind != "complete" {
		t.Fatalf("stream replay: %+v", resumed)
	}
	same, status := start(t, e, app.URL, "trip", "request-one", "报销上限是多少？")
	if status != 200 || same.ID != r.ID {
		t.Fatalf("idempotency lost: %d %+v", status, same)
	}

	r, _ = start(t, e, app.URL, "trip", "request-two", "只看上海出差")
	completion(t, events(t, e, app.URL, r.ID, 0))
	r, _ = start(t, e, app.URL, "trip", "request-three", "那住宿呢？")
	hotel := completion(t, events(t, e, app.URL, r.ID, 0))
	if !strings.Contains(hotel.Answer, "上海") || !strings.Contains(hotel.Answer, "850 元") || strings.Contains(hotel.Answer, "650 元") {
		t.Fatalf("follow-up lost the Shanghai scope: %+v", hotel)
	}
	status, body := send(t, e.ctx, "POST", app.URL+"/api/sessions/trip/agent-runs",
		map[string]any{"question": "草案", "client_request_id": "blocked", "knowledge_base_ids": []string{"restricted"}}, nil, true)
	body.Close()
	if status != 403 {
		t.Fatalf("API accepted unauthorized library: %d", status)
	}
	status, body = send(t, e.ctx, "GET", app.URL+"/api/agent-runs/"+r.ID, nil, nil, false)
	body.Close()
	if status != 401 {
		t.Fatalf("API accepted missing token: %d", status)
	}
	t.Logf("retrieval steps=%d, model messages=%v, answer=%s, follow-up=%s", len(steps), sizes, final.Answer, hotel.Answer)
}

func TestShortMemoryWindowAndSummary(t *testing.T) {
	e := integrationEnv(t)
	if e.redis == nil {
		t.Skip("set SK_TEST_REDIS_URL to verify the Redis window")
	}
	key := e.principal
	key.Session = "memory"
	scope := kb.Scope{Tenant: e.principal.Tenant, Libraries: []string{"finance"}}
	encoded, _ := json.Marshal(key)
	hash := sha256.Sum256(encoded)
	prefix := "sk:memory:{" + hex.EncodeToString(hash[:]) + "}"
	t.Cleanup(func() {
		_ = e.redis.Del(context.Background(), prefix+":messages", prefix+":revision", prefix+":summary").Err()
	})
	for i := 0; i < 10; i++ {
		var records []run.Record
		err := pgx.BeginFunc(e.ctx, e.sql.Pool, func(tx pgx.Tx) error {
			queued, _, err := e.sql.StartTx(e.ctx, tx, key, fmt.Sprintf("m-%d", i), "记录上海出差", scope)
			if err != nil {
				return err
			}
			records, err = e.sql.FinishTx(e.ctx, tx, queued, run.Outcome{Status: "completed", History: []model.Message{
				{Role: "user", Content: fmt.Sprintf("上海出差条件 %d %s", i, strings.Repeat("信息", 20))},
				{Role: "assistant", Content: strings.Repeat("需要核对适用范围。", 16)},
			}})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		e.memory.CacheCommitted(e.ctx, key, records)
	}
	if size := e.redis.LLen(e.ctx, prefix+":messages").Val(); size != 20 {
		t.Fatalf("Redis had %d history entries", size)
	}
	var summary run.Summary
	if changed, err := e.memory.Refresh(e.ctx, key, demo.Model{}, agent.SummaryPrompt); err != nil || !changed {
		t.Fatalf("summary failed at the threshold: %v %v", changed, err)
	}
	summary, err := e.sql.Summary(e.ctx, key)
	if err != nil || summary.Through != 20 || !strings.Contains(summary.Text, "上海") {
		t.Fatalf("summary: %+v %v", summary, err)
	}
	if err := e.redis.Del(e.ctx, prefix+":messages").Err(); err != nil {
		t.Fatal(err)
	}
	window, err := e.memory.Load(e.ctx, key, 600)
	if err != nil || len(window.Messages) == 0 || window.Summary == "" || len(window.Messages) >= 20 {
		t.Fatalf("DB-backed window did not use the overflow summary: %+v %v", window, err)
	}
	if size := e.redis.LLen(e.ctx, prefix+":messages").Val(); size != 20 {
		t.Fatalf("Redis cache was not rebuilt: %d", size)
	}
	full, err := e.memory.Load(e.ctx, key, e.settings.Memory.HistoryTokens)
	if err != nil || len(full.Messages) != 20 || full.Summary != "" {
		t.Fatalf("small history should return original messages: %+v %v", full, err)
	}
}

func TestStopQueuedRunAndReplay(t *testing.T) {
	e := integrationEnv(t)
	app := e.app(t, false)
	r, status := start(t, e, app.URL, "stop", "first", "这一轮会停止")
	if status != 202 {
		t.Fatal(status)
	}
	_, blocked := start(t, e, app.URL, "stop", "second", "第二条")
	if blocked != 409 {
		t.Fatal(blocked)
	}
	status, body := send(t, e.ctx, "POST", app.URL+"/api/agent-runs/"+r.ID+"/stop", nil, nil, true)
	var stopped run.Run
	readJSON(t, body, &stopped)
	if status != 200 || stopped.Status != "stopped" {
		t.Fatalf("stop: %d %+v", status, stopped)
	}
	stream := events(t, e, app.URL, r.ID, 0)
	if len(stream) != 1 || stream[0].Kind != "stopped" {
		t.Fatalf("stop event: %+v", stream)
	}
}

func TestCompletedRunQueuesSummary(t *testing.T) {
	e := integrationEnv(t)
	e.settings.Memory.SummaryThreshold = 2
	e.memory.Settings.SummaryThreshold = 2
	e.seed(t)
	api := e.app(t, true)
	r, status := start(t, e, api.URL, "queued-summary", "first", "上海出差报销上限是多少？")
	if status != http.StatusAccepted {
		t.Fatalf("run HTTP %d", status)
	}
	key := e.principal
	key.Session = "queued-summary"
	for {
		summary, err := e.sql.Summary(e.ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if summary.Through >= 2 {
			var staged bool
			err := e.sql.Pool.QueryRow(e.ctx, `SELECT EXISTS(SELECT 1 FROM sk_jobs
				WHERE tenant=$1 AND kind='summary.refresh' AND payload->>'Session'=$2)`, key.Tenant, key.Session).Scan(&staged)
			if err != nil || !staged {
				t.Fatalf("summary was not staged: %t, %v", staged, err)
			}
			return
		}
		select {
		case <-e.ctx.Done():
			t.Fatalf("summary was not refreshed for run %s: %v", r.ID, e.ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

type scriptModel func(context.Context, model.Request, func(string) error) (model.Response, error)

func (s scriptModel) Complete(ctx context.Context, req model.Request, emit func(string) error) (model.Response, error) {
	return s(ctx, req, emit)
}

func repeatSearch() model.Response {
	return model.Response{Finish: "tool_calls", Calls: []model.ToolCall{
		{Type: "function", ID: "call_" + run.ID(), Function: model.FunctionCall{
			Name: "search_knowledge", Arguments: `{"query":"餐费报销上限","mode":"keyword","limit":1}`,
		}},
	}}
}

func TestAgentRoundLimitAndCitationRepair(t *testing.T) {
	e := integrationEnv(t)
	e.seed(t)
	chat := scriptModel(func(_ context.Context, req model.Request, _ func(string) error) (model.Response, error) {
		if req.Purpose == "summary" {
			return model.Response{Text: "短期摘要", Finish: "stop"}, nil
		}
		repair := strings.Contains(req.Messages[1].Content, "校验引用")
		if req.Purpose == "final" || req.Purpose == "repair" {
			if len(req.Tools) != 0 {
				return model.Response{}, errors.New("a finishing request exposed tools")
			}
			return model.Response{Text: `可查到餐费报销上限为 500 元。<ref id="chunk://1"/>`, Finish: "stop"}, nil
		}
		if repair && len(req.Messages) > 2 {
			return model.Response{Text: `餐费报销上限为 500 元。<ref id="chunk://999"/>`, Finish: "stop"}, nil
		}
		return repeatSearch(), nil
	})
	app := e.appWithModel(t, true, chat)
	r, _ := start(t, e, app.URL, "limit", "one", "检索直到轮数上限")
	stream := events(t, e, app.URL, r.ID, 0)
	final := completion(t, stream)
	if len(final.Citations) != 1 {
		t.Fatalf("round-limit final answer: %+v", final)
	}
	var stages []string
	for _, event := range stream {
		if event.Kind == "model_round" {
			var stage struct{ Purpose string }
			if err := json.Unmarshal(event.Data, &stage); err != nil {
				t.Fatal(err)
			}
			stages = append(stages, stage.Purpose)
		}
	}
	if !reflect.DeepEqual(stages, []string{"agent", "agent", "agent", "agent", "agent", "final"}) {
		t.Fatalf("round limit stages: %v", stages)
	}
	r, _ = start(t, e, app.URL, "repair", "two", "校验引用")
	stream = events(t, e, app.URL, r.ID, 0)
	final = completion(t, stream)
	if len(final.Citations) != 1 || strings.Contains(final.Answer, "chunk://999") {
		t.Fatalf("the invalid citation was not repaired: %+v", final)
	}
	stages = nil
	for _, event := range stream {
		if event.Kind == "model_round" {
			var stage struct{ Purpose string }
			if err := json.Unmarshal(event.Data, &stage); err != nil {
				t.Fatal(err)
			}
			stages = append(stages, stage.Purpose)
		}
	}
	if !reflect.DeepEqual(stages, []string{"agent", "agent", "repair"}) {
		t.Fatalf("citation repair stages: %v", stages)
	}
}
