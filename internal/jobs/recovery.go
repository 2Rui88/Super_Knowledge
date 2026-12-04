package jobs

import (
	"context"
	"errors"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"
)

func (s *Scheduler) loop(ctx context.Context, interval time.Duration, key int64, work func(context.Context) error) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		operation, cancel := context.WithTimeout(ctx, s.settings.OperationTimeout)
		err := pgx.BeginFunc(operation, s.DB, func(tx pgx.Tx) error {
			var locked bool
			if err := tx.QueryRow(operation, "SELECT pg_try_advisory_xact_lock($1)", key).Scan(&locked); err != nil || !locked {
				return err
			}
			return work(operation)
		})
		cancel()
		if err != nil && ctx.Err() == nil {
			s.log.Warn("maintain queue", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Scheduler) candidates(ctx context.Context, query string, args ...any) ([]Job, error) {
	rows, err := s.DB.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Job, error) { return scan(row) })
}

func (s *Scheduler) deliverMissing(ctx context.Context) error {
	list, err := s.candidates(ctx, `SELECT `+columns+` FROM sk_jobs WHERE state='queued' AND delivered_at IS NULL
  AND created_at < now()-$1::interval AND queue=ANY($2) ORDER BY created_at,id LIMIT $3`,
		s.settings.DeliveryInterval, s.queueNames(), s.settings.BatchSize)
	if err != nil {
		return err
	}
	for _, j := range list {
		if err := s.Deliver(ctx, j); err != nil {
			return err
		}
	}
	return nil
}

func (s *Scheduler) reconcile(ctx context.Context) error {
	list, err := s.candidates(ctx, `SELECT `+columns+` FROM sk_jobs WHERE
  queue=ANY($1) AND ((state IN ('queued','retry') AND delivered_at IS NOT NULL) OR
   (state='running' AND lease_until<=now()) OR
   (state='waiting' AND pending_children=0))
  ORDER BY checked_at NULLS FIRST,id LIMIT $2`, s.queueNames(), s.settings.BatchSize)
	if err != nil {
		return err
	}
	var joined error
	for _, j := range list {
		joined = errors.Join(joined, s.reconcileJob(ctx, j))
	}
	if s.Repair != nil {
		joined = errors.Join(joined, s.Repair(ctx))
	}
	return joined
}

func (s *Scheduler) cancelDisabledVision(ctx context.Context) error {
	list, err := s.candidates(ctx, `SELECT `+columns+` FROM sk_jobs
		WHERE kind=$1 AND queue=$2 AND (state IN ('queued','retry') OR (state='running' AND lease_until<=now()))
		ORDER BY created_at,id LIMIT $3`, PDFVision, s.settings.Tasks[PDFVision].Queue, s.settings.BatchSize)
	if err != nil {
		return err
	}
	for _, j := range list {
		if err := s.Cancel(ctx, j.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Scheduler) reconcileJob(ctx context.Context, j Job) error {
	if j.State == "waiting" {
		return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT id FROM sk_jobs WHERE id=$1 AND state='waiting' AND pending_children=0 FOR UPDATE`, j.ID).Scan(&j.ID); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return nil
				}
				return err
			}
			return s.finalize(ctx, tx, j)
		})
	}
	_, err := s.DB.Exec(ctx, `UPDATE sk_jobs SET checked_at=now() WHERE id=$1`, j.ID)
	if err != nil {
		return err
	}
	info, err := s.inspector.GetTaskInfo(j.Queue, j.ID)
	if errors.Is(err, asynq.ErrTaskNotFound) || errors.Is(err, asynq.ErrQueueNotFound) {
		_, err = s.DB.Exec(ctx, `UPDATE sk_jobs SET state='queued',delivered_at=NULL,next_attempt_at=NULL WHERE id=$1 AND state=$2 AND attempt=$3`, j.ID, j.State, j.Attempt)
		return err
	}
	if err != nil {
		return err
	}
	switch info.State {
	case asynq.TaskStateArchived, asynq.TaskStateCompleted:
		return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE sk_jobs SET state='dead',error=$4,finished_at=now(),next_attempt_at=NULL WHERE id=$1 AND state=$2 AND attempt=$3`, j.ID, j.State, j.Attempt, info.LastErr)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			return s.terminalFailure(ctx, tx, j, "dead", info.LastErr)
		})
	case asynq.TaskStateRetry, asynq.TaskStatePending, asynq.TaskStateScheduled:
		state := "queued"
		var next *time.Time
		if info.State != asynq.TaskStatePending {
			state = "retry"
			next = &info.NextProcessAt
		}
		_, err = s.DB.Exec(ctx, `UPDATE sk_jobs SET state=$4,next_attempt_at=$5 WHERE id=$1 AND state=$2 AND attempt=$3`, j.ID, j.State, j.Attempt, state, next)
		return err
	}
	return nil
}
