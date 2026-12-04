package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"
)

func (s *Scheduler) Start(ctx context.Context, vision bool) (func(), error) {
	var servers []*asynq.Server
	stop := func() {
		var group sync.WaitGroup
		for _, server := range servers {
			group.Go(server.Shutdown)
		}
		group.Wait()
	}
	for name, pool := range s.settings.Pools {
		queues := make(map[string]int)
		for queue, weight := range pool.Queues {
			if queue != s.settings.Tasks[PDFVision].Queue || vision {
				queues[queue] = weight
			}
		}
		if len(queues) == 0 {
			continue
		}
		server := asynq.NewServer(s.conn, asynq.Config{
			Concurrency: pool.Concurrency, Queues: queues, ShutdownTimeout: s.settings.ShutdownTimeout,
			RetryDelayFunc: func(n int, _ error, _ *asynq.Task) time.Duration { return s.retryDelay(n) },
		})
		if err := server.Start(asynq.HandlerFunc(s.process)); err != nil {
			stop()
			return nil, fmt.Errorf("start pool %s: %w", name, err)
		}
		servers = append(servers, server)
	}
	ctx, cancel := context.WithCancel(ctx)
	var loops sync.WaitGroup
	loops.Go(func() { s.loop(ctx, s.settings.DeliveryInterval, 386761724, s.deliverMissing) })
	loops.Go(func() {
		s.loop(ctx, s.settings.ReconcileInterval, 386761725, func(ctx context.Context) error {
			if !vision {
				if err := s.cancelDisabledVision(ctx); err != nil {
					return err
				}
			}
			return s.reconcile(ctx)
		})
	})
	return func() { cancel(); stop(); loops.Wait() }, nil
}

func (s *Scheduler) process(ctx context.Context, t *asynq.Task) error {
	id := string(t.Payload())
	j, err := scan(s.DB.QueryRow(ctx, `UPDATE sk_jobs j SET state='running',attempt=attempt+1,
  started_at=now(),lease_until=now()+$2::interval,next_attempt_at=NULL WHERE id=$1 AND
  (state IN ('queued','retry') OR (state='running' AND lease_until <= now()))
  AND NOT EXISTS(SELECT 1 FROM sk_jobs parent WHERE parent.id=j.parent_id AND parent.state='cancelled')
  RETURNING `+columns, id, s.settings.LeaseDuration))
	if errors.Is(err, pgx.ErrNoRows) {
		current, readErr := s.Get(ctx, id)
		if readErr != nil && !errors.Is(readErr, pgx.ErrNoRows) {
			return readErr
		}
		if current.Parent != "" && !Terminal(current.State) {
			parent, err := s.Get(ctx, current.Parent)
			if err != nil {
				return err
			}
			if parent.State == "cancelled" {
				return s.Cancel(ctx, id)
			}
		}
		if current.State == "running" {
			return errors.New("previous execution still holds the ledger lease")
		}
		return nil
	}
	if err != nil {
		return err
	}
	s.log.Info("execute job", "job", id, "target", j.Target, "kind", j.Kind, "attempt", j.Attempt)
	outcome, runErr := s.executeWithLease(ctx, j)
	if runErr == nil {
		if err := s.complete(ctx, j, outcome); err == nil {
			if outcome.AfterCommit != nil {
				outcome.AfterCommit(ctx)
			}
			return nil
		} else {
			runErr = err
		}
	}
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.settings.OperationTimeout)
	defer cancel()
	retries, _ := asynq.GetRetryCount(ctx)
	maxRetries, _ := asynq.GetMaxRetry(ctx)
	state := "retry"
	var next *time.Time
	switch {
	case errors.Is(runErr, asynq.SkipRetry):
		state = "failed"
	case retries >= maxRetries:
		state = "dead"
	default:
		when := time.Now().Add(s.retryDelay(retries))
		next = &when
	}
	if err := s.fail(persist, j, state, runErr.Error(), next); err != nil {
		return fmt.Errorf("persist job failure: %w", err)
	}
	return runErr
}

func (s *Scheduler) retryDelay(retries int) time.Duration {
	delay := s.settings.RetryBase
	for i := 0; i < retries && delay < s.settings.RetryMax; i++ {
		delay += min(delay, s.settings.RetryMax-delay)
	}
	return delay
}

func (s *Scheduler) executeWithLease(ctx context.Context, j Job) (Outcome, error) {
	execution, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	heartbeat, stop := context.WithCancel(execution)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(s.settings.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeat.Done():
				return
			case <-ticker.C:
				beat, finish := context.WithTimeout(heartbeat, s.settings.HeartbeatInterval)
				tag, err := s.DB.Exec(beat, `UPDATE sk_jobs SET lease_until=now()+$3::interval
					WHERE id=$1 AND attempt=$2 AND state='running' AND lease_until>now()`, j.ID, j.Attempt, s.settings.LeaseDuration)
				finish()
				if heartbeat.Err() != nil {
					return
				}
				if err != nil || tag.RowsAffected() == 0 {
					cancel(fmt.Errorf("renew job lease: %v", err))
					return
				}
			}
		}
	}()
	outcome, err := s.handle(execution, j)
	stop()
	<-done
	if cause := context.Cause(execution); cause != nil {
		return Outcome{}, cause
	}
	return outcome, err
}

func (s *Scheduler) handle(ctx context.Context, j Job) (out Outcome, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("job panic: %v", recovered)
		}
	}()
	if handler := s.Handlers[j.Kind]; handler != nil {
		return handler(ctx, j)
	}
	return Outcome{}, fmt.Errorf("no handler for %s: %w", j.Kind, asynq.SkipRetry)
}

