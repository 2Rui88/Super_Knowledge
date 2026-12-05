package httpapp

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"superknowledge/internal/ingestion"
	"superknowledge/internal/jobs"
	"superknowledge/internal/kb"
	"superknowledge/internal/run"
)

type Runs interface {
	Get(context.Context, string, string, string, string) (run.Run, error)
	Citation(context.Context, string, string, string, string) (run.CitationRecord, error)
	CitationList(context.Context, string) ([]map[string]string, error)
	Events(context.Context, string, int64) ([]run.Event, error)
}

type Knowledge interface {
	Libraries(context.Context, kb.Scope) ([]kb.Library, error)
	Chunk(context.Context, kb.Scope, string, bool) (kb.Chunk, error)
	Workbook(context.Context, kb.Scope, kb.Chunk) (kb.Workbook, error)
	Worksheet(context.Context, kb.Scope, kb.Chunk) ([]kb.ExcelRecord, error)
}

type RunJobs interface {
	Start(context.Context, run.Key, string, string, kb.Scope) (run.Run, bool, error)
	Stop(context.Context, run.Run) error
	Retry(context.Context, jobs.Job) (jobs.Job, error)
}

type BrowserSettings struct {
	IngestionPoll   time.Duration `yaml:"ingestion_poll"`
	StreamPoll      time.Duration `yaml:"stream_poll"`
	ReconnectDelay  time.Duration `yaml:"reconnect_delay"`
	ReconnectTries  int           `yaml:"reconnect_retries"`
	PDFURLLifetime  time.Duration `yaml:"pdf_url_lifetime"`
	DownloadURLLife time.Duration `yaml:"download_url_lifetime"`
}

type App struct {
	PDF             kb.PDFStore
	PDFPreview      func(context.Context, []byte, kb.PDFLocation) ([]byte, error)
	Ingestion       ingestion.Service
	Store           Runs
	Knowledge       Knowledge
	Runs            RunJobs
	Queue           *jobs.Scheduler
	Principal       run.Key
	Libraries       []string
	Token           string
	AdminToken      string
	ModelName       string
	Log             *slog.Logger
	Ping            func(context.Context) error
	StreamPoll      time.Duration
	StreamHeartbeat time.Duration
	Browser         BrowserSettings
}

//go:embed app.js
var script []byte

//go:embed styles.css
var styles []byte

//go:embed flow.js
var flowScript []byte

//go:embed vendor/markdown-it-15.0.3.min.js
var markdownScript []byte

//go:embed catalog.js
var catalogScript []byte

func (a App) Handler() http.Handler {
	mux := http.NewServeMux()
	ui, _ := json.Marshal(map[string]int64{
		"ingestionPoll":       a.Browser.IngestionPoll.Milliseconds(),
		"streamPoll":          a.Browser.StreamPoll.Milliseconds(),
		"reconnectDelay":      a.Browser.ReconnectDelay.Milliseconds(),
		"reconnectTries":      int64(a.Browser.ReconnectTries),
		"pdfURLLifetime":      a.Browser.PDFURLLifetime.Milliseconds(),
		"downloadURLLifetime": a.Browser.DownloadURLLife.Milliseconds(),
	})
	clientScript := append([]byte("const browserSettings = "+string(ui)+";\n"), script...)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { serve(w, "text/html;charset=utf-8", html) })
	mux.HandleFunc("GET /app.js", func(w http.ResponseWriter, r *http.Request) { serve(w, "text/javascript;charset=utf-8", clientScript) })
	mux.HandleFunc("GET /flow.js", func(w http.ResponseWriter, r *http.Request) { serve(w, "text/javascript;charset=utf-8", flowScript) })
	mux.HandleFunc("GET /catalog.js", func(w http.ResponseWriter, r *http.Request) { serve(w, "text/javascript;charset=utf-8", catalogScript) })
	mux.HandleFunc("GET /markdown-it.js", func(w http.ResponseWriter, r *http.Request) {
		serve(w, "text/javascript;charset=utf-8", markdownScript)
	})
	mux.HandleFunc("GET /styles.css", func(w http.ResponseWriter, r *http.Request) { serve(w, "text/css;charset=utf-8", styles) })
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := a.Ping(r.Context()); err != nil {
			respond(w, 503, map[string]string{"status": "unavailable"})
			return
		}
		respond(w, 200, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/knowledge-bases", a.authorize(a.libraries))
	mux.HandleFunc("GET /api/knowledge-bases/{library}/documents", a.authorize(a.catalogDocuments))
	mux.HandleFunc("GET /api/knowledge-bases/{library}/documents/{document}/chunks", a.authorize(a.catalogChunks))
	mux.HandleFunc("PUT /api/knowledge-bases/{library}/workbooks/{document}", a.authorize(a.uploadWorkbook))
	mux.HandleFunc("GET /api/knowledge-bases/{library}/pdfs/{document}/original", a.authorize(a.pdfOriginal))
	mux.HandleFunc("POST /api/knowledge-bases/{library}/pdfs", a.authorize(a.uploadPDF))
	mux.HandleFunc("PUT /api/knowledge-bases/{library}/word/{document}", a.authorize(a.uploadWord))
	mux.HandleFunc("GET /api/knowledge-bases/{library}/ingestions/{id}", a.authorize(a.ingestionStatus))
	mux.HandleFunc("POST /api/knowledge-bases/{library}/ingestions/{id}/retry", a.authorize(a.retryIngestion))
	mux.HandleFunc("POST /api/knowledge-bases/{library}/ingestions/{id}/cancel", a.authorize(a.cancelIngestion))
	mux.HandleFunc("GET /api/admin/queues", a.authorizeAdmin(a.queueStatus))
	mux.HandleFunc("GET /api/admin/jobs", a.authorizeAdmin(a.deadJobs))
	mux.HandleFunc("POST /api/admin/jobs/{id}/retry", a.authorizeAdmin(a.retryJob))
	mux.HandleFunc("POST /api/sessions/{session_id}/agent-runs", a.authorize(a.start))
	mux.HandleFunc("GET /api/agent-runs/{id}", a.authorize(a.get))
	mux.HandleFunc("GET /api/agent-runs/{id}/events", a.authorize(a.events))
	mux.HandleFunc("POST /api/agent-runs/{id}/stop", a.authorize(a.stop))
	mux.HandleFunc("GET /api/citations/{id}", a.authorize(a.citation))
	return mux
}

