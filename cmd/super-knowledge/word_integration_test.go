package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"superknowledge/internal/docreader"
	"superknowledge/internal/kb"
	"superknowledge/internal/model"
)

type wordFixtureVision struct{}

func (wordFixtureVision) DescribeFigure(_ context.Context, image kb.FigureInput) (kb.FigureDescription, error) {
	if image.MediaType != "image/png" || !strings.Contains(image.Caption, "Capture") {
		return kb.FigureDescription{}, io.ErrUnexpectedEOF
	}
	return kb.FigureDescription{Description: "Screenshot shows ERR_W901.", Summary: "Connection timeout."}, nil
}

func wordFixture(t *testing.T, ctx context.Context, amount string) []byte {
	t.Helper()
	python := os.Getenv("SK_DOCREADER_PYTHON")
	if python == "" {
		python = "python"
	}
	code := `
import base64, io, sys
from docx import Document
doc = Document()
doc.add_heading('Word report', 0)
doc.add_heading('Sales and diagnostics', 1)
doc.add_paragraph('Source paragraph before the table.')
table = doc.add_table(rows=4, cols=3)
values = [['Region', 'Code', 'Sales (kg)'], ['East', 'SKA1', '100'],
          ['', 'SKB2', sys.argv[1]], ['West', 'SKC3', '300']]
for row, data in zip(table.rows, values):
    for cell, text in zip(row.cells, data): cell.text = text
table.cell(1, 0).merge(table.cell(2, 0))
raw = base64.b64decode('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jB9sAAAAASUVORK5CYII=')
p = doc.add_paragraph('Before image. ')
p.add_run().add_picture(io.BytesIO(raw))
p.add_run(' After image.')
doc.add_paragraph('Figure 1 Capture', style='Caption')
doc.add_paragraph('Final source paragraph.')
encoded = io.BytesIO()
doc.save(encoded)
sys.stdout.buffer.write(encoded.getvalue())
`
	cmd := exec.CommandContext(ctx, python, "-B", "-c", code, amount)
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	data, err := cmd.Output()
	if err != nil {
		t.Fatalf("generate Word fixture: %v %s", err, diagnostics.String())
	}
	return data
}

