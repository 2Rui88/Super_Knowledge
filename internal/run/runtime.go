package run

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"superknowledge/internal/kb"
	"superknowledge/internal/model"

	"github.com/jackc/pgx/v5"
)

func ID() string { return strings.ToLower(rand.Text()) }

func (s Store) Start(ctx context.Context, key Key, requestID, question string, scope kb.Scope) (Run, bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return Run{}, false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO sk_sessions (tenant,actor,agent,session)
		VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, key.Args()...); err != nil {
		return Run{}, false, err
	}
	var seq int64
	if err := tx.QueryRow(ctx, `SELECT last_sequence FROM sk_sessions
		WHERE tenant=$1 AND actor=$2 AND agent=$3 AND session=$4 FOR UPDATE`, key.Args()...).Scan(&seq); err != nil {
		return Run{}, false, err
	}
	args := append(key.Args(), requestID)
	prior, err := scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM sk_runs
		WHERE tenant=$1 AND actor=$2 AND agent=$3 AND session=$4 AND request_id=$5`, args...))
	if err == nil {
		return prior, false, tx.Commit(ctx)
	}
	if !errors.Is(err, ErrNotFound) {
		return Run{}, false, err
	}
	var active bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM sk_runs
		WHERE tenant=$1 AND actor=$2 AND agent=$3 AND session=$4 AND status IN ('queued','running'))`, key.Args()...).Scan(&active); err != nil {
		return Run{}, false, err
	}
	if active {
		return Run{}, false, ErrActive
	}
	args = append(args, ID(), question, scope, ID())
	r, err := scan(tx.QueryRow(ctx, `INSERT INTO sk_runs (tenant,actor,agent,session,request_id,id,question,scope,assistant_id,status)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'queued') RETURNING `+columns, args...))
	if err != nil {
		return Run{}, false, err
	}
	return r, true, tx.Commit(ctx)
}

func (s Store) Get(ctx context.Context, id, tenant, actor, agent string) (Run, error) {
	return scan(s.Pool.QueryRow(ctx, "SELECT "+columns+" FROM sk_runs WHERE id=$1 AND tenant=$2 AND actor=$3 AND agent=$4", id, tenant, actor, agent))
}

func (s Store) Claim(ctx context.Context, principal Key) (Run, error) {
	return scan(s.Pool.QueryRow(ctx, `UPDATE sk_runs SET status='running',started_at=now() WHERE id=(
		SELECT id FROM sk_runs WHERE status='queued' AND tenant=$1 AND actor=$2 AND agent=$3 ORDER BY created_at,id LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING `+columns, principal.Tenant, principal.Actor, principal.Agent))
}

func (s Store) RecordStep(ctx context.Context, id string, step Step) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO sk_steps (run_id,round,position,call_id,tool,arguments,result,took_ms)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, id, step.Round, step.Position, step.Call.ID, step.Call.Function.Name,
		step.Call.Function.Arguments, step.Result, step.TookMS)
	return err
}

