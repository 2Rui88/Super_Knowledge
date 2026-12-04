package main

import (
	"path/filepath"
	"testing"
	"time"

	"superknowledge/internal/docreader"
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
