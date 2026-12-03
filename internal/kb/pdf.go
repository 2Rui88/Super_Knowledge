package kb

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const PDFVisionModel = "qwen4-max"
const PDFEngine = "page-layout"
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
	ID                                                        int64
	Tenant, Library, Document, Filename, Version, Model, Kind string
	Page                                                      int
	Box                                                       [4]float64
	Data                                                      []byte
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
type PDFStatus struct {
	Document string `json:"document"`
	Pending  int    `json:"pending"`
	Done     int    `json:"done"`
	Failed   int    `json:"failed"`
	Waiting  int    `json:"waiting_vision"`
	Chunks   int    `json:"chunks"`
	Error    string `json:"error,omitempty"`
}
type PDFStore interface {
	QueuePDF(context.Context, string, string, string, []byte) (PDFStatus, error)
	PDFStatus(context.Context, string, string, string) (PDFStatus, error)
	ProcessPDFTask(context.Context, bool, func(context.Context, PDFTask) (PDFOutput, error)) (bool, error)
	PDFUploadOriginal(context.Context, string, string, string) ([]byte, error)
	PDFOriginal(context.Context, Scope, string) ([]byte, error)
}
type PDFPipeline struct {
	Store    PDFStore
	Reader   PDFReader
	Vision   PDFVision
	Embedder Embedder
}

func (p PDFPipeline) Work(ctx context.Context, warn func(error)) {
	for ctx.Err() == nil {
		ok, err := p.Store.ProcessPDFTask(ctx, p.Vision != nil, p.process)
		if err != nil && ctx.Err() == nil {
			warn(err)
		}
		if ok && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
func (p PDFPipeline) process(ctx context.Context, t PDFTask) (PDFOutput, error) {
	var out PDFOutput
	if t.Kind == "page" {
		page, err := p.Reader.ReadPDFPage(ctx, t.Data, t.Page)
		if err != nil {
			return out, err
		}
		out.Pages, out.Assets = page.Pages, page.Assets
		out.Pieces = pdfPagePieces(page.Blocks, t.Page)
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
		windows := pdfWindows(piece.Body, 512, 0)
		vector := make([]float32, Dimensions)
		for start := 0; start < len(windows); start += 8 {
			batch := windows[start:min(start+8, len(windows))]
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
