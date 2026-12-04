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
	"superknowledge/internal/pybridge"
)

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
