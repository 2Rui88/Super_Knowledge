package docreader_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"superknowledge/internal/docreader"
	"superknowledge/internal/kb"
	"superknowledge/internal/pybridge"
	"superknowledge/internal/pybridge/pybridgetest"
)

const page = `{"version":"pdf-pages-v1","pages":3,"blocks":[{"kind":"text","text":"Hello","box":[1,2,3,4]}],"assets":[]}`

var pdf = []byte("%PDF-1.7 a small file")

func handle() string {
	digest := sha256.Sum256(pdf)
	return hex.EncodeToString(digest[:])
}

// parser is a fake docreader service that holds at most one open document.
type parser struct {
	mu      sync.Mutex
	held    bool
	forget  bool // drop the held document before its next read
	uploads int
	reads   int
	deletes int
	last    string // path of the latest request
}

func (p *parser) answer(r pybridgetest.Request) pybridgetest.Reply {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.last = r.Path
	switch {
	case r.Method == "POST" && r.Path == "/documents":
		p.uploads++
		p.held = true
		return pybridgetest.Reply{Body: []byte(fmt.Sprintf(`{"handle":%q,"pages":3,"version":"pdf-pages-v1"}`, handle()))}
	case strings.HasPrefix(r.Path, "/documents/"):
		if r.Method == "DELETE" {
			p.deletes++
			p.held = false
			return pybridgetest.Reply{Status: 204}
		}
		p.reads++
		if !p.held || p.forget {
			p.forget, p.held = false, false
			return pybridgetest.Failure(404, "unknown_document", "unknown document; upload it again", false)
		}
		if strings.HasSuffix(r.Path, "/preview") {
			if r.Method != "POST" {
				return pybridgetest.Failure(405, "invalid_request", "unexpected method", false)
			}
			return pybridgetest.Reply{Body: []byte{0xff, 0xd8, 0xff}, ContentType: "image/jpeg"}
		}
		return pybridgetest.Reply{Body: []byte(page)}
	}
	return pybridgetest.Failure(422, "invalid_document", "no such route in the fake", false)
}

func (p *parser) drop() {
	p.mu.Lock()
	p.forget = true
	p.mu.Unlock()
}

func (p *parser) lastPath() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.last
}

func (p *parser) counts() (uploads, reads, deletes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.uploads, p.reads, p.deletes
}

func reader(t *testing.T, p *parser) (*docreader.Reader, *pybridgetest.Service) {
	t.Helper()
	service := pybridgetest.NewService(t, p.answer)
	r, err := docreader.New(pybridge.Options{URL: service.URL, Token: "t0k3n", Timeout: 10 * time.Second,
		ReadyTimeout: 10 * time.Second}, pybridge.Local{})
	if err != nil {
		t.Fatal(err)
	}
	return r, service
}

func TestThePagesOfAPDFShareOneUpload(t *testing.T) {
	p := new(parser)
	r, _ := reader(t, p)
	for number := 1; number <= 3; number++ {
		got, err := r.ReadPDFPage(context.Background(), pdf, number)
		if err != nil || got.Pages != 3 || len(got.Blocks) != 1 || got.Blocks[0].Text != "Hello" || got.Blocks[0].Box != [4]float64{1, 2, 3, 4} {
			t.Fatalf("page %d: %+v %v", number, got, err)
		}
		if p.lastPath() != fmt.Sprintf("/documents/%s/pages/%d", handle(), number) {
			t.Fatalf("page %d was asked for at %s", number, p.lastPath())
		}
	}
	// The service is asked first; only its 404 for a document it does not hold uploads the file.
	if uploads, reads, _ := p.counts(); uploads != 1 || reads != 4 {
		t.Fatalf("uploads %d, reads %d: the file must reach the service once", uploads, reads)
	}
	if err := r.ReleasePDF(context.Background(), pdf); err != nil {
		t.Fatal(err)
	}
	if _, _, deletes := p.counts(); deletes != 1 {
		t.Fatalf("deletes %d", deletes)
	}
}

func TestADocumentTheServiceDroppedIsUploadedAgain(t *testing.T) {
	p := new(parser)
	r, service := reader(t, p)
	if _, err := r.ReadPDFPage(context.Background(), pdf, 1); err != nil {
		t.Fatal(err)
	}
	p.drop()
	if _, err := r.ReadPDFPage(context.Background(), pdf, 2); err != nil {
		t.Fatal(err)
	}
	if uploads, _, _ := p.counts(); uploads != 2 {
		t.Fatalf("uploads %d: a dropped document must be uploaded again", uploads)
	}
	for _, request := range service.Requests() {
		if request.Token != "Bearer t0k3n" {
			t.Fatalf("request without the token: %+v", request)
		}
		if request.Method == "POST" && request.Path == "/documents" && string(request.Body) != string(pdf) {
			t.Fatalf("another file was uploaded: %q", request.Body)
		}
	}
}

