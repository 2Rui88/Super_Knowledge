package docreader

import (
	"context"
	"encoding/json"
	"strconv"
	"superknowledge/internal/kb"
)

func (r Reader) PDFPreview(ctx context.Context, data []byte, location kb.PDFLocation) ([]byte, error) {
	pos, err := json.Marshal(location)
	if err != nil {
		return nil, err
	}
	return r.run(ctx, data, kb.ErrInvalidPDF, "pdf-preview", string(pos))
}

func (r Reader) ReadPDFPage(ctx context.Context, data []byte, page int) (kb.PDFPage, error) {
	var out kb.PDFPage
	b, err := r.run(ctx, data, kb.ErrInvalidPDF, "pdf-page", strconv.Itoa(page))
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(b, &out)
	return out, err
}
