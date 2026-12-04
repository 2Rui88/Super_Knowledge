package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"superknowledge/internal/ingestion"
	"superknowledge/internal/kb"
)

type stagedPDF struct {
	pageStarted chan struct{}
	release     chan struct{}
	first       atomic.Int32
	partial     atomic.Bool
}

type pdfReaderFunc func(context.Context, []byte, int) (kb.PDFPage, error)

func (f pdfReaderFunc) ReadPDFPage(ctx context.Context, data []byte, page int) (kb.PDFPage, error) {
	return f(ctx, data, page)
}

type pdfVisionFunc func(context.Context, []byte, string) (kb.PDFRecognition, error)

func (f pdfVisionFunc) RecognizePDF(ctx context.Context, data []byte, kind string) (kb.PDFRecognition, error) {
	return f(ctx, data, kind)
}

func (p *stagedPDF) ReadPDFPage(ctx context.Context, data []byte, page int) (kb.PDFPage, error) {
	if string(data) == "%PDF-old" {
		return kb.PDFPage{Pages: 1, Blocks: []kb.PDFBlock{{Kind: "text", Text: "legacyword"}}}, nil
	}
	if page == 1 {
		p.first.Add(1)
		return kb.PDFPage{Pages: 2, Blocks: []kb.PDFBlock{{Kind: "text", Text: "newfirstword"}}}, nil
	}
	if !p.partial.Swap(true) {
		close(p.pageStarted)
		select {
		case <-p.release:
		case <-ctx.Done():
			return kb.PDFPage{}, ctx.Err()
		}
		return kb.PDFPage{}, kb.ErrInvalidPDF
	}
	return kb.PDFPage{Pages: 2, Blocks: []kb.PDFBlock{{Kind: "text", Text: "recoveredword"}}}, nil
}

func TestPDFAtomicPublicationAndSelectiveRetry(t *testing.T) {
	e := integrationEnv(t)
	if err := e.knowledge.EnsureLibrary(e.ctx, e.principal.Tenant, kb.Library{ID: "product", Name: "PDF", Keyword: true}); err != nil {
		t.Fatal(err)
	}
	reader := &stagedPDF{pageStarted: make(chan struct{}), release: make(chan struct{})}
	e.pdfReader = reader
	api := e.app(t, true)
	path := api.URL + "/api/knowledge-bases/product"
	upload := func(src string) io.ReadCloser {
		return uploadTestPDF(t, e, api.Client(), path, src)
	}
	visible := func(want string) {
		t.Helper()
		var matches []string
		if err := e.sql.Pool.QueryRow(e.ctx, `SELECT coalesce(array_agg(c.body ORDER BY c.body),'{}')
   FROM kb_chunks c JOIN kb_index_entries i ON (c.tenant_id,c.id)=(i.tenant_id,i.chunk_id)
   WHERE c.tenant_id=$1 AND i.is_enabled`, e.principal.Tenant).Scan(&matches); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(matches, ","); got != want {
			t.Fatalf("enabled chunks %q, want %q", got, want)
		}
	}
	if old := waitIngestionStatus(t, e.ctx, api.URL, "product", upload("%PDF-old")); old.State != "done" {
		t.Fatalf("original: %+v", old)
	}
	visible("legacyword")
	var queued ingestion.Status
	readJSON(t, upload("%PDF-new"), &queued)
	select {
	case <-reader.pageStarted:
	case <-time.After(8 * time.Second):
		t.Fatal("second page was not dispatched")
	}
	var duplicate ingestion.Status
	readJSON(t, upload("%PDF-new"), &duplicate)
	if duplicate.ID != queued.ID {
		t.Fatalf("duplicate created another job: %s %s", queued.ID, duplicate.ID)
	}
	visible("legacyword")
	close(reader.release)
	statusURL := fmt.Sprintf("%s/ingestions/%s", path, queued.ID)
	code, body := send(t, e.ctx, http.MethodGet, statusURL, nil, nil, true)
	if code != http.StatusOK {
		t.Fatalf("status HTTP %d", code)
	}
	partial := waitIngestionStatus(t, e.ctx, api.URL, "product", body)
	if partial.State != "done" || partial.PDF == nil || partial.PDF.Pages != 2 || fmt.Sprint(partial.PDF.FailedPages) != "[2]" {
		t.Fatalf("unexpected partial publication: %+v, PDF %+v", partial, partial.PDF)
	}
	visible("newfirstword")
	code, body = send(t, e.ctx, http.MethodPost, statusURL+"/retry", nil, nil, true)
	if code != http.StatusAccepted {
		t.Fatalf("retry HTTP %d", code)
	}
	retried := waitIngestionStatus(t, e.ctx, api.URL, "product", body)
	if retried.ID == queued.ID || retried.State != "done" || retried.PDF == nil || len(retried.PDF.FailedPages) != 0 || reader.first.Load() != 1 {
		t.Fatalf("selective retry: %+v, PDF %+v, page one executions %d", retried, retried.PDF, reader.first.Load())
	}
	visible("newfirstword,recoveredword")
}

