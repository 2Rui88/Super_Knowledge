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

	"github.com/jackc/pgx/v5"
)

const chunkRunes = 800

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

func split(document Document, version string) []Chunk {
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

func (s Store) EnsureLibrary(ctx context.Context, tenant string, library Library) error {
	if tenant == "" || library.ID == "" || strings.TrimSpace(library.Name) == "" ||
		(!library.Keyword && library.EmbeddingModel == "") {
		return errors.New("invalid library configuration")
	}
	tag, err := s.Pool.Exec(ctx, `
		INSERT INTO kb_libraries (tenant_id,id,name,keyword_enabled,embedding_model)
		VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (tenant_id,id) DO UPDATE SET name=excluded.name
		WHERE kb_libraries.keyword_enabled=excluded.keyword_enabled
			AND kb_libraries.embedding_model=excluded.embedding_model`,
		tenant, library.ID, library.Name, library.Keyword, library.EmbeddingModel)
	if err == nil && tag.RowsAffected() == 0 {
		return errors.New("changing an existing library's index configuration requires rebuilding that library")
	}
	return err
}

type indexEntry struct {
	chunk  string
	source string
	kind   string
	text   string
	vector any
}

func (s Store) Ingest(ctx context.Context, tenant string, document Document) (IngestResult, error) {
	if document.ID == "" || document.Library == "" || strings.TrimSpace(document.Title) == "" || strings.TrimSpace(document.Markdown) == "" {
		return IngestResult{}, errors.New("document id, library, title and markdown are required")
	}
	var model string
	if err := s.Pool.QueryRow(ctx, "SELECT embedding_model FROM kb_libraries WHERE tenant_id=$1 AND id=$2",
		tenant, document.Library).Scan(&model); err != nil {
		return IngestResult{}, fmt.Errorf("load library for ingest: %w", err)
	}
	extra, err := json.Marshal(document.Questions)
	if err != nil {
		return IngestResult{}, err
	}
	version := fingerprint(document.Title + "\x00" + strings.ReplaceAll(document.Markdown, "\r\n", "\n") + "\x00" + string(extra))
	chunks := split(document, version)
	if len(chunks) == 0 {
		return IngestResult{}, errors.New("document has no indexable content")
	}
	for ordinal := range document.Questions {
		if ordinal < 1 || ordinal > len(chunks) {
			return IngestResult{}, fmt.Errorf("generated question references nonexistent chunk %d", ordinal)
		}
	}
	entries := make([]indexEntry, 0, len(chunks))
	for _, chunk := range chunks {
		text := strings.Join(nonempty([]string{chunk.Title, chunk.Section, chunk.Body}), "\n")
		entries = append(entries, indexEntry{chunk: chunk.ID, source: chunk.ID, kind: "chunk", text: text})
		for index, question := range document.Questions[chunk.Ordinal] {
			if strings.TrimSpace(question) != "" {
				entries = append(entries, indexEntry{chunk: chunk.ID, source: fmt.Sprintf("%s-%d", chunk.ID, index), kind: "question", text: question})
			}
		}
	}
	if model != "" {
		if s.Embedder == nil || s.Embedder.ID() != model {
			return IngestResult{}, fmt.Errorf("embedding adapter for library model %q is unavailable", model)
		}
		for start := 0; start < len(entries); start += 32 {
			batch := entries[start:min(start+32, len(entries))]
			input := make([]string, len(batch))
			for i := range batch {
				input[i] = batch[i].text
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
				batch[i].vector = VectorLiteral(vector)
			}
		}
	}
	if err := s.publish(ctx, tenant, document, version, model, chunks, entries); err != nil {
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

func (s Store) publish(ctx context.Context, tenant string, document Document, version, model string, chunks []Chunk, entries []indexEntry) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// The document upsert serializes concurrent publications of the same document.
	if _, err := tx.Exec(ctx, `INSERT INTO kb_documents (tenant_id,library_id,id,current_version,tags)
		VALUES ($1,$2,$3,$4,$5) ON CONFLICT (tenant_id,library_id,id) DO UPDATE
		SET current_version=excluded.current_version,tags=excluded.tags,active=true`,
		tenant, document.Library, document.ID, version, nonNil(document.Tags)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE kb_index_entries SET is_enabled=false
		WHERE tenant_id=$1 AND knowledge_base_id=$2 AND knowledge_id=$3 AND is_enabled`,
		tenant, document.Library, document.ID); err != nil {
		return err
	}
	batch := &pgx.Batch{}
	for _, chunk := range chunks {
		batch.Queue(`INSERT INTO kb_chunks
			(tenant_id,id,library_id,document_id,version,ordinal,title,section,body,start_line,end_line)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT (tenant_id,id) DO NOTHING`,
			tenant, chunk.ID, chunk.Library, chunk.Document, chunk.Version, chunk.Ordinal, chunk.Title,
			chunk.Section, chunk.Body, chunk.StartLine, chunk.EndLine)
	}
	for _, entry := range entries {
		batch.Queue(`INSERT INTO kb_index_entries
			(tenant_id,knowledge_base_id,knowledge_id,chunk_id,source_id,source_type,content,embedding,embedding_model)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8::text::vector,$9)
			ON CONFLICT (tenant_id,source_id,source_type) DO UPDATE SET
			content=excluded.content,embedding=excluded.embedding,is_enabled=true`,
			tenant, document.Library, document.ID, entry.chunk, entry.source, entry.kind, entry.text, entry.vector, model)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("publish chunks and index rows: %w", err)
	}
	return tx.Commit(ctx)
}
