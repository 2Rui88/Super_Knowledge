package run

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"superknowledge/internal/kb"
	"superknowledge/internal/model"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("run or citation not found")
	ErrActive   = errors.New("this session already has an active run")
	ErrTerminal = errors.New("run is no longer active")
)

type Key struct {
	Tenant  string
	Actor   string
	Agent   string
	Session string
}

func (k Key) Args() []any {
	return []any{k.Tenant, k.Actor, k.Agent, k.Session}
}

type Run struct {
	Key         Key         `json:"-"`
	ID          string      `json:"run_id"`
	AssistantID string      `json:"assistant_message_id"`
	Question    string      `json:"question"`
	Status      string      `json:"status"`
	Answer      string      `json:"answer"`
	Reason      string      `json:"reason,omitempty"`
	Usage       model.Usage `json:"usage"`
	Scope       kb.Scope    `json:"-"`
	Sequence    int64       `json:"last_event_id"`
	Created     time.Time   `json:"created_at"`
}

func (r Run) Done() bool {
	return r.Status == "completed" || r.Status == "failed" || r.Status == "stopped"
}

type Citation struct {
	ID     string   `json:"citation_id"`
	Handle string   `json:"handle"`
	Chunk  kb.Chunk `json:"source"`
}

type Event struct {
	Sequence int64
	Kind     string
	Data     json.RawMessage
}

type Step struct {
	Round    int             `json:"round"`
	Position int             `json:"position"`
	Call     model.ToolCall  `json:"call"`
	Result   json.RawMessage `json:"result"`
	TookMS   int64           `json:"took_ms"`
}

type Record struct {
	Sequence int64         `json:"sequence"`
	Message  model.Message `json:"message"`
}

type Summary struct {
	Through int64  `json:"through"`
	Text    string `json:"summary"`
}

type Store struct{ Pool *pgxpool.Pool }

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

const columns = `id,assistant_id,tenant,actor,agent,session,question,status,answer,reason,usage,scope,event_sequence,created_at`

func scan(row pgx.Row) (Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.AssistantID, &r.Key.Tenant, &r.Key.Actor, &r.Key.Agent, &r.Key.Session, &r.Question,
		&r.Status, &r.Answer, &r.Reason, &r.Usage, &r.Scope, &r.Sequence, &r.Created)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return r, err
}