func (s *Scheduler) complete(ctx context.Context, j Job, o Outcome) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM sk_jobs WHERE id=$1 AND state='running' AND attempt=$2 FOR UPDATE`, j.ID, j.Attempt)); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		if o.Write != nil {
			if err := o.Write(ctx, tx); err != nil {
				return err
			}
		}
		state := "done"
		if o.Children > 0 {
			state = "waiting"
		}
		return s.finish(ctx, tx, j, state, o)
	})
}

func (s *Scheduler) finish(ctx context.Context, tx pgx.Tx, j Job, state string, o Outcome) error {
	result, err := json.Marshal(o.Result)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE sk_jobs SET state=$2,pending_children=$3,result=$4,
   error='',next_attempt_at=NULL,finished_at=CASE WHEN $2='waiting' THEN NULL ELSE now() END WHERE id=$1`, j.ID, state, o.Children, result)
	if err != nil || state == "waiting" {
		return err
	}
	return s.childFinished(ctx, tx, j)
}

func (s *Scheduler) fail(ctx context.Context, j Job, state, message string, next *time.Time) error {
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE sk_jobs SET state=$3,error=$4,next_attempt_at=$5,
   finished_at=CASE WHEN $3='retry' THEN NULL ELSE now() END
   WHERE id=$1 AND attempt=$2 AND state='running'`, j.ID, j.Attempt, state, message, next)
		if err != nil || tag.RowsAffected() == 0 || state == "retry" {
			return err
		}
		return s.terminalFailure(ctx, tx, j, state, message)
	})
}

func (s *Scheduler) terminalFailure(ctx context.Context, tx pgx.Tx, j Job, state, message string) error {
	j.Error, j.State = message, state
	if state == "dead" {
		if _, err := tx.Exec(ctx, `INSERT INTO sk_dead_letters(job_id,attempt,error) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, j.ID, j.Attempt, message); err != nil {
			return err
		}
	}
	if hook := s.Failures[j.Kind]; hook != nil {
		if err := hook(ctx, tx, j); err != nil {
			return err
		}
	}
	return s.childFinished(ctx, tx, j)
}

func (s *Scheduler) childFinished(ctx context.Context, tx pgx.Tx, j Job) error {
	if j.Parent == "" {
		return nil
	}
	parent, err := scan(tx.QueryRow(ctx, `UPDATE sk_jobs SET pending_children=pending_children-1
  WHERE id=$1 AND state='waiting' AND pending_children>0 RETURNING `+columns, j.Parent))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil || parent.Pending > 0 {
		return err
	}
	return s.finalize(ctx, tx, parent)
}

func (s *Scheduler) finalize(ctx context.Context, tx pgx.Tx, j Job) error {
	var outcome Outcome
	if finish := s.Finalizers[j.Kind]; finish != nil {
		var err error
		outcome, err = finish(ctx, tx, j)
		if err != nil {
			if !errors.Is(err, asynq.SkipRetry) {
				return err
			}
			if _, dbErr := tx.Exec(ctx, `UPDATE sk_jobs SET state='failed',error=$2,finished_at=now() WHERE id=$1`, j.ID, err.Error()); dbErr != nil {
				return dbErr
			}
			return s.terminalFailure(ctx, tx, j, "failed", err.Error())
		}
	}
	return s.finish(ctx, tx, j, "done", outcome)
}

func (s *Scheduler) Cancel(ctx context.Context, id string) error {
	var processing bool
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		j, err := scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM sk_jobs WHERE id=$1 FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil || Terminal(j.State) {
			return err
		}
		processing = j.State == "running"
		if _, err = tx.Exec(ctx, `UPDATE sk_jobs SET state='cancelled',cancel_requested_at=now(),finished_at=now(),
			pending_children=0,next_attempt_at=NULL WHERE id=$1`, id); err != nil {
			return err
		}
		return s.terminalFailure(ctx, tx, j, "cancelled", "cancelled")
	})
	if err == nil && processing {
		_ = s.inspector.CancelProcessing(id)
	}
	return err
}

func (s *Scheduler) CancelChildren(ctx context.Context, id string) error {
	// The parent's cancellation is committed first, so child publishers cannot
	// acquire a parent row lock and subsequently commit output.
	rows, err := s.DB.Query(ctx, `WITH RECURSIVE descendants AS (
		SELECT child.id FROM sk_jobs child JOIN sk_jobs parent ON parent.id=child.parent_id
		WHERE parent.id=$1 AND parent.state='cancelled'
		UNION ALL
		SELECT child.id FROM sk_jobs child JOIN descendants d ON child.parent_id=d.id
	), active AS (
		SELECT id,state FROM sk_jobs WHERE id IN (SELECT id FROM descendants)
		AND state NOT IN ('done','failed','dead','cancelled')
	)
	UPDATE sk_jobs j SET state='cancelled',pending_children=0,cancel_requested_at=now(),finished_at=now(),next_attempt_at=NULL
	FROM active a WHERE j.id=a.id AND j.state NOT IN ('done','failed','dead','cancelled')
	RETURNING j.id,a.state`, id)
	if err != nil {
		return err
	}
	type entry struct{ ID, State string }
	cancelled, err := pgx.CollectRows(rows, pgx.RowToStructByPos[entry])
	if err != nil {
		return err
	}
	for _, j := range cancelled {
		if j.State == "running" {
			_ = s.inspector.CancelProcessing(j.ID)
		}
	}
	return nil
}
