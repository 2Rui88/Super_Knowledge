package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"superknowledge/internal/docreader"
	"superknowledge/internal/ingestion"
	"superknowledge/internal/jobs"
	"superknowledge/internal/kb"
	"superknowledge/internal/postgres"
	"superknowledge/internal/pybridge"

	"github.com/jackc/pgx/v5"
)

// These retrieval tests publish fixtures directly. Upload and seed tests use the queue.
type directIngest struct {
	kb.Service
	store postgres.Knowledge
}

func (s directIngest) Ingest(ctx context.Context, tenant string, doc kb.Document) (kb.IngestResult, error) {
	prepared, err := s.Prepare(ctx, tenant, doc)
	if err != nil {
		return kb.IngestResult{}, err
	}
	err = pgx.BeginFunc(ctx, s.store.Pool, func(tx pgx.Tx) error {
		return s.store.PublishTx(ctx, tx, tenant, prepared.Document, prepared.Result.Version,
			prepared.Model, prepared.Chunks, prepared.Entries)
	})
	return prepared.Result, err
}

func (e testEnv) publish(t *testing.T, service kb.Service, tenant string, doc kb.Document) (kb.IngestResult, error) {
	t.Helper()
	return (directIngest{service, postgres.Knowledge{Pool: e.sql.Pool}}).Ingest(e.ctx, tenant, doc)
}

// localReader runs the Python packages from the repository root as subprocesses, the way the
// app works without the helper services.
func localReader(t *testing.T) *docreader.Reader {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := docreader.New(pybridge.Options{Timeout: 2 * time.Minute}, pybridge.Local{Dir: root})
	if err != nil {
		t.Fatal(err)
	}
	return reader
}

func waitIngest(t *testing.T, ctx context.Context, base, library string, body io.ReadCloser, want string) kb.IngestResult {
	t.Helper()
	status := waitIngestionStatus(t, ctx, base, library, body)
	if status.State != want {
		t.Fatalf("ingestion state %s, want %s: %s", status.State, want, status.Error)
	}
	var result kb.IngestResult
	if want == "done" {
		if err := json.Unmarshal(status.Result, &result); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func waitIngestionStatus(t *testing.T, ctx context.Context, base, library string, body io.ReadCloser) ingestion.Status {
	t.Helper()
	var status ingestion.Status
	readJSON(t, body, &status)
	for !jobs.Terminal(status.State) {
		select {
		case <-ctx.Done():
			t.Fatalf("ingestion %s still %s: %v", status.ID, status.State, ctx.Err())
		case <-time.After(75 * time.Millisecond):
		}
		code, body := send(t, ctx, http.MethodGet, base+"/api/knowledge-bases/"+library+"/ingestions/"+status.ID, nil, nil, true)
		if code != http.StatusOK {
			body.Close()
			t.Fatalf("ingestion status HTTP %d", code)
		}
		status = ingestion.Status{}
		readJSON(t, body, &status)
	}
	return status
}
