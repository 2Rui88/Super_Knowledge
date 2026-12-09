package worker

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"

	"superknowledge/internal/jobs"
	"superknowledge/internal/kb"
	"superknowledge/internal/langfuse"
	"superknowledge/internal/postgres"
	"superknowledge/internal/run"
)

type Executor interface {
	Execute(context.Context, run.Run) (run.Outcome, error)
}

type Worker struct {
	Queue            *jobs.Scheduler
	Runs             postgres.Runs
	Executor         Executor
	Tracing          *langfuse.Tracer
	Log              *slog.Logger
	Principal        run.Key
	Libraries        []string
	SummaryThreshold int
	CacheCommitted   func(context.Context, run.Key, []run.Record)
	RefreshSummary   func(context.Context, run.Key) (bool, error)
}

func (w Worker) Register() {
	w.Queue.Handlers[jobs.AgentRun] = w.execute
	w.Queue.Handlers[jobs.Summary] = w.refresh
	w.Queue.Failures[jobs.AgentRun] = w.fail
	w.Queue.Repair = w.repair
}

func (w Worker) Start(ctx context.Context, key run.Key, requestID, question string, scope kb.Scope) (r run.Run, created bool, err error) {
	var j jobs.Job
	err = pgx.BeginFunc(ctx, w.Queue.DB, func(tx pgx.Tx) error {
		r, created, err = w.Runs.StartTx(ctx, tx, key, requestID, question, scope)
		if err != nil || !created {
			return err
		}
		j, err = w.stageRun(ctx, tx, r.ID, key.Tenant)
		return err
	})
	if err == nil && created {
		w.Queue.Dispatch(j)
	}
	return
}

func (w Worker) stageRun(ctx context.Context, tx pgx.Tx, id, tenant string) (jobs.Job, error) {
	return w.Queue.Stage(ctx, tx, jobs.Job{ID: id, Kind: jobs.AgentRun, Tenant: tenant, Target: id})
}

func (w Worker) Stop(ctx context.Context, r run.Run) error {
	if err := w.Queue.Cancel(ctx, r.ID); err != nil {
		return err
	}
	// Runs created before the deployment may not have a ledger record yet.
	return pgx.BeginFunc(ctx, w.Queue.DB, func(tx pgx.Tx) error {
		_, err := w.Runs.FinishTx(ctx, tx, r, run.Outcome{Status: "stopped", Reason: "user_stop", Usage: r.Usage})
		if errors.Is(err, run.ErrTerminal) {
			return nil
		}
		return err
	})
}

func (w Worker) execute(ctx context.Context, j jobs.Job) (jobs.Outcome, error) {
	r, err := w.Runs.ClaimJob(ctx, j.ID)
	if errors.Is(err, run.ErrNotFound) {
		current, err := w.Runs.Get(ctx, j.ID, j.Tenant, w.Principal.Actor, w.Principal.Agent)
		if errors.Is(err, run.ErrNotFound) || err == nil && current.Done() {
			return jobs.Outcome{}, nil
		}
		if err != nil {
			return jobs.Outcome{}, err
		}
		return jobs.Outcome{}, fmt.Errorf("worker lost while executing run")
	}
	if err != nil {
		return jobs.Outcome{}, err
	}
	allowed := kb.Scope{Tenant: w.Principal.Tenant, Libraries: w.Libraries}
	if r.Key.Actor != w.Principal.Actor || r.Key.Agent != w.Principal.Agent || !allowed.AllowsLibraries(r.Scope.Tenant, r.Scope.Libraries) {
		return jobs.Outcome{}, fmt.Errorf("scope_revoked: %w", asynq.SkipRetry)
	}
	ctx, span := w.Tracing.StartRun(ctx, r)
	var outcome run.Outcome
	defer func() { langfuse.FinishRun(span, outcome, err) }()
	if err = w.Runs.Emit(ctx, r.ID, "run_started", map[string]string{"status": "running"}); err != nil {
		return jobs.Outcome{}, err
	}
	outcome, err = w.Executor.Execute(ctx, r)
	if err != nil {
		return jobs.Outcome{}, err
	}
	var stored []run.Record
	return jobs.Outcome{AfterCommit: func(ctx context.Context) {
		if len(stored) > 0 && w.CacheCommitted != nil {
			w.CacheCommitted(ctx, r.Key, stored)
		}
	}, Write: func(ctx context.Context, tx pgx.Tx) error {
		var err error
		stored, err = w.Runs.FinishTx(ctx, tx, r, outcome)
		if errors.Is(err, run.ErrTerminal) {
			return nil
		}
		if err != nil || outcome.Status != "completed" {
			return err
		}
		return w.stageSummary(ctx, tx, r.Key)
	}}, nil
}

