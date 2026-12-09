package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"

	"superknowledge/config"
	"superknowledge/internal/agent"
	"superknowledge/internal/converter"
	"superknowledge/internal/corpus"
	"superknowledge/internal/db"
	"superknowledge/internal/demo"
	"superknowledge/internal/docreader"
	"superknowledge/internal/httpapp"
	"superknowledge/internal/ingestion"
	"superknowledge/internal/jobs"
	"superknowledge/internal/kb"
	"superknowledge/internal/langfuse"
	"superknowledge/internal/memory"
	"superknowledge/internal/model"
	"superknowledge/internal/postgres"
	"superknowledge/internal/provider"
	"superknowledge/internal/rediscache"
	"superknowledge/internal/run"
	"superknowledge/internal/worker"

	"github.com/redis/go-redis/v9"
)

type Application struct {
	settings   config.Settings
	knowledge  kb.Service
	reader     *docreader.Reader
	runs       postgres.Runs
	modelName  string
	close      func()
	queue      *jobs.Scheduler
	ingestion  ingestion.Service
	chatWorker worker.Worker
	log        *slog.Logger
}

func Open(ctx context.Context, settings config.Settings) (*Application, error) {
	setup, cancel := context.WithTimeout(ctx, settings.Database.SetupTimeout)
	defer cancel()
	pool, err := db.Open(setup, settings.Database.URL)
	if err != nil {
		return nil, err
	}
	if err := db.Migrate(setup, pool); err != nil {
		pool.Close()
		return nil, err
	}
	reader, err := docreader.New(settings.Services.Docreader, settings.Services.Local())
	if err != nil {
		pool.Close()
		return nil, err
	}
	docConverter, err := converter.New(settings.Services.Converter, settings.Services.Local())
	if err != nil {
		pool.Close()
		return nil, err
	}
	// A configured service must be up before the app starts: a later upload would otherwise be
	// the first to find out.
	if err := reader.Check(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	if err := docConverter.Check(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	var chat model.Chat = demo.Model{}
	var embeddings kb.Embedder = demo.Embedder{}
	var vision kb.FigureDescriber
	modelName := "本地链路测试模型"
	if options := settings.Models.Chat; options.Name != "" {
		chat = provider.Client{BaseURL: options.BaseURL, APIKey: options.APIKey, ChatModel: options.Name,
			ExtraBody: options.ExtraBody, HTTP: &http.Client{Timeout: options.Timeout}}
		modelName = options.Name
	}
	if options := settings.Models.Embedding; options.Name != "" {
		embeddings = provider.Client{BaseURL: options.BaseURL, APIKey: options.APIKey, EmbeddingModel: options.Name,
			ExtraBody: options.ExtraBody, HTTP: &http.Client{Timeout: options.Timeout}}
	}
	if options := settings.Models.Vision; options.Name != "" {
		vision = provider.Client{BaseURL: options.BaseURL, APIKey: options.APIKey, ChatModel: options.Name,
			ExtraBody: options.ExtraBody, HTTP: &http.Client{Timeout: options.Timeout}}
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	queue, err := jobs.New(pool, settings.Redis.URL, settings.Queues, logger)
	if err != nil {
		pool.Close()
		return nil, err
	}
	options, err := redis.ParseURL(settings.Redis.URL)
	if err != nil {
		queue.Close()
		pool.Close()
		return nil, err
	}
	options.ContextTimeoutEnabled = true
	options.MaxRetries = -1
	cache := redis.NewClient(options)
	knowledgeStore := postgres.Knowledge{Pool: pool}
	knowledge := kb.Service{Repository: knowledgeStore, Embedder: embeddings, Settings: settings.Knowledge,
		DocReader: reader, WordParser: reader, FigureDescriber: vision}
	runs := postgres.Runs{Pool: pool}
	history := memory.Store{History: runs, Settings: settings.Memory, Cache: rediscache.Cache{Client: cache,
		Timeout: settings.Redis.OperationTimeout, HistoryTTL: settings.Redis.HistoryTTL, SummaryTTL: settings.Redis.SummaryTTL}}
	pdf := kb.PDFPipeline{Reader: reader, Embedder: embeddings}
	if v := settings.Models.Vision; v.Name != "" {
		pdf.Vision = provider.Client{BaseURL: v.BaseURL, APIKey: v.APIKey, ChatModel: v.Name, ExtraBody: v.ExtraBody, HTTP: &http.Client{Timeout: v.Timeout}}
	}
	imports := ingestion.Service{Queue: queue, Knowledge: knowledge, Store: knowledgeStore, PDF: pdf, Converter: docConverter}
	imports.Register()
	principal := run.Key{Tenant: settings.Identity.Tenant, Actor: settings.Identity.Actor, Agent: settings.Identity.Agent}
	chatWorker := worker.Worker{Queue: queue, Runs: runs, Executor: agent.Engine{Chat: chat, ChatModel: modelName, Knowledge: knowledge, History: history, Recorder: runs, Settings: settings.Agent},
		Log: logger, Principal: principal, Libraries: settings.Identity.AllowedLibraries, SummaryThreshold: settings.Memory.SummaryThreshold,
		CacheCommitted: history.CacheCommitted, RefreshSummary: func(ctx context.Context, key run.Key) (bool, error) {
			return history.Refresh(ctx, key, chat, agent.SummaryPrompt)
		}}
	return &Application{settings: settings, close: func() { queue.Close(); _ = cache.Close(); pool.Close() }, reader: reader,
		knowledge: knowledge, runs: runs, modelName: modelName, queue: queue, ingestion: imports, chatWorker: chatWorker, log: logger}, nil
}

func (app *Application) Close() { app.close() }

func (app *Application) Seed(ctx context.Context, dir string) ([]kb.IngestResult, error) {
	app.chatWorker.Register()
	stop, err := app.queue.Start(ctx, app.ingestion.PDF.Vision != nil)
	if err != nil {
		return nil, err
	}
	defer stop()
	return corpus.Ingest(ctx, app.ingestion, app.knowledge.Embedder.ID(), app.settings.Identity.Tenant, dir)
}

func (app *Application) Search(ctx context.Context, args kb.SearchArgs) (kb.SearchResult, error) {
	scope := kb.Scope{Tenant: app.settings.Identity.Tenant, Libraries: app.settings.Identity.AllowedLibraries}
	return app.knowledge.Search(ctx, scope, args)
}

func (app *Application) Serve(ctx context.Context, role string) error {
	s := app.settings
	if role != "worker" {
		host, _, err := net.SplitHostPort(s.HTTP.Address)
		if err != nil {
			return err
		}
		local := host == "localhost" || net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback()
		if !local && s.HTTP.Token == "" {
			return errors.New("SK_API_TOKEN is required when binding to a non-loopback address")
		}
	}
	listener, err := net.Listen("tcp", s.HTTP.Address)
	if err != nil {
		return err
	}
	defer listener.Close()
	if role != "api" {
		chatWorker := app.chatWorker
		chatWorker.Tracing = langfuse.Open(ctx, app.log)
		defer chatWorker.Tracing.Close()
		chatWorker.Register()
		stop, err := app.queue.Start(ctx, app.ingestion.PDF.Vision != nil)
		if err != nil {
			return err
		}
		defer stop()
	}
	var handler http.Handler
	if role == "worker" {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
			if err := app.runs.Pool.Ping(r.Context()); err != nil || app.queue.Ping() != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
		})
		handler = mux
	} else {
		api := httpapp.App{PDF: app.ingestion.Store, PDFPreview: app.reader.PreviewPDF, Ingestion: app.ingestion,
			Store: app.runs, Knowledge: app.knowledge, Runs: app.chatWorker, Queue: app.queue, Principal: app.chatWorker.Principal,
			Libraries: s.Identity.AllowedLibraries, Token: s.HTTP.Token, AdminToken: s.HTTP.AdminToken, ModelName: app.modelName, Log: app.log,
			Ping: app.runs.Pool.Ping, StreamPoll: s.HTTP.StreamPoll, StreamHeartbeat: s.HTTP.StreamHeartbeat, Browser: s.HTTP.Browser}
		handler = api.Handler()
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: s.HTTP.ReadHeaderTimeout, IdleTimeout: s.HTTP.IdleTimeout}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	app.log.Info("Super Knowledge ready", "role", role, "address", listener.Addr(), "chat_model", app.modelName)
	select {
	case <-ctx.Done():
	case err = <-done:
	}
	shutdown, cancel := context.WithTimeout(context.Background(), s.HTTP.ShutdownTimeout)
	defer cancel()
	if shutdownErr := server.Shutdown(shutdown); shutdownErr != nil {
		_ = server.Close()
		if err == nil {
			return shutdownErr
		}
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
