package kb

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

func (s Store) IngestCorpus(ctx context.Context, tenant, dir string) ([]IngestResult, error) {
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
			Document
			File string `json:"file"`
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
		d := Library{ID: lib.ID, Name: lib.Name, Keyword: lib.Keyword}
		if lib.Vector {
			if s.Embedder == nil {
				return nil, fmt.Errorf("library %s requires an embedding adapter", lib.ID)
			}
			d.EmbeddingModel = s.Embedder.ID()
		}
		if err := s.EnsureLibrary(ctx, tenant, d); err != nil {
			return nil, fmt.Errorf("register %s: %w", lib.ID, err)
		}
	}
	results := make([]IngestResult, 0, len(corpus.Documents))
	for _, item := range corpus.Documents {
		payload, err := root.ReadFile(item.File)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", item.File, err)
		}
		item.Markdown = string(payload)
		result, err := s.Ingest(ctx, tenant, item.Document)
		if err != nil {
			return nil, fmt.Errorf("ingest %s: %w", item.ID, err)
		}
		results = append(results, result)
	}
	return results, nil
}
