package corpus

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"superknowledge/internal/kb"
)

type Writer interface {
	EnsureLibrary(context.Context, string, kb.Library) error
	Ingest(context.Context, string, kb.Document) (kb.IngestResult, error)
}

func Ingest(ctx context.Context, s Writer, embeddingModel, tenant, dir string) ([]kb.IngestResult, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.Open("manifest.json")
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var corpus struct {
		Libraries []struct {
			ID      string
			Name    string
			Keyword bool
			Vector  bool
		}
		Documents []struct {
			kb.Document
			File      string `json:"file"`
			HeaderRow int    `json:"header_row,omitempty"`
		}
	}
	decoder := json.NewDecoder(io.LimitReader(file, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&corpus); err != nil {
		return nil, fmt.Errorf("parse corpus manifest: %w", err)
	}
	if len(corpus.Libraries) == 0 || len(corpus.Documents) == 0 {
		return nil, fmt.Errorf("corpus needs libraries and documents")
	}
	for _, lib := range corpus.Libraries {
		d := kb.Library{ID: lib.ID, Name: lib.Name, Keyword: lib.Keyword}
		if lib.Vector {
			if embeddingModel == "" {
				return nil, fmt.Errorf("library %s requires an embedding adapter", lib.ID)
			}
			d.EmbeddingModel = embeddingModel
		}
		if err := s.EnsureLibrary(ctx, tenant, d); err != nil {
			return nil, fmt.Errorf("register %s: %w", lib.ID, err)
		}
	}
	results := make([]kb.IngestResult, 0, len(corpus.Documents))
	for _, item := range corpus.Documents {
		payload, err := root.ReadFile(item.File)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", item.File, err)
		}
		if kb.IsExcel(item.File) {
			item.Workbook = &kb.Workbook{Filename: filepath.Base(item.File), Content: payload, HeaderRow: item.HeaderRow}
		} else if kb.IsWord(item.File) {
			item.Word = &kb.WordFile{Filename: filepath.Base(item.File), Content: payload}
		} else {
			item.Markdown = string(payload)
		}
		result, err := s.Ingest(ctx, tenant, item.Document)
		if err != nil {
			return nil, fmt.Errorf("ingest %s: %w", item.ID, err)
		}
		results = append(results, result)
	}
	return results, nil
}
