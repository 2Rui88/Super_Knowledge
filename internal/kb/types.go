package kb

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	Dimensions       = 384
	DefaultLimit     = 10
	ToolOutputBudget = 24_000
)

var (
	ErrForbidden = errors.New("knowledge source is unavailable in the authorized scope")
	ErrNoIndexes = errors.New("authorized scope has no searchable indexes")
	ErrSearch    = errors.New("all retrieval branches failed")
)

type Embedder interface {
	ID() string
	Embed(context.Context, []string) ([][]float32, error)
}

type Store struct {
	Pool     *pgxpool.Pool
	Embedder Embedder
}

type Scope struct {
	Tenant    string   `json:"tenant"`
	Libraries []string `json:"libraries"`
	Documents []string `json:"documents,omitempty"`
	Tags      []string `json:"tags,omitempty"`
}

func (s Scope) permits(lib string) bool {
	return s.Tenant != "" && slices.Contains(s.Libraries, lib)
}

func (s Scope) filters() pgx.NamedArgs {
	return pgx.NamedArgs{
		"tenant": s.Tenant, "libraries": s.Libraries,
		"documents": nonNil(s.Documents), "tags": nonNil(s.Tags),
	}
}

func nonNil(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

type Library struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Keyword        bool   `json:"keyword"`
	EmbeddingModel string `json:"embedding_model"`
}

type Document struct {
	ID        string           `json:"id"`
	Library   string           `json:"library"`
	Title     string           `json:"title"`
	Markdown  string           `json:"-"`
	Tags      []string         `json:"tags"`
	Questions map[int][]string `json:"questions,omitempty"`
}

type Chunk struct {
	ID        string `json:"chunk_id"`
	Library   string `json:"knowledge_base_id"`
	Document  string `json:"document_id"`
	Version   string `json:"version"`
	Title     string `json:"title"`
	Section   string `json:"section,omitempty"`
	Body      string `json:"content"`
	Ordinal   int    `json:"chunk_index"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

type Hit struct {
	Chunk
	Score     float64 `json:"score"`
	MatchType string  `json:"match_type"`
	Snippet   string  `json:"match_snippet"`
}

type SearchArgs struct {
	Query      string   `json:"query"`
	Mode       string   `json:"mode"`
	LibraryIDs []string `json:"knowledge_base_ids"`
	Limit      int      `json:"limit"`
}

type SearchResult struct {
	Mode      string   `json:"requested_mode"`
	Results   []Hit    `json:"results"`
	Fallbacks []string `json:"mode_fallbacks,omitempty"`
	Failures  []string `json:"partial_failures,omitempty"`
	Branches  []Branch `json:"branches"`
}

type Branch struct {
	Libraries   []string `json:"libraries"`
	TopK        int      `json:"top_k"`
	VectorHits  int      `json:"vector_hits"`
	KeywordHits int      `json:"keyword_hits"`
	Hydrated    int      `json:"hydrated"`
}

func VectorLiteral(vector []float32) string {
	var buffer strings.Builder
	buffer.WriteByte('[')
	for i, value := range vector {
		if i != 0 {
			buffer.WriteByte(',')
		}
		buffer.WriteString(strconv.FormatFloat(float64(value), 'g', -1, 32))
	}
	buffer.WriteByte(']')
	return buffer.String()
}
