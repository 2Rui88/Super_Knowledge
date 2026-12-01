package kb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode"
)

var heading = regexp.MustCompile(`^(#{1,6})[ \t]+(.+)$`)

type IngestResult struct {
	Document  string `json:"document"`
	Version   string `json:"version"`
	Chunks    int    `json:"chunks"`
	IndexRows int    `json:"index_rows"`
}

func fingerprint(text string) string {
	digest := sha256.Sum256([]byte(text))
	return hex.EncodeToString(digest[:])
}

func split(document Document, version string, chunkRunes int) []Chunk {
	var chunks []Chunk
	var outline [6]string
	var lines []string
	start := 0
	flush := func(end int) {
		if len(lines) == 0 {
			return
		}
		section := strings.Join(nonempty(outline[:]), " / ")
		body := []rune(strings.Join(lines, "\n"))
		for len(body) > 0 {
			cut := min(len(body), chunkRunes)
			if cut < len(body) {
				for i := cut - 1; i > cut/2; i-- {
					if unicode.IsSpace(body[i]) || strings.ContainsRune("。？！；", body[i]) {
						cut = i + 1
						break
					}
				}
			}
			part := strings.TrimSpace(string(body[:cut]))
			body = body[cut:]
			if part == "" {
				continue
			}
			ordinal := len(chunks) + 1
			id := fingerprint(fmt.Sprintf("%s\x00%s\x00%s\x00%d", document.Library, document.ID, version, ordinal))
			chunks = append(chunks, Chunk{
				ID: id, Library: document.Library, Document: document.ID, Version: version,
				Title: document.Title, Section: section, Body: part, Ordinal: ordinal, StartLine: start, EndLine: end,
			})
		}
		lines = nil
	}
	inFence := false
	var fence byte
	rawLines := strings.Split(strings.ReplaceAll(document.Markdown, "\r\n", "\n"), "\n")
	for index, raw := range rawLines {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "\x60\x60\x60") || strings.HasPrefix(trimmed, "~~~") {
			if !inFence {
				inFence, fence = true, trimmed[0]
			} else if fence == trimmed[0] {
				inFence = false
			}
		}
		if !inFence {
			if match := heading.FindStringSubmatch(trimmed); match != nil {
				flush(index)
				level := len(match[1]) - 1
				outline[level] = strings.TrimSpace(match[2])
				clear(outline[level+1:])
				continue
			}
			if trimmed == "" {
				flush(index)
				continue
			}
		}
		if len(lines) == 0 {
			start = index + 1
		}
		lines = append(lines, raw)
	}
	flush(len(rawLines))
	return chunks
}

func nonempty(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			result = append(result, value)
		}
	}
	return result
}

func (s Service) EnsureLibrary(ctx context.Context, tenant string, library Library) error {
	if tenant == "" || library.ID == "" || strings.TrimSpace(library.Name) == "" ||
		(!library.Keyword && library.EmbeddingModel == "") {
		return errors.New("invalid library configuration")
	}
	return s.Repository.EnsureLibrary(ctx, tenant, library)
}

func (s Service) Ingest(ctx context.Context, tenant string, document Document) (IngestResult, error) {
	if document.ID == "" || document.Library == "" || strings.TrimSpace(document.Title) == "" || strings.TrimSpace(document.Markdown) == "" {
		return IngestResult{}, errors.New("document id, library, title and markdown are required")
	}
	model, err := s.Repository.LibraryEmbeddingModel(ctx, tenant, document.Library)
	if err != nil {
		return IngestResult{}, fmt.Errorf("load library for ingest: %w", err)
	}
	extra, err := json.Marshal(document.Questions)
	if err != nil {
		return IngestResult{}, err
	}
	source := document.Title + "\x00" + strings.ReplaceAll(document.Markdown, "\r\n", "\n") + "\x00" + string(extra)
	// Preserve IDs already published under the original chunking rule.
	// A different size changes the layout and must create a distinct version.
	if s.Settings.ChunkRunes != 800 {
		source = fmt.Sprintf("%s\x00chunk-runes=%d", source, s.Settings.ChunkRunes)
	}
	version := fingerprint(source)
	chunks := split(document, version, s.Settings.ChunkRunes)
	if len(chunks) == 0 {
		return IngestResult{}, errors.New("document has no indexable content")
	}
	for ordinal := range document.Questions {
		if ordinal < 1 || ordinal > len(chunks) {
			return IngestResult{}, fmt.Errorf("generated question references nonexistent chunk %d", ordinal)
		}
	}
	entries := make([]IndexEntry, 0, len(chunks))
	for _, chunk := range chunks {
		text := strings.Join(nonempty([]string{chunk.Title, chunk.Section, chunk.Body}), "\n")
		entries = append(entries, IndexEntry{ChunkID: chunk.ID, SourceID: chunk.ID, SourceType: "chunk", Text: text})
		for index, question := range document.Questions[chunk.Ordinal] {
			if strings.TrimSpace(question) != "" {
				entries = append(entries, IndexEntry{ChunkID: chunk.ID, SourceID: fmt.Sprintf("%s-%d", chunk.ID, index), SourceType: "question", Text: question})
			}
		}
	}
	if model != "" {
		if s.Embedder == nil || s.Embedder.ID() != model {
			return IngestResult{}, fmt.Errorf("embedding adapter for library model %q is unavailable", model)
		}
		for start := 0; start < len(entries); start += s.Settings.EmbeddingBatch {
			batch := entries[start:min(start+s.Settings.EmbeddingBatch, len(entries))]
			input := make([]string, len(batch))
			for i := range batch {
				input[i] = batch[i].Text
			}
			vectors, err := s.Embedder.Embed(ctx, input)
			if err != nil {
				return IngestResult{}, fmt.Errorf("embed document: %w", err)
			}
			if len(vectors) != len(batch) {
				return IngestResult{}, errors.New("embedding response count does not match input")
			}
			for i, vector := range vectors {
				if err := validateVector(vector); err != nil {
					return IngestResult{}, err
				}
				batch[i].Vector = vector
			}
		}
	}
	if err := s.Repository.Publish(ctx, tenant, document, version, model, chunks, entries); err != nil {
		return IngestResult{}, err
	}
	return IngestResult{Document: document.ID, Version: version, Chunks: len(chunks), IndexRows: len(entries)}, nil
}

func validateVector(vector []float32) error {
	if len(vector) != Dimensions {
		return fmt.Errorf("expected %d embedding dimensions, got %d", Dimensions, len(vector))
	}
	var norm float64
	for _, value := range vector {
		norm += float64(value) * float64(value)
	}
	if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
		return errors.New("embedding must be a finite nonzero vector")
	}
	return nil
}