func (s Store) Steps(ctx context.Context, id string) ([]Step, error) {
	rows, err := s.Pool.Query(ctx, `SELECT round,position,call_id,tool,arguments,result,took_ms
		FROM sk_steps WHERE run_id=$1 ORDER BY round,position`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	steps := []Step{}
	for rows.Next() {
		var step Step
		step.Call.Type = "function"
		if err := rows.Scan(&step.Round, &step.Position, &step.Call.ID, &step.Call.Function.Name, &step.Call.Function.Arguments, &step.Result, &step.TookMS); err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, rows.Err()
}

func (s Store) Emit(ctx context.Context, id, kind string, data any) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	content, err := json.Marshal(data)
	if err != nil {
		return err
	}
	var delta struct{ Text string }
	if kind == "answer_delta" {
		if err := json.Unmarshal(content, &delta); err != nil {
			return err
		}
	}
	var seq int64
	err = tx.QueryRow(ctx, `UPDATE sk_runs SET event_sequence=event_sequence+1,
		answer=CASE WHEN $2='answer_reset' THEN '' WHEN $2='answer_delta' THEN answer||$3 ELSE answer END
		WHERE id=$1 AND status='running' RETURNING event_sequence`, id, kind, delta.Text).Scan(&seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTerminal
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "INSERT INTO sk_events VALUES ($1,$2,$3,$4)", id, seq, kind, content); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s Store) Events(ctx context.Context, id string, after int64) ([]Event, error) {
	rows, err := s.Pool.Query(ctx, `SELECT sequence,kind,data FROM sk_events WHERE run_id=$1 AND sequence>$2
		ORDER BY sequence LIMIT 128`, id, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := []Event{}
	for rows.Next() {
		var event Event
		if err := rows.Scan(&event.Sequence, &event.Kind, &event.Data); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

type Outcome struct {
	Status    string
	Answer    string
	Reason    string
	Usage     model.Usage
	History   []model.Message
	Citations []Citation
}

func (s Store) Finish(ctx context.Context, r Run, outcome Outcome) ([]Record, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var seq int64
	err = tx.QueryRow(ctx, `UPDATE sk_runs SET status=$2,answer=CASE WHEN $2 IN ('stopped','failed') AND $3='' THEN answer ELSE $3 END,
		reason=$4,usage=$5,finished_at=now(),event_sequence=event_sequence+1
		WHERE id=$1 AND status IN ('queued','running') RETURNING event_sequence,answer`,
		r.ID, outcome.Status, outcome.Answer, outcome.Reason, outcome.Usage).Scan(&seq, &outcome.Answer)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTerminal
	}
	if err != nil {
		return nil, err
	}
	stored := []Record{}
	if outcome.Status == "completed" {
		stored, err = appendHistory(ctx, tx, r.Key, r.ID, outcome.History)
		if err != nil {
			return nil, err
		}
		for _, cite := range outcome.Citations {
			if _, err := tx.Exec(ctx, "INSERT INTO sk_citations (id,run_id,handle,tenant,chunk_id) VALUES ($1,$2,$3,$4,$5)",
				cite.ID, r.ID, cite.Handle, r.Key.Tenant, cite.Chunk.ID); err != nil {
				return nil, err
			}
		}
	}
	kind := map[string]string{"completed": "complete", "stopped": "stopped", "failed": "error"}[outcome.Status]
	if kind == "" {
		return nil, fmt.Errorf("unknown terminal state %q", outcome.Status)
	}
	refs := make([]map[string]string, 0, len(outcome.Citations))
	for _, cite := range outcome.Citations {
		refs = append(refs, map[string]string{"id": cite.ID, "handle": cite.Handle, "title": cite.Chunk.Title})
	}
	payload := map[string]any{"status": outcome.Status, "answer": outcome.Answer,
		"reason": outcome.Reason, "usage": outcome.Usage, "citations": refs}
	if _, err := tx.Exec(ctx, "INSERT INTO sk_events VALUES ($1,$2,$3,$4)", r.ID, seq, kind, payload); err != nil {
		return nil, err
	}
	return stored, tx.Commit(ctx)
}

func (s Store) Stale(ctx context.Context, principal Key, age time.Duration) ([]Run, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+columns+` FROM sk_runs WHERE status='running' AND tenant=$2 AND actor=$3 AND agent=$4
		AND started_at < now() - $1*interval '1 second' ORDER BY started_at LIMIT 20`, int(age.Seconds()), principal.Tenant, principal.Actor, principal.Agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []Run
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

func (s Store) Citation(ctx context.Context, id, tenant, actor, agent string) (string, kb.Scope, error) {
	var chunkID string
	var scope kb.Scope
	err := s.Pool.QueryRow(ctx, `SELECT c.chunk_id,r.scope FROM sk_citations c JOIN sk_runs r ON r.id=c.run_id
		WHERE c.id=$1 AND r.tenant=$2 AND r.actor=$3 AND r.agent=$4`, id, tenant, actor, agent).Scan(&chunkID, &scope)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return chunkID, scope, err
}

func (s Store) CitationList(ctx context.Context, id string) ([]map[string]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT c.id,c.handle,k.title FROM sk_citations c JOIN kb_chunks k
		ON k.tenant_id=c.tenant AND k.id=c.chunk_id WHERE c.run_id=$1 ORDER BY c.handle`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	refs := []map[string]string{}
	for rows.Next() {
		var id, handle, title string
		if err := rows.Scan(&id, &handle, &title); err != nil {
			return nil, err
		}
		refs = append(refs, map[string]string{"id": id, "handle": handle, "title": title})
	}
	return refs, rows.Err()
}