func uploadTestPDF(t *testing.T, e testEnv, client *http.Client, path, src string) io.ReadCloser {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "publication.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(part, src); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(e.ctx, http.MethodPost, path+"/pdfs", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer integration-test-token")
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusAccepted {
		defer response.Body.Close()
		errBody, _ := io.ReadAll(response.Body)
		t.Fatalf("upload %d: %s", response.StatusCode, errBody)
	}
	return response.Body
}
func TestPDFCancelDiscardsUnpublishedChunks(t *testing.T) {
	e := integrationEnv(t)
	if err := e.knowledge.EnsureLibrary(e.ctx, e.principal.Tenant, kb.Library{ID: "product", Name: "PDF", Keyword: true}); err != nil {
		t.Fatal(err)
	}
	reader := &stagedPDF{pageStarted: make(chan struct{}), release: make(chan struct{})}
	defer close(reader.release)
	e.pdfReader = reader
	api := e.app(t, true)
	path := api.URL + "/api/knowledge-bases/product"
	var queued ingestion.Status
	readJSON(t, uploadTestPDF(t, e, api.Client(), path, "%PDF-new"), &queued)
	select {
	case <-reader.pageStarted:
	case <-time.After(8 * time.Second):
		t.Fatal("second page was not dispatched")
	}
	code, body := send(t, e.ctx, http.MethodPost, path+"/ingestions/"+queued.ID+"/cancel", nil, nil, true)
	if code != http.StatusOK {
		defer body.Close()
		b, _ := io.ReadAll(body)
		t.Fatalf("cancel HTTP %d: %s", code, b)
	}
	var cancelled ingestion.Status
	readJSON(t, body, &cancelled)
	if cancelled.State != "cancelled" || cancelled.Pending != 0 || cancelled.PDF == nil || cancelled.PDF.Pending != 0 {
		t.Fatalf("cancelled task: %+v, PDF %+v", cancelled, cancelled.PDF)
	}
	var chunks int
	if err := e.sql.Pool.QueryRow(e.ctx, "SELECT count(*) FROM kb_chunks WHERE tenant_id=$1", e.principal.Tenant).Scan(&chunks); err != nil {
		t.Fatal(err)
	}
	if chunks != 0 {
		t.Fatalf("cancelled PDF left %d staged chunks", chunks)
	}
}

func TestPDFWaitsForVisionTasksFromLaterPages(t *testing.T) {
	e := integrationEnv(t)
	if err := e.knowledge.EnsureLibrary(e.ctx, e.principal.Tenant, kb.Library{ID: "product", Name: "PDF", Keyword: true}); err != nil {
		t.Fatal(err)
	}
	e.pdfReader = pdfReaderFunc(func(_ context.Context, _ []byte, page int) (kb.PDFPage, error) {
		return kb.PDFPage{Pages: 2,
			Blocks: []kb.PDFBlock{{Kind: "text", Text: fmt.Sprintf("page %d", page)}},
			Assets: []kb.PDFAsset{{Kind: "image", Box: [4]float64{1, 2, 3, 4}, JPEG: []byte(fmt.Sprint(page))}},
		}, nil
	})
	started, release := make(chan struct{}), make(chan struct{})
	e.pdfVision = pdfVisionFunc(func(ctx context.Context, data []byte, kind string) (kb.PDFRecognition, error) {
		if kind != "image" {
			return kb.PDFRecognition{}, fmt.Errorf("unexpected image kind: %s", kind)
		}
		if string(data) == "2" {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return kb.PDFRecognition{}, ctx.Err()
			}
		}
		return kb.PDFRecognition{Text: "recognized image " + string(data)}, nil
	})
	api := e.app(t, true)
	var job ingestion.Status
	path := api.URL + "/api/knowledge-bases/product"
	readJSON(t, uploadTestPDF(t, e, api.Client(), path, "%PDF-img"), &job)
	select {
	case <-started:
	case <-time.After(8 * time.Second):
		t.Fatal("vision for page 2 was not dispatched")
	}
	var visible int
	if err := e.sql.Pool.QueryRow(e.ctx, "SELECT count(*) FROM kb_index_entries WHERE tenant_id=$1 AND is_enabled", e.principal.Tenant).Scan(&visible); err != nil || visible != 0 {
		t.Fatalf("index while vision is running: %d, %v", visible, err)
	}
	close(release)
	code, body := send(t, e.ctx, http.MethodGet, path+"/ingestions/"+job.ID, nil, nil, true)
	if code != http.StatusOK {
		t.Fatalf("status HTTP %d", code)
	}
	finished := waitIngestionStatus(t, e.ctx, api.URL, "product", body)
	if finished.State != "done" || finished.PDF == nil || !finished.PDF.VisionEnabled || finished.PDF.Chunks != 4 {
		t.Fatalf("vision publication: %+v, PDF %+v", finished, finished.PDF)
	}
}
