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
	"superknowledge/internal/kb"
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
	settings  config.Settings
	knowledge kb.Service
	reader    *docreader.Reader
	runs      postgres.Runs
	chat      model.Chat
	modelName string
	close     func()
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
	return &Application{settings: settings, close: pool.Close, chat: chat, modelName: modelName, reader: reader,
		knowledge: kb.Service{Repository: postgres.Knowledge{Pool: pool}, Embedder: embeddings, Settings: settings.Knowledge,
			DocReader: reader, WordParser: reader, WordConverter: docConverter, FigureDescriber: vision},
		runs: postgres.Runs{Pool: pool}}, nil
}

func (app *Application) Close() { app.close() }

func (app *Application) Seed(ctx context.Context, dir string) ([]kb.IngestResult, error) {
	return corpus.Ingest(ctx, app.knowledge, app.knowledge.Embedder.ID(), app.settings.Identity.Tenant, dir)
}

func (app *Application) Search(ctx context.Context, args kb.SearchArgs) (kb.SearchResult, error) {
	scope := kb.Scope{Tenant: app.settings.Identity.Tenant, Libraries: app.settings.Identity.AllowedLibraries}
	return app.knowledge.Search(ctx, scope, args)
}

func (app *Application) Serve(ctx context.Context) error {
	s := app.settings
	host, _, err := net.SplitHostPort(s.HTTP.Address)
	if err != nil {
		return err
	}
	local := host == "localhost" || net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback()
	if !local && s.HTTP.Token == "" {
		return errors.New("SK_API_TOKEN is required when binding to a non-loopback address")
	}
	options, err := redis.ParseURL(s.Redis.URL)
	if err != nil {
		return err
	}
	options.ContextTimeoutEnabled = true
	options.MaxRetries = -1
	cache := redis.NewClient(options)
	defer cache.Close()

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	history := memory.Store{History: app.runs, Settings: s.Memory, Cache: rediscache.Cache{Client: cache,
		Timeout: s.Redis.OperationTimeout, HistoryTTL: s.Redis.HistoryTTL, SummaryTTL: s.Redis.SummaryTTL}}
	engine := agent.Engine{Chat: app.chat, Knowledge: app.knowledge, History: history, Recorder: app.runs, Settings: s.Agent}
	principal := run.Key{Tenant: s.Identity.Tenant, Actor: s.Identity.Actor, Agent: s.Identity.Agent}
	workers := &worker.Worker{Runs: app.runs, Executor: engine, Settings: s.Worker, Log: logger,
		Principal: principal, Libraries: s.Identity.AllowedLibraries, CacheCommitted: history.CacheCommitted,
		SummaryThreshold: s.Memory.SummaryThreshold,
		RefreshSummary: func(ctx context.Context, key run.Key) (bool, error) {
			return history.Refresh(ctx, key, app.chat, agent.SummaryPrompt)
		},
	}
	reader := app.reader
	pdf := kb.PDFPipeline{Store: postgres.Knowledge{Pool: app.runs.Pool}, Reader: reader, Embedder: app.knowledge.Embedder}
	if v := s.Models.Vision; v.BaseURL != "" {
		pdf.Vision = provider.Client{BaseURL: v.BaseURL, APIKey: v.APIKey, ExtraBody: v.ExtraBody, HTTP: &http.Client{Timeout: v.Timeout}}
	}
	httpAPI := httpapp.App{PDF: pdf.Store, PDFPreview: reader.PreviewPDF, PDFVisionEnabled: pdf.Vision != nil, Store: app.runs, Knowledge: app.knowledge, Worker: workers, Principal: principal,
		Libraries: s.Identity.AllowedLibraries, Token: s.HTTP.Token, ModelName: app.modelName, Log: logger,
		Ping: app.runs.Pool.Ping, StreamPoll: s.HTTP.StreamPoll, StreamHeartbeat: s.HTTP.StreamHeartbeat}

	listener, err := net.Listen("tcp", s.HTTP.Address)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: httpAPI.Handler(), ReadHeaderTimeout: s.HTTP.ReadHeaderTimeout, IdleTimeout: s.HTTP.IdleTimeout}
	workerCtx, stopWorker := context.WithCancel(ctx)
	defer stopWorker()
	pdfDone := make(chan struct{})
	go func() {
		defer close(pdfDone)
		pdf.Work(workerCtx, func(err error) { logger.Warn("PDF worker", "error", err) })
	}()
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); workers.Work(workerCtx) }()
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Serve(listener) }()
	logger.Info("Super Knowledge ready", "address", listener.Addr(), "chat_model", app.modelName)
	select {
	case <-ctx.Done():
	case err = <-serverDone:
	}
	shutdown, stopShutdown := context.WithTimeout(context.Background(), s.HTTP.ShutdownTimeout)
	defer stopShutdown()
	_ = server.Shutdown(shutdown)
	stopWorker()
	<-pdfDone
	<-workerDone
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
