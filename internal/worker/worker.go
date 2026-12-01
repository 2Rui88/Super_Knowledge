package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"superknowledge/internal/kb"
	"superknowledge/internal/run"
)

type Settings struct {
	Concurrency         int           `yaml:"concurrency"`
	PollInterval        time.Duration `yaml:"poll_interval"`
	MaintenanceInterval time.Duration `yaml:"maintenance_interval"`
	RunTimeout          time.Duration `yaml:"run_timeout"`
	StaleGrace          time.Duration `yaml:"stale_grace"`
	SummaryTimeout      time.Duration `yaml:"summary_timeout"`
	PersistTimeout      time.Duration `yaml:"persist_timeout"`
}

type Executor interface {
	Execute(context.Context, run.Run) (run.Outcome, error)
}

type Runs interface {
	Claim(context.Context, run.Key) (run.Run, error)
	Get(context.Context, string, string, string, string) (run.Run, error)
	Emit(context.Context, string, string, any) error
	Finish(context.Context, run.Run, run.Outcome) ([]run.Record, error)
	Stale(context.Context, run.Key, time.Duration) ([]run.Run, error)
	SummaryCandidates(context.Context, run.Key, int) ([]run.Key, error)
}

type Worker struct {
	Executor         Executor
	Runs             Runs
	CacheCommitted   func(context.Context, run.Key, []run.Record)
	RefreshSummary   func(context.Context, run.Key) (bool, error)
	SummaryThreshold int
	Settings         Settings
	Log              *slog.Logger
	Principal        run.Key
	Libraries        []string
	mu               sync.Mutex
	cancel           map[string]context.CancelFunc
}

func (w *Worker) Cancel(id string) {
	w.mu.Lock()
	cancel := w.cancel[id]
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (w *Worker) Work(ctx context.Context) {
	w.mu.Lock()
	w.cancel = map[string]context.CancelFunc{}
	w.mu.Unlock()
	var wg sync.WaitGroup
	for i := 0; i < w.Settings.Concurrency; i++ {
		wg.Go(func() { w.poll(ctx) })
	}
	wg.Go(func() { w.maintain(ctx) })
	wg.Wait()
}

func (w *Worker) poll(ctx context.Context) {
	tick := time.NewTicker(w.Settings.PollInterval)
	defer tick.Stop()
	for ctx.Err() == nil {
		r, err := w.Runs.Claim(ctx, w.Principal)
		if err == nil {
			w.process(ctx, r)
			continue
		}
		if !errors.Is(err, run.ErrNotFound) && ctx.Err() == nil {
			w.Log.Warn("claim run", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (w *Worker) process(parent context.Context, r run.Run) {
	ctx, cancel := context.WithTimeout(parent, w.Settings.RunTimeout)
	w.mu.Lock()
	w.cancel[r.ID] = cancel
	w.mu.Unlock()
	defer func() {
		cancel()
		w.mu.Lock()
		delete(w.cancel, r.ID)
		w.mu.Unlock()
	}()
	active, err := w.Runs.Get(ctx, r.ID, r.Key.Tenant, r.Key.Actor, r.Key.Agent)
	if err != nil || active.Done() {
		return
	}
	if err := w.Runs.Emit(ctx, r.ID, "run_started", map[string]string{"status": "running"}); err != nil {
		return
	}
	allowed := kb.Scope{Tenant: w.Principal.Tenant, Libraries: w.Libraries}
	if !allowed.AllowsLibraries(r.Scope.Tenant, r.Scope.Libraries) {
		_, _ = w.Runs.Finish(ctx, r, run.Outcome{Status: "failed", Reason: "scope_revoked"})
		return
	}
	outcome, err := w.Executor.Execute(ctx, r)
	if err != nil {
		if errors.Is(err, run.ErrTerminal) {
			return
		}
		outcome.Status = "failed"
		outcome.Reason = "run_failed"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			outcome.Reason = "run_timeout"
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			outcome.Reason = "run_cancelled"
		}
		w.Log.Warn("run interrupted", "run", r.ID, "reason", outcome.Reason, "error", err)
	}
	// Persist even when the generation context was cancelled or timed out.
	for attempt := 0; attempt < 2; attempt++ {
		finish, cancelFinish := context.WithTimeout(context.WithoutCancel(parent), w.Settings.PersistTimeout)
		stored, err := w.Runs.Finish(finish, r, outcome)
		if err == nil && len(stored) > 0 && w.CacheCommitted != nil {
			w.CacheCommitted(finish, r.Key, stored)
		}
		cancelFinish()
		if err == nil || errors.Is(err, run.ErrTerminal) {
			return
		}
		w.Log.Warn("persist run", "run", r.ID, "error", err)
	}
}

func (w *Worker) maintain(ctx context.Context) {
	tick := time.NewTicker(w.Settings.MaintenanceInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			runs, err := w.Runs.Stale(ctx, w.Principal, w.Settings.RunTimeout+w.Settings.StaleGrace)
			if err == nil {
				for _, r := range runs {
					_, _ = w.Runs.Finish(ctx, r, run.Outcome{Status: "failed", Reason: "worker_lost"})
				}
			}
			if w.RefreshSummary == nil {
				continue
			}
			keys, err := w.Runs.SummaryCandidates(ctx, w.Principal, w.SummaryThreshold)
			if err != nil {
				continue
			}
			for _, key := range keys {
				summaryCtx, cancel := context.WithTimeout(ctx, w.Settings.SummaryTimeout)
				_, err := w.RefreshSummary(summaryCtx, key)
				cancel()
				if err != nil && ctx.Err() == nil {
					w.Log.Warn("refresh session summary", "error", err)
				}
			}
		}
	}
}
