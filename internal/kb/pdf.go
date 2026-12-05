package kb

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

const MaxPDFBytes = 32 << 20

var ErrInvalidPDF = errors.New("invalid PDF")

type PDFLocation struct {
	Page int        `json:"page"`
	Kind string     `json:"kind"`
	Box  [4]float64 `json:"box"`
}
type PDFBlock struct {
	Kind   string
	Text   string
	Header string
	Rows   []string
	HTML   bool
	Box    [4]float64
}
type PDFAsset struct {
	Kind string
	Box  [4]float64
	JPEG []byte
}
type PDFPage struct {
	Pages  int
	Blocks []PDFBlock
	Assets []PDFAsset
}
type PDFReader interface {
	ReadPDFPage(context.Context, []byte, int) (PDFPage, error)
}
type PDFRecognition struct {
	Text    string `json:"text"`
	Caption string `json:"caption"`
}
type PDFVision interface {
	RecognizePDF(context.Context, []byte, string) (PDFRecognition, error)
}
type PDFTask struct {
	Model, Kind string
	Page        int
	Box         [4]float64
	Data        []byte
}
type PDFPiece struct {
	Body     string
	Location PDFLocation
	Vector   []float32
}
type PDFOutput struct {
	Pages  int
	Assets []PDFAsset
	Pieces []PDFPiece
}
type PDFStore interface {
	PDFUploadOriginal(context.Context, string, string, string) ([]byte, error)
	PDFOriginal(context.Context, Scope, string) ([]byte, error)
}
type PDFPipeline struct {
	Reader   PDFReader
	Vision   PDFVision
	Embedder Embedder
}

type PDFSettings struct {
	ChunkRunes     int `yaml:"chunk_runes" json:"chunk_runes"`
	OverlapRunes   int `yaml:"overlap_runes" json:"overlap_runes"`
	EmbeddingRunes int `yaml:"embedding_runes" json:"embedding_runes"`
	EmbeddingBatch int `yaml:"embedding_batch" json:"embedding_batch"`
}

// LegacyPDFSettings describes versions and pending uploads created before settings were recorded.
func LegacyPDFSettings() PDFSettings {
	return PDFSettings{ChunkRunes: 512, OverlapRunes: 80, EmbeddingRunes: 512, EmbeddingBatch: 8}
}

func (s PDFSettings) LayoutSuffix() string {
	legacy := LegacyPDFSettings()
	if s.ChunkRunes == legacy.ChunkRunes && s.OverlapRunes == legacy.OverlapRunes && s.EmbeddingRunes == legacy.EmbeddingRunes {
		return ""
	}
	return fmt.Sprintf("-c%d-o%d-e%d", s.ChunkRunes, s.OverlapRunes, s.EmbeddingRunes)
}

func (p PDFPipeline) Process(ctx context.Context, t PDFTask, settings PDFSettings) (PDFOutput, error) {
	var out PDFOutput
	if t.Kind == "page" {
		page, err := p.Reader.ReadPDFPage(ctx, t.Data, t.Page)
		if err != nil {
			return out, err
		}
		out.Pages, out.Assets = page.Pages, page.Assets
		out.Pieces = pdfPagePieces(page.Blocks, t.Page, settings.ChunkRunes, settings.OverlapRunes)
	} else {
		recognized, err := p.Vision.RecognizePDF(ctx, t.Data, t.Kind)
		if err != nil {
			return out, err
		}
		for _, part := range []struct{ kind, body string }{{"ocr", recognized.Text}, {"caption", recognized.Caption}} {
			if text := strings.TrimSpace(strings.ReplaceAll(part.body, "\x00", "")); text != "" {
				out.Pieces = append(out.Pieces, PDFPiece{Body: text, Location: PDFLocation{t.Page, part.kind, t.Box}})
			}
		}
	}
	if t.Model == "" {
		return out, nil
	}
	if p.Embedder == nil || p.Embedder.ID() != t.Model {
		return out, errors.New("PDF embedding configuration unavailable")
	}
	for i := range out.Pieces {
		piece := &out.Pieces[i]
		// A whole-page OCR result can exceed a single embedding input. Keep every
		// character searchable and combine window vectors for the page-level hit.
		windows := pdfWindows(piece.Body, settings.EmbeddingRunes, 0)
		vector := make([]float32, Dimensions)
		for start := 0; start < len(windows); start += settings.EmbeddingBatch {
			batch := windows[start:min(start+settings.EmbeddingBatch, len(windows))]
			vectors, err := p.Embedder.Embed(ctx, batch)
			if err != nil {
				return out, err
			}
			if len(vectors) != len(batch) {
				return out, fmt.Errorf("PDF embedding count mismatch")
			}
			for _, v := range vectors {
				if err := validateVector(v); err != nil {
					return out, err
				}
				for j := range v {
					vector[j] += v[j] / float32(len(windows))
				}
			}
		}
		if err := validateVector(vector); err != nil {
			return out, err
		}
		piece.Vector = vector
	}
	return out, nil
}