func serve(w http.ResponseWriter, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob:; frame-src 'self' blob:; object-src 'none'; frame-ancestors 'none'; base-uri 'none'")
	_, _ = w.Write(data)
}

func (a App) authorize(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if a.Token != "" && (!ok || subtle.ConstantTimeCompare([]byte(a.Token), []byte(token)) != 1) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			respond(w, 401, map[string]string{"error": "需要有效的访问令牌。"})
			return
		}
		next(w, r)
	}
}

func (a App) baseScope() kb.Scope {
	return kb.Scope{Tenant: a.Principal.Tenant, Libraries: a.Libraries}
}

func (a App) libraries(w http.ResponseWriter, r *http.Request) {
	libs, err := a.Knowledge.Libraries(r.Context(), a.baseScope())
	if err != nil {
		a.failure(w, err)
		return
	}
	respond(w, 200, map[string]any{"libraries": libs, "model": a.ModelName})
}

type startRequest struct {
	Question  string   `json:"question"`
	ClientID  string   `json:"client_request_id"`
	Libraries []string `json:"knowledge_base_ids"`
	Documents []string `json:"document_ids"`
	Tags      []string `json:"tags"`
}

var validID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func (a App) start(w http.ResponseWriter, r *http.Request) {
	var req startRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || decoder.Decode(new(any)) != io.EOF {
		respond(w, 400, map[string]string{"error": "请求体必须是有效 JSON。"})
		return
	}
	req.Question = strings.TrimSpace(req.Question)
	key := a.Principal
	key.Session = r.PathValue("session_id")
	if !validID.MatchString(key.Session) || !validID.MatchString(req.ClientID) || req.Question == "" ||
		utf8.RuneCountInString(req.Question) > 16_000 || len(req.Libraries) > 10 || len(req.Documents) > 100 || len(req.Tags) > 20 {
		respond(w, 400, map[string]string{"error": "请检查问题、会话 ID、请求 ID 和资料范围。"})
		return
	}
	scope, err := a.baseScope().NarrowLibraries(req.Libraries)
	if err != nil {
		a.failure(w, err)
		return
	}
	scope.Documents, scope.Tags = req.Documents, req.Tags
	running, created, err := a.Runs.Start(r.Context(), key, req.ClientID, req.Question, scope)
	if err != nil {
		a.failure(w, err)
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusAccepted
	}
	respond(w, code, running)
}

func (a App) authRun(ctx context.Context, id string) (run.Run, error) {
	r, err := a.Store.Get(ctx, id, a.Principal.Tenant, a.Principal.Actor, a.Principal.Agent)
	if err != nil {
		return r, err
	}
	if !a.baseScope().AllowsLibraries(r.Scope.Tenant, r.Scope.Libraries) {
		return run.Run{}, run.ErrNotFound
	}
	return r, nil
}

