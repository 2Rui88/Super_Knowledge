package run

import (
	"context"

	"superknowledge/internal/model"

	"github.com/jackc/pgx/v5"
)

const keyFilter = "tenant=$1 AND actor=$2 AND agent=$3 AND session=$4"

func appendHistory(ctx context.Context, tx pgx.Tx, key Key, id string, messages []model.Message) ([]Record, error) {
	args := append(key.Args(), len(messages))
	var head int64
	if err := tx.QueryRow(ctx, "UPDATE sk_sessions SET last_sequence=last_sequence+$5 WHERE "+keyFilter+
		" RETURNING last_sequence", args...).Scan(&head); err != nil {
		return nil, err
	}
	records := make([]Record, len(messages))
	batch := &pgx.Batch{}
	for i, msg := range messages {
		seq := head - int64(len(messages)-1-i)
		records[i] = Record{Sequence: seq, Message: msg}
		batch.Queue("INSERT INTO sk_history VALUES ($1,$2,$3,$4,$5,$6,$7)", append(key.Args(), seq, id, msg)...)
	}
	return records, tx.SendBatch(ctx, batch).Close()
}

func (s Store) Head(ctx context.Context, key Key) (int64, error) {
	var seq int64
	err := s.Pool.QueryRow(ctx, "SELECT last_sequence FROM sk_sessions WHERE "+keyFilter, key.Args()...).Scan(&seq)
	return seq, err
}

func (s Store) Recent(ctx context.Context, key Key, limit int) ([]Record, error) {
	return s.history(ctx, `SELECT sequence,message FROM (
		SELECT sequence,message FROM sk_history WHERE `+keyFilter+
		` ORDER BY sequence DESC LIMIT $5) recent ORDER BY sequence`, append(key.Args(), limit)...)
}

func (s Store) HistoryRange(ctx context.Context, key Key, after, through int64, limit int) ([]Record, error) {
	return s.history(ctx, "SELECT sequence,message FROM sk_history WHERE "+keyFilter+
		" AND sequence>$5 AND sequence<=$6 ORDER BY sequence LIMIT $7", append(key.Args(), after, through, limit)...)
}

func (s Store) history(ctx context.Context, statement string, args ...any) ([]Record, error) {
	rows, err := s.Pool.Query(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := []Record{}
	for rows.Next() {
		var item Record
		if err := rows.Scan(&item.Sequence, &item.Message); err != nil {
			return nil, err
		}
		records = append(records, item)
	}
	return records, rows.Err()
}

func (s Store) Summary(ctx context.Context, key Key) (Summary, error) {
	var summary Summary
	err := s.Pool.QueryRow(ctx, "SELECT summary_through,summary FROM sk_sessions WHERE "+keyFilter,
		key.Args()...).Scan(&summary.Through, &summary.Text)
	return summary, err
}

func (s Store) UpdateSummary(ctx context.Context, key Key, prior int64, next Summary) (bool, error) {
	tag, err := s.Pool.Exec(ctx, "UPDATE sk_sessions SET summary_through=$6,summary=$7 WHERE "+
		keyFilter+" AND summary_through=$5 AND last_sequence >= $6 AND summary_through<$6",
		append(key.Args(), prior, next.Through, next.Text)...)
	return tag.RowsAffected() == 1, err
}

func (s Store) SummaryCandidates(ctx context.Context, principal Key, threshold int) ([]Key, error) {
	rows, err := s.Pool.Query(ctx, `SELECT tenant,actor,agent,session FROM sk_sessions
		WHERE last_sequence-summary_through >= $1 AND tenant=$2 AND actor=$3 AND agent=$4 ORDER BY last_sequence-summary_through DESC LIMIT 16`, threshold, principal.Tenant, principal.Actor, principal.Agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []Key{}
	for rows.Next() {
		var key Key
		if err := rows.Scan(&key.Tenant, &key.Actor, &key.Agent, &key.Session); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}