func (w Worker) fail(ctx context.Context, tx pgx.Tx, j jobs.Job) error {
	r, err := w.Runs.FindJob(ctx, tx, j.ID)
	if errors.Is(err, run.ErrNotFound) || err == nil && r.Done() {
		return nil
	}
	if err != nil {
		return err
	}
	outcome := run.Outcome{Status: "failed", Reason: "run_failed", Usage: r.Usage}
	switch {
	case j.State == "cancelled":
		outcome.Status, outcome.Reason = "stopped", "user_stop"
	case j.Error == context.DeadlineExceeded.Error():
		outcome.Reason = "run_timeout"
	case j.Error == "worker lost while executing run":
		outcome.Reason = "worker_lost"
	case j.State == "failed":
		outcome.Reason = "scope_revoked"
	}
	_, err = w.Runs.FinishTx(ctx, tx, r, outcome)
	if errors.Is(err, run.ErrTerminal) {
		return nil
	}
	return err
}

func (w Worker) stageSummary(ctx context.Context, tx pgx.Tx, key run.Key) error {
	data, err := json.Marshal(key)
	if err != nil {
		return err
	}
	target := string(data)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,1))", target); err != nil {
		return err
	}
	var head, through int64
	if err := tx.QueryRow(ctx, `SELECT last_sequence,summary_through FROM sk_sessions
  WHERE tenant=$1 AND actor=$2 AND agent=$3 AND session=$4`, key.Tenant, key.Actor, key.Agent, key.Session).Scan(&head, &through); err != nil {
		return err
	}
	if head-through < int64(w.SummaryThreshold) {
		return nil
	}
	id := fmt.Sprintf("summary:%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%d", target, head))))
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sk_jobs WHERE id=$1 OR
  (kind='summary.refresh' AND tenant=$2 AND target=$3 AND state IN ('queued','retry','running')))`, id, key.Tenant, target).Scan(&exists); err != nil || exists {
		return err
	}
	_, err = w.Queue.Stage(ctx, tx, jobs.Job{ID: id, Kind: jobs.Summary, Tenant: key.Tenant, Target: target, Payload: data})
	return err
}

func (w Worker) refresh(ctx context.Context, j jobs.Job) (jobs.Outcome, error) {
	var key run.Key
	if err := json.Unmarshal(j.Payload, &key); err != nil {
		return jobs.Outcome{}, fmt.Errorf("invalid session key: %w", asynq.SkipRetry)
	}
	if w.RefreshSummary == nil {
		return jobs.Outcome{}, nil
	}
	_, err := w.RefreshSummary(ctx, key)
	return jobs.Outcome{}, err
}

func (w Worker) repair(ctx context.Context) error {
	keys, err := w.Runs.SummaryCandidates(ctx, w.Principal, w.SummaryThreshold)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := pgx.BeginFunc(ctx, w.Queue.DB, func(tx pgx.Tx) error { return w.stageSummary(ctx, tx, key) }); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, w.Queue.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT r.id,r.status FROM sk_runs r WHERE r.tenant=$1 AND r.actor=$2 AND r.agent=$3
   AND r.status IN ('queued','running') AND NOT EXISTS(SELECT 1 FROM sk_jobs j WHERE j.id=r.id)
   ORDER BY r.created_at LIMIT 100 FOR UPDATE OF r SKIP LOCKED`, w.Principal.Tenant, w.Principal.Actor, w.Principal.Agent)
		if err != nil {
			return err
		}
		type legacy struct{ ID, Status string }
		items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[legacy])
		if err != nil {
			return err
		}
		for _, item := range items {
			if item.Status == "queued" {
				if _, err := w.stageRun(ctx, tx, item.ID, w.Principal.Tenant); err != nil {
					return err
				}
			} else if err := w.fail(ctx, tx, jobs.Job{ID: item.ID, Error: "worker lost while executing run"}); err != nil {
				return err
			}
		}
		return nil
	})
}

func (w Worker) Retry(ctx context.Context, j jobs.Job) (jobs.Job, error) {
	if j.Kind == jobs.Summary {
		var next jobs.Job
		err := pgx.BeginFunc(ctx, w.Queue.DB, func(tx pgx.Tx) error {
			var err error
			next, err = w.Queue.Stage(ctx, tx, jobs.Job{Kind: j.Kind, Tenant: j.Tenant, Target: j.Target, Payload: j.Payload})
			return err
		})
		if err == nil {
			w.Queue.Dispatch(next)
		}
		return next, err
	}
	r, err := w.Runs.Get(ctx, j.ID, j.Tenant, w.Principal.Actor, w.Principal.Agent)
	if err != nil {
		return jobs.Job{}, err
	}
	next, _, err := w.Start(ctx, r.Key, run.ID(), r.Question, r.Scope)
	if err != nil {
		return jobs.Job{}, err
	}
	return w.Queue.Get(ctx, next.ID)
}