func TestAPreviewIsRenderedOnTheOpenDocument(t *testing.T) {
	p := new(parser)
	r, service := reader(t, p)
	image, err := r.PreviewPDF(context.Background(), pdf, kb.PDFLocation{Page: 2, Kind: "text", Box: [4]float64{1, 2, 3, 4}})
	if err != nil || string(image) != "\xff\xd8\xff" || p.lastPath() != "/documents/"+handle()+"/preview" {
		t.Fatalf("preview %x: %v (last path %s)", image, err, p.lastPath())
	}
	if uploads, _, _ := p.counts(); uploads != 1 {
		t.Fatalf("uploads %d", uploads)
	}
	for _, request := range service.Requests() {
		if strings.HasSuffix(request.Path, "/preview") && !strings.Contains(string(request.Body), `"page":2`) {
			t.Fatalf("the location was not sent: %q", request.Body)
		}
	}
}

func TestWhatTheServiceRejectsIsInvalidAndTheRestIsUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply pybridgetest.Reply
		cause error
	}{
		{"a document that is not a PDF", pybridgetest.Failure(422, "invalid_document", "not a PDF file", false), kb.ErrInvalidPDF},
		{"a busy service", pybridgetest.Failure(503, "busy", "docreader is busy", true), pybridge.ErrUnavailable},
		{"a reply of another protocol", pybridgetest.Reply{Body: []byte(`{"version":"pdf-pages-v0","pages":3}`)}, pybridge.ErrUnavailable},
	} {
		service := pybridgetest.NewService(t, func(pybridgetest.Request) pybridgetest.Reply { return tc.reply })
		r, _ := docreader.New(pybridge.Options{URL: service.URL, Timeout: 10 * time.Second}, pybridge.Local{})
		if _, err := r.ReadPDFPage(context.Background(), pdf, 1); !errors.Is(err, tc.cause) {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
}

func TestABadPDFNeverReachesTheService(t *testing.T) {
	service := pybridgetest.NewService(t, func(pybridgetest.Request) pybridgetest.Reply { return pybridgetest.Reply{} })
	r, _ := docreader.New(pybridge.Options{URL: service.URL, Timeout: time.Second}, pybridge.Local{})
	for _, tc := range []struct {
		name    string
		content []byte
		page    int
	}{
		{"not a PDF", []byte("plain text"), 1},
		{"empty", nil, 1},
		{"page zero", pdf, 0},
		{"too large", append([]byte("%PDF-1.7"), make([]byte, kb.MaxPDFBytes)...), 1},
	} {
		if _, err := r.ReadPDFPage(context.Background(), tc.content, tc.page); !errors.Is(err, kb.ErrInvalidPDF) {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
	if requests := service.Requests(); len(requests) != 0 {
		t.Fatalf("%d requests were sent for files that cannot be read", len(requests))
	}
}

func TestCheckNamesBothProtocols(t *testing.T) {
	service := pybridgetest.NewService(t, func(pybridgetest.Request) pybridgetest.Reply {
		return pybridgetest.Reply{Body: []byte(`{"service":"docreader-v0"}`)}
	})
	r, _ := docreader.New(pybridge.Options{URL: service.URL, Timeout: time.Second, ReadyTimeout: time.Second}, pybridge.Local{})
	err := r.Check(context.Background())
	if !errors.Is(err, pybridge.ErrUnavailable) || !strings.Contains(err.Error(), "docreader-v0") || !strings.Contains(err.Error(), docreader.Service) {
		t.Fatalf("check against another protocol: %v", err)
	}
}

func TestWordAndExcelThroughTheService(t *testing.T) {
	service := pybridgetest.NewService(t, func(r pybridgetest.Request) pybridgetest.Reply {
		switch r.Path {
		case "/word/parse":
			return pybridgetest.Reply{Body: []byte(fmt.Sprintf(`{"version":"word-units-v1","title":"Report","property_title":%q}`, r.Query.Get("budget")))}
		case "/word/tables/3":
			return pybridgetest.Reply{Body: []byte(`{"version":"word-table-v1","table_id":3,"n_header":1,"cells":[[{"text":"A","rowspan":1,"colspan":1}]]}`)}
		case "/excel/parse":
			return pybridgetest.Reply{Body: []byte(fmt.Sprintf(`{"version":"excel-records-v1","records":[{"sheet":%q,"row":%s,"text":%q}]}`,
				r.Query.Get("format"), r.Query.Get("header_row"), string(r.Body)))}
		}
		return pybridgetest.Failure(404, "not_found", "no such endpoint", false)
	})
	r, _ := docreader.New(pybridge.Options{URL: service.URL, Timeout: 10 * time.Second}, pybridge.Local{})
	ctx := context.Background()

	parsed, err := r.ParseWord(ctx, kb.WordFile{Filename: "a.doc", Content: []byte("legacy"), DOCX: []byte("converted")}, 800)
	if err != nil || parsed.Title != "Report" || parsed.PropertyTitle != "800" || parsed.Version != docreader.WordUnits {
		t.Fatalf("word: %+v %v", parsed, err)
	}
	if body := lastBody(service, "/word/parse"); string(body) != "converted" {
		t.Fatalf("a converted document must be read in its converted form: %q", body)
	}
	table, err := r.ParseWordTable(ctx, []byte("docx"), 3)
	if err != nil || table.ID != 3 || table.HeaderRows != 1 || table.Cells[0][0].Text != "A" {
		t.Fatalf("table: %+v %v", table, err)
	}
	records, err := r.Parse(ctx, kb.Workbook{Filename: "orders.XLSX", Content: []byte("book"), HeaderRow: 4})
	if err != nil || len(records) != 1 || records[0].Sheet != ".xlsx" || records[0].Row != 4 || records[0].Text != "book" {
		t.Fatalf("excel: %+v %v", records, err)
	}
	for _, book := range []kb.Workbook{
		{Filename: "orders.doc", Content: []byte("x")},
		{Filename: "orders.xlsx", Content: []byte("x"), HeaderRow: 0},
		{Filename: "orders.xlsx"},
	} {
		if _, err := r.Parse(ctx, book); !errors.Is(err, kb.ErrInvalidWorkbook) {
			t.Fatalf("workbook %+v: %v", book, err)
		}
	}
}

func TestAServiceThatRejectsAWordFileReportsAnInvalidDocument(t *testing.T) {
	service := pybridgetest.NewService(t, func(pybridgetest.Request) pybridgetest.Reply {
		return pybridgetest.Failure(422, "conversion_required", "a legacy .doc file must be converted", false)
	})
	r, _ := docreader.New(pybridge.Options{URL: service.URL, Timeout: time.Second}, pybridge.Local{})
	_, err := r.ParseWord(context.Background(), kb.WordFile{Filename: "a.doc", Content: []byte("legacy")}, 800)
	if !errors.Is(err, kb.ErrInvalidWord) || !strings.Contains(err.Error(), "converted") {
		t.Fatalf("a legacy document that reached the parser: %v", err)
	}
}

func TestTheLocalPackageReadsTheSameDocuments(t *testing.T) {
	r, err := docreader.New(pybridge.Options{Timeout: 10 * time.Second}, pybridge.Local{Python: pybridgetest.Python(t)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	got, err := r.ReadPDFPage(ctx, pdf, 2)
	if err != nil || got.Pages != 3 {
		t.Fatalf("page: %+v %v", got, err)
	}
	parsed, err := r.ParseWord(ctx, kb.WordFile{Filename: "a.docx", Content: []byte("docx")}, 800)
	if err != nil || parsed.PropertyTitle != "budget=800" || parsed.Version != docreader.WordUnits {
		t.Fatalf("word: %+v %v", parsed, err)
	}
	if table, err := r.ParseWordTable(ctx, []byte("docx"), 3); err != nil || table.ID != 3 {
		t.Fatalf("table: %+v %v", table, err)
	}
	if records, err := r.Parse(ctx, kb.Workbook{Filename: "book.xlsx", Content: []byte("book"), HeaderRow: 1}); err != nil || records == nil {
		t.Fatalf("excel: %+v %v", records, err)
	}
	if image, err := r.PreviewPDF(ctx, pdf, kb.PDFLocation{Page: 1}); err != nil || !strings.HasPrefix(string(image), "PREVIEW") {
		t.Fatalf("preview %q: %v", image, err)
	}
	if err := r.ReleasePDF(ctx, pdf); err != nil {
		t.Fatalf("a subprocess releases nothing: %v", err)
	}
	for _, tc := range []struct {
		mode  string
		cause error
	}{{pybridgetest.ModeInvalid, kb.ErrInvalidWord}, {pybridgetest.ModeUnavailable, pybridge.ErrUnavailable}} {
		pybridgetest.SetMode(t, tc.mode)
		if _, err := r.ParseWord(ctx, kb.WordFile{Filename: "a.docx", Content: []byte("docx")}, 800); !errors.Is(err, tc.cause) {
			t.Fatalf("mode %s: %v", tc.mode, err)
		}
	}
}

func lastBody(service *pybridgetest.Service, path string) []byte {
	var body []byte
	for _, request := range service.Requests() {
		if request.Path == path {
			body = request.Body
		}
	}
	return body
}
