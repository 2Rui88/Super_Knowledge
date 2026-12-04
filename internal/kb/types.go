package kb

import (
	"context"
	"errors"
	"slices"
	"time"
)

const (
	Dimensions = 1024
)

var (
	ErrForbidden = errors.New("knowledge source is unavailable in the authorized scope")
	ErrNoIndexes = errors.New("authorized scope has no searchable indexes")
	ErrSearch    = errors.New("all retrieval branches failed")
	// ErrParserMissing means no document parser was given to the service.
	ErrParserMissing = errors.New("document parser is not configured")
)

// Invalid reports an error that handling the same document again can never fix: the file is
// unreadable, or the library cannot hold it. Everything else may succeed on a retry.
func Invalid(err error) bool {
	return errors.Is(err, ErrInvalidWord) || errors.Is(err, ErrInvalidPDF) || errors.Is(err, ErrInvalidWorkbook) ||
		errors.Is(err, ErrWorkbookIndexes) || errors.Is(err, ErrForbidden)
}

type Embedder interface {
	ID() string
	Embed(context.Context, []string) ([][]float32, error)
}

type Service struct {
	Repository      Repository
	Embedder        Embedder
	Settings        Settings
	DocReader       WorkbookParser
	WordParser      WordParser
	WordConverter   WordConverter
	FigureDescriber FigureDescriber
	FlowSink        FlowSink
}

type Scope struct {
	Tenant    string   `json:"tenant"`
	Libraries []string `json:"libraries"`
	Documents []string `json:"documents,omitempty"`
	Tags      []string `json:"tags,omitempty"`
}

// AllowsLibraries checks the tenant and the complete requested library set.
func (s Scope) AllowsLibraries(tenant string, libraries []string) bool {
	if s.Tenant == "" || s.Tenant != tenant || len(libraries) == 0 {
		return false
	}
	for _, id := range libraries {
		if !slices.Contains(s.Libraries, id) {
			return false
		}
	}
	return true
}

func (s Scope) NarrowLibraries(requested []string) (Scope, error) {
	if len(requested) == 0 {
		requested = s.Libraries
	}
	if !s.AllowsLibraries(s.Tenant, requested) {
		return Scope{}, ErrForbidden
	}
	s.Libraries = nil
	for _, id := range requested {
		if !slices.Contains(s.Libraries, id) {
			s.Libraries = append(s.Libraries, id)
		}
	}
	return s, nil
}

func (s Scope) IntersectLibraries(allowed Scope) Scope {
	selected := []string{}
	if s.Tenant == allowed.Tenant {
		for _, id := range s.Libraries {
			if slices.Contains(allowed.Libraries, id) {
				selected = append(selected, id)
			}
		}
	}
	s.Libraries = selected
	return s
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
	Workbook  *Workbook        `json:"-"`
	Word      *WordFile        `json:"-"`
	Tags      []string         `json:"tags"`
	Questions map[int][]string `json:"questions,omitempty"`
}

type Chunk struct {
	ID         string         `json:"chunk_id"`
	Library    string         `json:"knowledge_base_id"`
	Document   string         `json:"document_id"`
	Version    string         `json:"version"`
	Title      string         `json:"title"`
	Section    string         `json:"section,omitempty"`
	Body       string         `json:"content"`
	Ordinal    int            `json:"chunk_index"`
	StartLine  int            `json:"start_line"`
	EndLine    int            `json:"end_line"`
	Sheet      string         `json:"sheet,omitempty"`
	Rows       []int          `json:"rows,omitempty"`
	PDF        *PDFLocation   `json:"pdf,omitempty"`
	Word       *WordChunkMeta `json:"word,omitempty"`
	exactTerms []string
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

type Settings struct {
	DefaultLimit     int           `yaml:"default_limit"`
	Matches          int           `yaml:"matches"`
	RecallMultiplier int           `yaml:"recall_multiplier"`
	RecallLimit      int           `yaml:"recall_limit"`
	GroupConcurrency int           `yaml:"group_concurrency"`
	VectorThreshold  float64       `yaml:"vector_threshold"`
	RRFConstant      float64       `yaml:"rrf_constant"`
	VectorWeight     float64       `yaml:"vector_weight"`
	KeywordWeight    float64       `yaml:"keyword_weight"`
	MMRLambda        float64       `yaml:"mmr_lambda"`
	ChunkRunes       int           `yaml:"chunk_runes"`
	EmbeddingBatch   int           `yaml:"embedding_batch"`
	WordChunkRunes   int           `yaml:"word_chunk_runes"`
	WordOverlapRunes int           `yaml:"word_overlap_runes"`
	WordIndexRunes   int           `yaml:"word_index_runes"`
	WordImageTimeout time.Duration `yaml:"word_image_timeout"`
	WordParseTimeout time.Duration `yaml:"word_parse_timeout"`
	WordImageBudget  time.Duration `yaml:"word_image_budget"`
	WordMaxImages    int           `yaml:"word_max_images"`
	WordTableTimeout time.Duration `yaml:"word_table_timeout"`
	ExcelParseTimeout time.Duration `yaml:"excel_parse_timeout"`
}

type Candidate struct {
	ChunkID string
	Score   float64
	Kind    string
}

type IndexEntry struct {
	ChunkID    string
	SourceID   string
	SourceType string
	Text       string
	Vector     []float32
	ExactTerms []string
}

type Repository interface {
	Libraries(context.Context, Scope) ([]Library, error)
	LibraryEmbeddingModel(context.Context, string, string) (string, error)
	EnsureLibrary(context.Context, string, Library) error
	Publish(context.Context, string, Document, string, string, []Chunk, []IndexEntry) error
	Keyword(context.Context, Scope, string, int) ([]Candidate, error)
	Workbook(context.Context, Scope, Chunk) (Workbook, error)
	Vector(context.Context, Scope, []float32, int, float64) ([]Candidate, error)
	CurrentChunks(context.Context, Scope, []string) ([]Chunk, error)
	Chunk(context.Context, Scope, string, bool) (Chunk, error)
	AdjacentChunks(context.Context, Scope, Chunk, int) ([]Chunk, error)
	ReadDocument(context.Context, Scope, DocumentRef, ReadArgs) ([]Chunk, error)
}

func (s Service) Libraries(ctx context.Context, scope Scope) ([]Library, error) {
	return s.Repository.Libraries(ctx, scope)
}
