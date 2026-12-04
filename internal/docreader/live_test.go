package docreader_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"superknowledge/internal/docreader"
	"superknowledge/internal/kb"
	"superknowledge/internal/pybridge"
	"superknowledge/internal/pybridge/pybridgetest"
)

// The tests in this file run the client against the real Python package, as a subprocess and
// as the resident service. They need an interpreter with the parser dependencies: name one in
// SK_TEST_PYTHON, or have "python" on PATH. Without one they are skipped.

func livePython(t *testing.T) (python, root string) {
	t.Helper()
	python = os.Getenv("SK_TEST_PYTHON")
	if python == "" {
		python = "python"
	}
	if err := exec.Command(python, "-c", "import defusedxml, docx, openpyxl, pymupdf, xlrd").Run(); err != nil {
		t.Skipf("no Python with the parser dependencies; set SK_TEST_PYTHON: %v", err)
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return python, root
}

// liveFixtures writes a three-page PDF and a DOCX with one table into a directory.
func liveFixtures(t *testing.T, python string) (pdf, docx []byte) {
	t.Helper()
	dir := t.TempDir()
	const code = `
import sys
import pymupdf
from docx import Document
book = pymupdf.open()
for number in range(1, 4):
    book.new_page().insert_text((72, 72), "Live page %d" % number, fontsize=12)
book.save(sys.argv[1] + "/live.pdf")
book.close()
document = Document()
document.add_heading("Live report", 0)
table = document.add_table(rows=2, cols=2)
for row, values in enumerate([["Region", "Sales"], ["East", "100"]]):
    for column, value in enumerate(values):
        table.cell(row, column).text = value
document.save(sys.argv[1] + "/live.docx")
`
	cmd := exec.Command(python, "-I", "-B", "-c", code, dir)
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	if err := cmd.Run(); err != nil {
		t.Fatalf("build fixtures: %v %s", err, diagnostics.String())
	}
	var err error
	if pdf, err = os.ReadFile(filepath.Join(dir, "live.pdf")); err != nil {
		t.Fatal(err)
	}
	if docx, err = os.ReadFile(filepath.Join(dir, "live.docx")); err != nil {
		t.Fatal(err)
	}
	return pdf, docx
}

func workbookFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "workbooks", "订单样例.xlsx"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func readLiveDocuments(t *testing.T, r *docreader.Reader, python string) {
	t.Helper()
	ctx := context.Background()
	pdf, docx := liveFixtures(t, python)

	page, err := r.ReadPDFPage(ctx, pdf, 2)
	if err != nil || page.Pages != 3 || len(page.Blocks) != 1 || !strings.Contains(page.Blocks[0].Text, "Live page 2") {
		t.Fatalf("page 2: %+v %v", page, err)
	}
	if page, err = r.ReadPDFPage(ctx, pdf, 4); !errors.Is(err, kb.ErrInvalidPDF) {
		t.Fatalf("a page beyond the end: %+v %v", page, err)
	}
	image, err := r.PreviewPDF(ctx, pdf, kb.PDFLocation{Page: 3, Kind: "text", Box: [4]float64{60, 60, 220, 90}})
	if err != nil || !bytes.HasPrefix(image, []byte{0xff, 0xd8}) {
		t.Fatalf("preview: %x %v", image, err)
	}

	parsed, err := r.ParseWord(ctx, kb.WordFile{Filename: "live.docx", Content: docx}, 800)
	if err != nil || parsed.Version != docreader.WordUnits || parsed.Title != "Live report" || len(parsed.Tables) != 1 {
		t.Fatalf("word: %+v %v", parsed, err)
	}
	table, err := r.ParseWordTable(ctx, docx, 1)
	if err != nil || len(table.Cells) != 2 || table.Cells[0][0].Text != "Region" || table.Cells[1][1].Text != "100" {
		t.Fatalf("word table: %+v %v", table, err)
	}
	legacy := append([]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}, []byte("rest")...)
	if _, err := r.ParseWord(ctx, kb.WordFile{Filename: "legacy.doc", Content: legacy}, 800); !errors.Is(err, kb.ErrInvalidWord) ||
		!strings.Contains(err.Error(), "converted") {
		t.Fatalf("a legacy document must be converted before it is parsed: %v", err)
	}

	records, err := r.Parse(ctx, kb.Workbook{Filename: "订单样例.xlsx", Content: workbookFixture(t), HeaderRow: 1})
	if err != nil {
		t.Fatal(err)
	}
	var july bool
	for _, record := range records {
		if record.Sheet == "7月" && record.Row == 5 && strings.Contains(record.Text, "310 元") {
			july = true
		}
	}
	if !july {
		t.Fatalf("the July order with amount 310 is missing: %d records", len(records))
	}
}

func TestTheRealPackageReadsDocumentsAsAProcess(t *testing.T) {
	python, root := livePython(t)
	r, err := docreader.New(pybridge.Options{Timeout: 2 * time.Minute}, pybridge.Local{Python: python, Dir: root})
	if err != nil {
		t.Fatal(err)
	}
	readLiveDocuments(t, r, python)
}

func TestTheRealServiceReadsDocumentsOverHTTP(t *testing.T) {
	python, root := livePython(t)
	address := pybridgetest.StartService(t, python, root, "docreader.server", pybridgetest.FreePort(t),
		"DOCREADER_AUTH_TOKEN=live-token", "DOCREADER_CACHE_MB=64")

	r, err := docreader.New(pybridge.Options{URL: address, Token: "live-token", Timeout: 2 * time.Minute, ReadyTimeout: time.Minute},
		pybridge.Local{})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Check(context.Background()); err != nil {
		t.Fatalf("the service did not come up: %v", err)
	}
	readLiveDocuments(t, r, python)
	if err := r.ReleasePDF(context.Background(), []byte("%PDF-1.7 released")); err != nil {
		t.Fatalf("releasing a document the service never held: %v", err)
	}

	withoutToken, _ := docreader.New(pybridge.Options{URL: address, Timeout: time.Minute, ReadyTimeout: time.Minute}, pybridge.Local{})
	if _, err := withoutToken.ReadPDFPage(context.Background(), []byte("%PDF-1.7 x"), 1); !errors.Is(err, pybridge.ErrUnavailable) ||
		!strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("a request without the token: %v", err)
	}
	if _, err := docreader.New(pybridge.Options{URL: "ftp://127.0.0.1"}, pybridge.Local{}); err == nil {
		t.Fatal("a URL without HTTP is accepted")
	}
}
