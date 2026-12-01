package postgres

import (
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"superknowledge/internal/run"
)

func keyArgs(k run.Key) []any {
	return []any{k.Tenant, k.Actor, k.Agent, k.Session}
}

type Runs struct{ Pool *pgxpool.Pool }

const columns = `id,assistant_id,tenant,actor,agent,session,question,status,answer,reason,usage,scope,event_sequence,created_at`

func scanRun(row pgx.Row) (run.Run, error) {
	var r run.Run
	err := row.Scan(&r.ID, &r.AssistantID, &r.Key.Tenant, &r.Key.Actor, &r.Key.Agent, &r.Key.Session, &r.Question,
		&r.Status, &r.Answer, &r.Reason, &r.Usage, &r.Scope, &r.Sequence, &r.Created)
	if errors.Is(err, pgx.ErrNoRows) {
		err = run.ErrNotFound
	}
	return r, err
}
