package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"time"

	"superknowledge/internal/agent"
	"superknowledge/internal/db"
	"superknowledge/internal/demo"
	"superknowledge/internal/httpapp"
	"superknowledge/internal/kb"
	"superknowledge/internal/memory"
	"superknowledge/internal/model"
	"superknowledge/internal/provider"
	"superknowledge/internal/run"

	"github.com/redis/go-redis/v9"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := execute(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func env(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func split(value string) []string {
	var out []string
	for _, raw := range strings.Split(value, ",") {
		item := strings.TrimSpace(raw)
		if item != "" && !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}

func positive(key string, def int) (int, error) {
	value := os.Getenv(key)
	if value == "" {
		return def, nil
	}
	number, err := strconv.Atoi(value)
	if err != nil || number <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", key)
	}
	return number, nil
}

func execute(ctx context.Context, args []string) error {
	command := "serve"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	if command == "help" || command == "-h" {
		fmt.Println("super-knowledge [serve | seed -dir testdata/knowledge | search -query text [-mode hybrid] [-libraries finance]]")
		return nil
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	var path, query, mode, libraryList string
	switch command {
	case "serve":
	case "seed":
		flags.StringVar(&path, "dir", "testdata/knowledge", "directory with manifest.json and Markdown documents")
	case "search":
		flags.StringVar(&query, "query", "", "knowledge search query")
		flags.StringVar(&mode, "mode", "hybrid", "hybrid, semantic, or keyword")
		flags.StringVar(&libraryList, "libraries", "", "comma-separated subset of allowed libraries")
	default:
		return fmt.Errorf("unknown command %q", command)
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected command arguments")
	}
	principal := run.Key{Tenant: env("SK_TENANT", "demo"), Actor: env("SK_ACTOR", "local-user"), Agent: env("SK_AGENT", "knowledge-agent")}
	allowed := split(env("SK_ALLOWED_LIBRARIES", "finance,product,operations"))
	var chat model.Chat = demo.Model{}
	var embeddings kb.Embedder = demo.Embedder{}
	modelName := "本地链路测试模型"
	base := env("SK_MODEL_BASE_URL", "https://api.openai.com/v1")
	if name := os.Getenv("SK_CHAT_MODEL"); name != "" {
		chat = provider.Client{BaseURL: base, APIKey: os.Getenv("SK_MODEL_API_KEY"), ChatModel: name,
			HTTP: &http.Client{Timeout: 55 * time.Second}}
		modelName = name
	}
	if name := os.Getenv("SK_EMBEDDING_MODEL"); name != "" {
		embeddings = provider.Client{BaseURL: env("SK_EMBEDDING_BASE_URL", base), APIKey: env("SK_EMBEDDING_API_KEY", os.Getenv("SK_MODEL_API_KEY")),
			EmbeddingModel: name, HTTP: &http.Client{Timeout: 30 * time.Second}}
	}
	setup, cleanup := context.WithTimeout(ctx, 20*time.Second)
	pool, err := db.Open(setup, env("SK_DATABASE_URL", "postgres://postgres:super-knowledge-local@127.0.0.1:5447/super_knowledge?sslmode=disable"))
	if err == nil {
		err = db.Migrate(setup, pool)
	}
	cleanup()
	if pool != nil {
		defer pool.Close()
	}
	if err != nil {
		return err
	}
	knowledge := kb.Store{Pool: pool, Embedder: embeddings}
	switch command {
	case "seed":
		result, err := knowledge.IngestCorpus(ctx, principal.Tenant, path)
		if err != nil {
			return err
		}
		return printJSON(result)
	case "search":
		scope := kb.Scope{Tenant: principal.Tenant, Libraries: allowed}
		result, err := knowledge.Search(ctx, scope, kb.SearchArgs{Query: query, Mode: mode, LibraryIDs: split(libraryList)})
		if err != nil {
			return err
		}
		return printJSON(result)
	}
	addr, token := env("SK_ADDR", "127.0.0.1:8090"), os.Getenv("SK_API_TOKEN")
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	local := host == "localhost" || net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback()
	if !local && token == "" {
		return errors.New("SK_API_TOKEN is required when binding to a non-loopback address")
	}
	opt, err := redis.ParseURL(env("SK_REDIS_URL", "redis://127.0.0.1:6397/0"))
	if err != nil {
		return err
	}
	opt.ContextTimeoutEnabled = true
	opt.MaxRetries = -1
	cache := redis.NewClient(opt)
	defer cache.Close()
	ctxBudget, err := positive("SK_CONTEXT_TOKENS", agent.DefaultContext)
	if err != nil {
		return err
	}
	outBudget, err := positive("SK_OUTPUT_TOKENS", agent.DefaultOutput)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	store := run.Store{Pool: pool}
	worker := &agent.Worker{Log: logger, Principal: principal, Libraries: allowed, Engine: agent.Engine{Chat: chat, Knowledge: knowledge, Store: store,
		Memory: memory.Store{SQL: store, Redis: cache}, ContextWindow: ctxBudget, MaxOutput: outBudget}}
	app := httpapp.App{Store: store, Knowledge: knowledge, Worker: worker, Principal: principal, Libraries: allowed, Token: token, ModelName: modelName, Log: logger}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: app.Handler(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	workerCtx, stopWorker := context.WithCancel(ctx)
	defer stopWorker()
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); worker.Work(workerCtx) }()
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Serve(listener) }()
	logger.Info("Super Knowledge ready", "address", listener.Addr(), "chat_model", modelName)
	select {
	case <-ctx.Done():
	case err = <-serverDone:
	}
	shutdown, stopShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopShutdown()
	_ = server.Shutdown(shutdown)
	stopWorker()
	<-workerDone
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func printJSON(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}
