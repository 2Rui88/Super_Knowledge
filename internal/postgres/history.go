package postgres

import (
	"context"
	"encoding/json"
	"time"

	"superknowledge/internal/model"
	"superknowledge/internal/run"

	"github.com/jackc/pgx/v5"
)

const keyFilter = "tenant=$1 AND actor=$2 AND agent=$3 AND session=$4"

func appendHistory(ctx context.Context, tx pgx.Tx, key run.Key, id string, messages []model.Message) ([]run.Record, error) {
	args := append(keyArgs(key), len(messages))
	var head int64
	if err := tx.QueryRow(ctx, "UPDATE sk_sessions SET last_sequence=last_sequence+$5 WHERE "+keyFilter+
		" RETURNING last_sequence", args...).Scan(&head); err != nil {
		return nil, err
	}
	records := make([]run.Record, len(messages))
	batch := &pgx.Batch{}
	for i, msg := range messages {
		seq := head - int64(len(messages)-1-i)
		records[i] = run.Record{Sequence: seq, Message: msg}
		batch.Queue("INSERT INTO sk_history VALUES ($1,$2,$3,$4,$5,$6,$7)", append(keyArgs(key), seq, id, msg)...)
	}
	return records, tx.SendBatch(ctx, batch).Close()
}

func (s Runs) Head(ctx context.Context, key run.Key) (int64, error) {
	var seq int64
	err := s.Pool.QueryRow(ctx, "SELECT last_sequence FROM sk_sessions WHERE "+keyFilter, keyArgs(key)...).Scan(&seq)
	return seq, err
}

func (s Runs) Recent(ctx context.Context, key run.Key, limit int) ([]run.Record, error) {
	return s.history(ctx, `SELECT sequence,message FROM (
		SELECT sequence,message FROM sk_history WHERE `+keyFilter+
		` ORDER BY sequence DESC LIMIT $5) recent ORDER BY sequence`, append(keyArgs(key), limit)...)
}

func (s Runs) HistoryRange(ctx context.Context, key run.Key, after, through int64, limit int) ([]run.Record, error) {
	return s.history(ctx, "SELECT sequence,message FROM sk_history WHERE "+keyFilter+
		" AND sequence>$5 AND sequence<=$6 ORDER BY sequence LIMIT $7", append(keyArgs(key), after, through, limit)...)
}

func (s Runs) history(ctx context.Context, statement string, args ...any) ([]run.Record, error) {
	rows, err := s.Pool.Query(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := []run.Record{}
	for rows.Next() {
		var item run.Record
		if err := rows.Scan(&item.Sequence, &item.Message); err != nil {
			return nil, err
		}
		records = append(records, item)
	}
	return records, rows.Err()
}

func (s Runs) Summary(ctx context.Context, key run.Key) (run.Summary, error) {
	var summary run.Summary
	err := s.Pool.QueryRow(ctx, "SELECT summary_through,summary FROM sk_sessions WHERE "+keyFilter,
		keyArgs(key)...).Scan(&summary.Through, &summary.Text)
	return summary, err
}

func (s Runs) UpdateSummary(ctx context.Context, key run.Key, prior int64, next run.Summary) (bool, error) {
	tag, err := s.Pool.Exec(ctx, "UPDATE sk_sessions SET summary_through=$6,summary=$7 WHERE "+
		keyFilter+" AND summary_through=$5 AND last_sequence >= $6 AND summary_through<$6",
		append(keyArgs(key), prior, next.Through, next.Text)...)
	return tag.RowsAffected() == 1, err
}

func (s Runs) SummaryCandidates(ctx context.Context, principal run.Key, threshold int) ([]run.Key, error) {
	rows, err := s.Pool.Query(ctx, `SELECT tenant,actor,agent,session FROM sk_sessions
		WHERE last_sequence-summary_through >= $1 AND tenant=$2 AND actor=$3 AND agent=$4 ORDER BY last_sequence-summary_through DESC LIMIT 16`, threshold, principal.Tenant, principal.Actor, principal.Agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []run.Key{}
	for rows.Next() {
		var key run.Key
		if err := rows.Scan(&key.Tenant, &key.Actor, &key.Agent, &key.Session); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

func (s Runs) LockSummary(ctx context.Context, key run.Key) (func(), bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	release := func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = tx.Rollback(cleanup)
	}
	encoded, _ := json.Marshal(key)
	var acquired bool
	if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))", "superknowledge:summary:"+string(encoded)).Scan(&acquired); err != nil || !acquired {
		release()
		return nil, false, err
	}
	return release, true, nil
}
