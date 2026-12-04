package kb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

type IngestResult struct {
	Document  string            `json:"document"`
	Version   string            `json:"version"`
	Chunks    int               `json:"chunks"`
	IndexRows int               `json:"index_rows"`
	Word      *WordIngestReport `json:"word,omitempty"`
}

type WordIngestReport struct {
	Warnings []string   `json:"warnings,omitempty"`
	Flows    []WordFlow `json:"flows,omitempty"`
}

func fingerprint(text string) string {
	digest := sha256.Sum256([]byte(text))
	return hex.EncodeToString(digest[:])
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

type Prepared struct {
	Document Document
	Result   IngestResult
	Model    string
	Chunks   []Chunk
	Entries  []IndexEntry
}

func (s Service) Ingest(ctx context.Context, tenant string, document Document) (IngestResult, error) {
	prepared, err := s.Prepare(ctx, tenant, document)
	if err != nil {
		return IngestResult{}, err
	}
	if err := s.Repository.Publish(ctx, tenant, prepared.Document, prepared.Result.Version, prepared.Model, prepared.Chunks, prepared.Entries); err != nil {
		return IngestResult{}, err
	}
	result := prepared.Result
	version := result.Version
	if result.Word != nil {
		if s.FlowSink != nil {
			var ready []WordFlow
			for _, flow := range result.Word.Flows {
				if flow.Status == "parsed" {
					ready = append(ready, flow)
				}
			}
			if len(ready) > 0 {
				if err := s.FlowSink.PublishWordFlows(ctx, tenant, DocumentRef{Library: document.Library, Document: document.ID, Version: version}, ready); err != nil {
					result.Word.Warnings = append(result.Word.Warnings, "Visio 流程图发布失败")
				}
			}
		}
	}
	return result, nil
}

func (s Service) Prepare(ctx context.Context, tenant string, document Document) (Prepared, error) {
	if document.ID == "" || document.Library == "" || document.Word == nil && strings.TrimSpace(document.Title) == "" {
		return Prepared{}, errors.New("document id, library and title are required")
	}
	if document.Word != nil && (document.Workbook != nil || strings.TrimSpace(document.Markdown) != "") {
		return Prepared{}, ErrInvalidWord
	}
	if document.Word == nil && document.Workbook == nil && strings.TrimSpace(document.Markdown) == "" {
		return Prepared{}, errors.New("markdown is required")
	}
	var model string
	if document.Workbook == nil {
		var err error
		model, err = s.Repository.LibraryEmbeddingModel(ctx, tenant, document.Library)
		if err != nil {
			return Prepared{}, fmt.Errorf("load library for ingest: %w", err)
		}
	} else {
		libraries, err := s.Libraries(ctx, Scope{Tenant: tenant, Libraries: []string{document.Library}})
		if err != nil {
			return Prepared{}, fmt.Errorf("load library for Excel ingest: %w", err)
		}
		if len(libraries) == 0 || !libraries[0].Keyword || libraries[0].EmbeddingModel == "" {
			return Prepared{}, ErrWorkbookIndexes
		}
		model = libraries[0].EmbeddingModel
	}
	extra, err := json.Marshal(document.Questions)
	if err != nil {
		return Prepared{}, err
	}
	source := document.Title + "\x00" + strings.ReplaceAll(document.Markdown, "\r\n", "\n") + "\x00" + string(extra)
	// Preserve IDs already published under the original chunking rule.
	// A different size changes the layout and must create a distinct version.
	if s.Settings.ChunkRunes != 800 {
		source = fmt.Sprintf("%s\x00chunk-runes=%d", source, s.Settings.ChunkRunes)
	}
	version := fingerprint(source)
	var chunks []Chunk
	if document.Word != nil {
		var parsed ParsedWord
		document, parsed, err = s.prepareWord(ctx, document)
		if err != nil {
			return Prepared{}, err
		}
		var described []string
		for _, figure := range document.Word.Figures {
			if figure.Status == "described" {
				described = append(described, fmt.Sprint(figure.ID))
			}
		}
		version = fingerprint(fmt.Sprintf("word-v1\x00%s\x00%s\x00%d:%d:%d:%d\x00%s\x00%s",
			document.Title, document.Word.Filename, s.Settings.ChunkRunes, s.Settings.WordChunkRunes,
			s.Settings.WordOverlapRunes, s.Settings.WordIndexRunes, fingerprint(string(document.Word.Content)), strings.Join(described, ",")) +
			wordFlowSignature(document.Word))
		chunks, err = splitWord(document, version, parsed, s.Settings)
		if err != nil {
			return Prepared{}, err
		}
	} else if document.Workbook == nil {
		chunks = splitMarkdown(document, version, s.Settings.ChunkRunes)
	} else {
		book := *document.Workbook
		if book.HeaderRow == 0 {
			book.HeaderRow = 1
		}
		if !IsExcel(book.Filename) || len(book.Content) == 0 || len(book.Content) > MaxWorkbookBytes ||
			book.HeaderRow < 1 || book.HeaderRow > 1048576 || len(document.Questions) > 0 {
			return Prepared{}, ErrInvalidWorkbook
		}
		document.Workbook = &book
		records, err := s.parseWorkbook(ctx, book)
		if err != nil {
			return Prepared{}, err
		}
		version = fingerprint(fmt.Sprintf("excel-v1\x00%s\x00%s\x00%d\x00%d\x00%s",
			document.Title, book.Filename, book.HeaderRow, s.Settings.ChunkRunes, fingerprint(string(book.Content))))
		chunks = splitExcel(document, version, records, s.Settings.ChunkRunes)
		if len(chunks) == 0 {
			return Prepared{}, fmt.Errorf("%w: workbook has no indexable rows", ErrInvalidWorkbook)
		}
	}
	if len(chunks) == 0 {
		if document.Word != nil {
			return Prepared{}, fmt.Errorf("%w: Word document has no indexable content", ErrInvalidWord)
		}
		return Prepared{}, errors.New("document has no indexable content")
	}
	for ordinal := range document.Questions {
		if ordinal < 1 || ordinal > len(chunks) {
			return Prepared{}, fmt.Errorf("generated question references nonexistent chunk %d", ordinal)
		}
	}
	entries := make([]IndexEntry, 0, len(chunks))
	for _, chunk := range chunks {
		text := strings.Join(nonempty([]string{chunk.Title, chunk.Section, chunk.Body}), "\n")
		if chunk.Sheet != "" {
			text = document.Workbook.Filename + "\n工作表: " + chunk.Sheet + "\n\n" + chunk.Body
		}
		entries = append(entries, IndexEntry{ChunkID: chunk.ID, SourceID: chunk.ID, SourceType: "chunk", Text: text, ExactTerms: chunk.exactTerms})
		for index, question := range document.Questions[chunk.Ordinal] {
			if strings.TrimSpace(question) != "" {
				entries = append(entries, IndexEntry{ChunkID: chunk.ID, SourceID: fmt.Sprintf("%s-%d", chunk.ID, index), SourceType: "question", Text: question})
			}
		}
	}
	if model != "" {
		if s.Embedder == nil || s.Embedder.ID() != model {
			return Prepared{}, fmt.Errorf("embedding adapter for library model %q is unavailable", model)
		}
		for start := 0; start < len(entries); start += s.Settings.EmbeddingBatch {
			batch := entries[start:min(start+s.Settings.EmbeddingBatch, len(entries))]
			input := make([]string, len(batch))
			for i := range batch {
				input[i] = batch[i].Text
			}
			vectors, err := s.Embedder.Embed(ctx, input)
			if err != nil {
				return Prepared{}, fmt.Errorf("embed document: %w", err)
			}
			if len(vectors) != len(batch) {
				return Prepared{}, errors.New("embedding response count does not match input")
			}
			for i, vector := range vectors {
				if err := validateVector(vector); err != nil {
					return Prepared{}, err
				}
				batch[i].Vector = vector
			}
		}
	}
	result := IngestResult{Document: document.ID, Version: version, Chunks: len(chunks), IndexRows: len(entries)}
	if document.Word != nil {
		result.Word = &WordIngestReport{Warnings: document.Word.Warnings, Flows: document.Word.Flows}
	}
	return Prepared{Document: document, Result: result, Model: model, Chunks: chunks, Entries: entries}, nil
}

// wordFlowSignature covers the Visio content that reaches the index, so a changed rendering or a newly
// available vision model publishes a new version. Documents without Visio keep their version.
func wordFlowSignature(file *WordFile) string {
	if file == nil {
		return ""
	}
	var parts []string
	for _, flow := range file.Flows {
		parts = append(parts, fmt.Sprint(flow.Figure)+":"+flow.Status)
		for _, node := range flow.Nodes {
			parts = append(parts, node.ID+"\x00"+node.Description)
		}
	}
	for _, figure := range file.Figures {
		if figure.VisioFormat == "vsd" {
			parts = append(parts, fmt.Sprint(figure.ID)+":vsd:"+figure.Status+":"+fingerprint(string(figure.PreviewPNG)))
		}
		if figure.Kind == "visio" && figure.Status == "fallback" {
			parts = append(parts, fmt.Sprint(figure.ID)+":fallback")
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "\x00flows\x00" + fingerprint(strings.Join(parts, "\x00"))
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
