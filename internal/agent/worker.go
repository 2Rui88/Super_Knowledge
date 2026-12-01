package agent

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"superknowledge/internal/run"
)

type Worker struct {
	Engine    Engine
	Log       *slog.Logger
	Principal run.Key
	Libraries []string
	mu        sync.Mutex
	cancel    map[string]context.CancelFunc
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
	for i := 0; i < 4; i++ {
		wg.Go(func() { w.poll(ctx) })
	}
	wg.Go(func() { w.maintain(ctx) })
	wg.Wait()
}

func (w *Worker) poll(ctx context.Context) {
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		r, err := w.Engine.Store.Claim(ctx, w.Principal)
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
	ctx, cancel := context.WithTimeout(parent, RunTimeout)
	w.mu.Lock()
	w.cancel[r.ID] = cancel
	w.mu.Unlock()
	defer func() {
		cancel()
		w.mu.Lock()
		delete(w.cancel, r.ID)
		w.mu.Unlock()
	}()
	active, err := w.Engine.Store.Get(ctx, r.ID, r.Key.Tenant, r.Key.Actor, r.Key.Agent)
	if err != nil || active.Done() {
		return
	}
	if err := w.Engine.Store.Emit(ctx, r.ID, "run_started", map[string]string{"status": "running"}); err != nil {
		return
	}
	for _, lib := range r.Scope.Libraries {
		if !slices.Contains(w.Libraries, lib) {
			_, _ = w.Engine.Store.Finish(ctx, r, run.Outcome{Status: "failed", Reason: "scope_revoked"})
			return
		}
	}
	outcome, err := w.Engine.Execute(ctx, r)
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
		finish, cancelFinish := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
		stored, err := w.Engine.Store.Finish(finish, r, outcome)
		if err == nil && len(stored) > 0 {
			w.Engine.Memory.CacheCommitted(finish, r.Key, stored)
		}
		cancelFinish()
		if err == nil || errors.Is(err, run.ErrTerminal) {
			return
		}
		w.Log.Warn("persist run", "run", r.ID, "error", err)
	}
}

func (w *Worker) maintain(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			runs, err := w.Engine.Store.Stale(ctx, w.Principal, RunTimeout+20*time.Second)
			if err == nil {
				for _, r := range runs {
					_, _ = w.Engine.Store.Finish(ctx, r, run.Outcome{Status: "failed", Reason: "worker_lost"})
				}
			}
			keys, err := w.Engine.Store.SummaryCandidates(ctx, w.Principal, 20)
			if err != nil {
				continue
			}
			for _, key := range keys {
				summaryCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				_, err := w.Engine.Memory.Refresh(summaryCtx, key, w.Engine.Chat, SummaryPrompt)
				cancel()
				if err != nil && ctx.Err() == nil {
					w.Log.Warn("refresh session summary", "error", err)
				}
			}
		}
	}
}