func (a App) get(w http.ResponseWriter, r *http.Request) {
	current, err := a.authRun(r.Context(), r.PathValue("id"))
	if err != nil {
		a.failure(w, err)
		return
	}
	refs, err := a.Store.CitationList(r.Context(), current.ID)
	if err != nil {
		a.failure(w, err)
		return
	}
	respond(w, 200, struct {
		run.Run
		Citations []map[string]string `json:"citations"`
	}{current, refs})
}

func (a App) stop(w http.ResponseWriter, r *http.Request) {
	current, err := a.authRun(r.Context(), r.PathValue("id"))
	if err != nil {
		a.failure(w, err)
		return
	}
	if !current.Done() {
		err = a.Runs.Stop(r.Context(), current)
		if err != nil && !errors.Is(err, run.ErrTerminal) {
			a.failure(w, err)
			return
		}
		current, err = a.authRun(r.Context(), current.ID)
		if err != nil {
			a.failure(w, err)
			return
		}
	}
	respond(w, 200, current)
}

func (a App) citation(w http.ResponseWriter, r *http.Request) {
	record, err := a.Store.Citation(r.Context(), r.PathValue("id"), a.Principal.Tenant, a.Principal.Actor, a.Principal.Agent)
	if err != nil {
		a.failure(w, err)
		return
	}
	scope := record.Scope.IntersectLibraries(a.baseScope())
	chunk, err := a.Knowledge.Chunk(r.Context(), scope, record.Chunk, false)
	if err != nil {
		a.failure(w, err)
		return
	}
	if (r.URL.Query().Get("view") == "pdf" || r.URL.Query().Get("view") == "page") && chunk.PDF != nil {
		a.pdfSource(w, r, scope, chunk)
		return
	}
	if view := r.URL.Query().Get("view"); view != "" && chunk.Sheet != "" {
		a.workbookSource(w, r, scope, chunk, view)
		return
	}
	if view := r.URL.Query().Get("view"); view != "" && chunk.Word != nil {
		a.wordSource(w, r, scope, chunk, view)
		return
	}
	// The cited flow nodes ride along so a later client can highlight them; the chunk shape is unchanged.
	respond(w, 200, struct {
		kb.Chunk
		CitationNodes []string `json:"citation_nodes"`
		CitationEdges []string `json:"citation_edges"`
	}{chunk, nonNil(record.Nodes), nonNil(record.Edges)})
}

func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func (a App) events(w http.ResponseWriter, r *http.Request) {
	current, err := a.authRun(r.Context(), r.PathValue("id"))
	if err != nil {
		a.failure(w, err)
		return
	}
	cursor := r.Header.Get("Last-Event-ID")
	if cursor == "" {
		cursor = r.URL.Query().Get("after")
	}
	var after int64
	if cursor != "" {
		after, err = strconv.ParseInt(cursor, 10, 64)
		if err != nil || after < 0 {
			respond(w, 400, map[string]string{"error": "事件游标无效。"})
			return
		}
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		respond(w, 500, map[string]string{"error": "当前服务器不支持事件流。"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream;charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()
	tick := time.NewTicker(a.StreamPoll)
	ping := time.NewTicker(a.StreamHeartbeat)
	defer tick.Stop()
	defer ping.Stop()
	for {
		events, err := a.Store.Events(r.Context(), current.ID, after)
		if err != nil {
			return
		}
		for _, event := range events {
			if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", event.Sequence, event.Kind, event.Data); err != nil {
				return
			}
			after = event.Sequence
			flusher.Flush()
			if event.Kind == "complete" || event.Kind == "error" || event.Kind == "stopped" {
				return
			}
		}
		if len(events) == 0 {
			latest, err := a.authRun(r.Context(), current.ID)
			if err != nil || latest.Done() && after >= latest.Sequence {
				return
			}
		}
		if len(events) == 128 {
			continue
		}
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (a App) failure(w http.ResponseWriter, err error) {
	code, msg := 500, "服务暂时无法处理请求。"
	switch {
	case errors.Is(err, run.ErrNotFound):
		code, msg = 404, "记录不存在或不可访问。"
	case errors.Is(err, kb.ErrForbidden):
		code, msg = 403, "当前无权访问所选资料。"
	case errors.Is(err, run.ErrActive):
		code, msg = 409, "这个会话已有一条正在生成的回答。"
	default:
		a.Log.Error("http request failed", "error", err)
	}
	respond(w, code, map[string]string{"error": msg})
}

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json;charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