func TestWordUploadSearchAndCitation(t *testing.T) {
	e := integrationEnv(t)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	e.knowledge.WordParser = docreader.Reader{Dir: root}
	e.knowledge.FigureDescriber = wordFixtureVision{}
	if err := e.knowledge.EnsureLibrary(e.ctx, e.principal.Tenant, kb.Library{
		ID: "product", Name: "Word", Keyword: true, EmbeddingModel: e.knowledge.Embedder.ID(),
	}); err != nil {
		t.Fatal(err)
	}
	chat := scriptModel(func(_ context.Context, req model.Request, _ func(string) error) (model.Response, error) {
		var query string
		for _, msg := range req.Messages {
			if msg.Role == "user" && strings.Contains(msg.Content, "ERR_W901") {
				query = "ERR_W901"
			}
			if msg.Role == "user" && strings.Contains(msg.Content, "SKB2") {
				query = "SKB2"
			}
			if msg.Role != "tool" {
				continue
			}
			var result struct {
				Results []struct {
					ID      string
					Content string
				}
			}
			if json.Unmarshal([]byte(msg.Content), &result) == nil && len(result.Results) > 0 {
				answer := result.Results[0].Content + ` <ref id="` + result.Results[0].ID + `"/>`
				return model.Response{Text: answer, Finish: "stop"}, nil
			}
		}
		return model.Response{Finish: "tool_calls", Calls: []model.ToolCall{{
			ID: "find-word", Type: "function", Function: model.FunctionCall{Name: "search_knowledge",
				Arguments: `{"mode":"keyword","query":"` + query + `","limit":1}`},
		}}}, nil
	})
	app := e.appWithModel(t, true, chat)
	upload := func(original []byte, want int) kb.IngestResult {
		t.Helper()
		var buffer bytes.Buffer
		form := multipart.NewWriter(&buffer)
		part, err := form.CreateFormFile("file", "sample.docx")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(original); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(e.ctx, http.MethodPut, app.URL+"/api/knowledge-bases/product/word/report", &buffer)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer integration-test-token")
		req.Header.Set("Content-Type", form.FormDataContentType())
		res, err := app.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			body, _ := io.ReadAll(res.Body)
			t.Fatalf("upload %d: %s", res.StatusCode, body)
		}
		var out kb.IngestResult
		if want == 200 {
			readJSON(t, res.Body, &out)
		}
		return out
	}
	original := wordFixture(t, e.ctx, "200")
	if _, _, err := e.knowledge.WordParser.ParseWord(e.ctx, kb.WordFile{Filename: "sample.docx", Content: original}, 512); err != nil {
		t.Fatalf("parse generated fixture: %v", err)
	}
	noVision := e.knowledge
	noVision.FigureDescriber = nil
	without, err := noVision.Ingest(e.ctx, e.principal.Tenant, kb.Document{ID: "report", Library: "product",
		Word: &kb.WordFile{Filename: "sample.docx", Content: original}})
	if err != nil || without.Word == nil || len(without.Word.Warnings) != 1 {
		t.Fatalf("Word without vision must still publish its text and tables: %+v %v", without, err)
	}
	first := upload(original, 200)
	if first.Version == without.Version {
		t.Fatal("enriching the original image must publish a new index version")
	}
	if first.Chunks < 5 || first.Word == nil || len(first.Word.Warnings) != 0 {
		t.Fatalf("word report: %+v", first)
	}
	if repeat := upload(original, 200); repeat.Version != first.Version || repeat.Chunks != first.Chunks {
		t.Fatalf("repeat: %+v", repeat)
	}
	scope := kb.Scope{Tenant: e.principal.Tenant, Libraries: []string{"product"}}
	results, err := e.knowledge.Search(e.ctx, scope, kb.SearchArgs{Query: "SKB2", Mode: "keyword"})
	if err != nil || len(results.Results) == 0 {
		t.Fatalf("search: %+v %v", results, err)
	}
	hit := results.Results[0]
	if hit.Word == nil || hit.Word.Table != 1 || !reflect.DeepEqual(hit.Word.Rows, [][2]int{{2, 4}}) ||
		!strings.Contains(hit.Body, "Sales 200 kg") || hit.MatchType != "exact" {
		t.Fatalf("table result: %+v", hit)
	}
	if table, err := e.knowledge.ReadWordTable(e.ctx, scope, hit.ID); err != nil || len(table) == 0 {
		t.Fatalf("table read: %+v %v", table, err)
	}
	cite := func(query, id string) string {
		t.Helper()
		run, status := start(t, e, app.URL, id, id, query)
		if status != 202 {
			t.Fatalf("start: %d", status)
		}
		out := completion(t, events(t, e, app.URL, run.ID, 0))
		if len(out.Citations) != 1 {
			t.Fatalf("expected citation for %q: %+v", query, out)
		}
		return app.URL + "/api/citations/" + out.Citations[0]["id"]
	}
	tableLink := cite("SKB2", "word-table")
	figureLink := cite("ERR_W901", "word-figure")
	status, body := send(t, e.ctx, "GET", figureLink+"?view=figure", nil, nil, true)
	var figure struct {
		Figure    kb.WordFigure
		Available bool
	}
	readJSON(t, body, &figure)
	if status != 200 || !figure.Available || figure.Figure.ID != 1 || figure.Figure.Caption != "Figure 1 Capture" {
		t.Fatalf("figure citation: %d %+v", status, figure)
	}
	status, body = send(t, e.ctx, "GET", figureLink+"?view=image", nil, nil, true)
	png, err := io.ReadAll(body)
	body.Close()
	if err != nil || status != 200 || http.DetectContentType(png) != "image/png" {
		t.Fatalf("image response %d %v", status, err)
	}
	upload([]byte("not a Word file"), 422)
	newVersion := upload(wordFixture(t, e.ctx, "220"), 200)
	if newVersion.Version == first.Version {
		t.Fatal("new bytes should publish a new version")
	}
	status, body = send(t, e.ctx, "GET", tableLink+"?view=table", nil, nil, true)
	var table kb.WordTable
	readJSON(t, body, &table)
	if status != 200 || table.ID != 1 || table.Cells[1][0].RowSpan != 2 || table.Cells[2][1].Text != "200" {
		t.Fatalf("historical table citation: %d %+v", status, table)
	}
	status, body = send(t, e.ctx, "GET", tableLink+"?view=download", nil, nil, true)
	data, err := io.ReadAll(body)
	body.Close()
	if status != 200 || err != nil || !bytes.Equal(data, original) {
		t.Fatal("historical Word download differs from original")
	}
}
