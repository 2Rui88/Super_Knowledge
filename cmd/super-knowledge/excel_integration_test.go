package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"superknowledge/internal/docreader"
	"superknowledge/internal/kb"
)

func TestExcelUploadSearchAndCitation(t *testing.T) {
	e := integrationEnv(t)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	e.knowledge.DocReader = docreader.Reader{Dir: root}
	e.knowledge.Settings.ChunkRunes = 220 // Fit two July records per block.
	const filename = "订单样例.xlsx"
	original, err := os.ReadFile(filepath.Join(root, "testdata", "workbooks", filename))
	if err != nil {
		t.Fatal(err)
	}
	library := kb.Library{ID: "product", Name: "订单", Keyword: true, EmbeddingModel: e.knowledge.Embedder.ID()}
	if err := e.knowledge.EnsureLibrary(e.ctx, e.principal.Tenant, library); err != nil {
		t.Fatal(err)
	}
	if err := e.knowledge.EnsureLibrary(e.ctx, e.principal.Tenant, kb.Library{
		ID: "operations", Name: "关键词", Keyword: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.knowledge.Ingest(e.ctx, e.principal.Tenant, kb.Document{
		ID: "orders", Library: "operations", Title: filename,
		Workbook: &kb.Workbook{Filename: filename, Content: original},
	}); !errors.Is(err, kb.ErrWorkbookIndexes) {
		t.Fatalf("Excel needs both indexes: %v", err)
	}
	app := e.app(t, true)
	path := app.URL + "/api/knowledge-bases/product/workbooks/orders"
	upload := func(data []byte, expected int) kb.IngestResult {
		t.Helper()
		var payload bytes.Buffer
		form := multipart.NewWriter(&payload)
		if err := form.WriteField("header_row", "1"); err != nil {
			t.Fatal(err)
		}
		part, err := form.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(e.ctx, http.MethodPut, path, &payload)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.Header.Set("Authorization", "Bearer integration-test-token")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != expected {
			data, _ := io.ReadAll(res.Body)
			t.Fatalf("upload HTTP %d, want %d: %s", res.StatusCode, expected, data)
		}
		var result kb.IngestResult
		readJSON(t, res.Body, &result)
		return result
	}
	first := upload(original, 200)
	if first.Chunks != 3 || first.IndexRows != 3 || first.Version == "" {
		t.Fatalf("wrong Excel publication: %+v", first)
	}
	if repeat := upload(original, 200); repeat != first {
		t.Fatalf("repeat upload changed version: %+v", repeat)
	}
	scope := kb.Scope{Tenant: e.principal.Tenant, Libraries: []string{"product"}}
	chunks, err := e.knowledge.ReadDocument(e.ctx, scope, kb.DocumentRef{
		Library: "product", Document: "orders", Version: first.Version,
	}, kb.ReadArgs{})
	if err != nil || len(chunks) != 3 {
		t.Fatalf("read spreadsheet chunks: %+v %v", chunks, err)
	}
	for i, want := range []struct {
		sheet string
		rows  []int
	}{{"7月", []int{2, 3}}, {"7月", []int{5}}, {"8月", []int{2}}} {
		if chunks[i].Sheet != want.sheet || !reflect.DeepEqual(chunks[i].Rows, want.rows) {
			t.Fatalf("chunk %d: %+v, want %+v", i, chunks[i], want)
		}
	}
	for _, want := range []string{"客户编号: 0007", "下单日期: 2026-07-01", "折扣: 12.5%", "H: 线上", "状态 (2): 已确认"} {
		if !strings.Contains(chunks[0].Body, want) {
			t.Errorf("chunk did not preserve %q: %q", want, chunks[0].Body)
		}
	}
	search := func(mode, query string) kb.SearchResult {
		t.Helper()
		result, err := e.knowledge.Search(e.ctx, scope, kb.SearchArgs{Mode: mode, Query: query, Limit: 3})
		if err != nil || len(result.Results) == 0 {
			t.Fatalf("%s search %q: %+v %v", mode, query, result, err)
		}
		return result
	}
	for _, mode := range []string{"keyword", "hybrid"} {
		hit := search(mode, "O003 的金额和状态是什么").Results[0]
		if hit.ID != chunks[1].ID || hit.MatchType != "exact" {
			t.Fatalf("exact order code was not ranked first: %+v", hit)
		}
	}
	if hit := search("keyword", "0007").Results[0]; hit.ID != chunks[0].ID || hit.MatchType != "exact" {
		t.Fatalf("leading-zero identifier was not found: %+v", hit)
	}
	vector := search("semantic", "发往华南且已发货的订单")
	if vector.Branches[0].VectorHits == 0 || !slices.ContainsFunc(vector.Results, func(hit kb.Hit) bool {
		return hit.ID == chunks[0].ID && hit.MatchType == "vector"
	}) {
		t.Fatalf("vector search missed the July shipment: %+v", vector)
	}
	r, status := start(t, e, app.URL, "orders", "order-lookup", "O003 的金额和状态是什么")
	if status != 202 {
		t.Fatalf("queueing order question: %d", status)
	}
	final := completion(t, events(t, e, app.URL, r.ID, 0))
	if !strings.Contains(final.Answer, "订单金额: 310 元") || !strings.Contains(final.Answer, "状态: 已支付") ||
		strings.Contains(final.Answer, "O002") || len(final.Citations) != 1 {
		t.Fatalf("answer did not use the matching order row: %+v", final)
	}
	citation := app.URL + "/api/citations/" + final.Citations[0]["id"]
	status, body := send(t, e.ctx, "GET", citation, nil, nil, true)
	var cited kb.Chunk
	readJSON(t, body, &cited)
	if status != 200 || cited.ID != chunks[1].ID {
		t.Fatalf("citation did not resolve the matched chunk: %d %+v", status, cited)
	}
	status, body = send(t, e.ctx, "GET", citation+"?view=worksheet", nil, nil, true)
	var sheet struct {
		Sheet   string
		Records []kb.ExcelRecord
	}
	readJSON(t, body, &sheet)
	if status != 200 || sheet.Sheet != "7月" || len(sheet.Records) != 1 || sheet.Records[0].Row != 5 ||
		sheet.Records[0].Fields[2].Value != "310 元" {
		t.Fatalf("citation did not open original July row 5: %d %+v", status, sheet)
	}

	upload([]byte("invalid"), 422)
	if hit := search("keyword", "O003").Results[0]; hit.Version != first.Version {
		t.Fatalf("failed parse replaced current version: %+v", hit)
	}
	updated := updateWorkbookAmount(t, original)
	broken := e.knowledge
	broken.Embedder = failingEmbedder{}
	if _, err := broken.Ingest(e.ctx, e.principal.Tenant, kb.Document{
		ID: "orders", Library: "product", Title: filename,
		Workbook: &kb.Workbook{Filename: filename, Content: updated},
	}); err == nil {
		t.Fatal("an embedding failure should prevent publication")
	}
	if hit := search("hybrid", "O003").Results[0]; hit.Version != first.Version {
		t.Fatalf("failed embedding replaced current version: %+v", hit)
	}
	second := upload(updated, 200)
	if second.Version == first.Version || second.Chunks != 3 || second.IndexRows != 3 {
		t.Fatalf("updated workbook did not publish a distinct version: %+v", second)
	}
	after := search("hybrid", "O003")
	if hit := after.Results[0]; hit.Version != second.Version || !strings.Contains(hit.Body, "订单金额: 731 元") {
		t.Fatalf("updated order is not searchable: %+v", hit)
	}
	for _, hit := range after.Results {
		if hit.Version != second.Version {
			t.Fatalf("retrieval returned an old version: %+v", hit)
		}
	}
	status, body = send(t, e.ctx, "GET", citation+"?view=download", nil, nil, true)
	defer body.Close()
	oldWorkbook, err := io.ReadAll(body)
	if err != nil || status != 200 || !bytes.Equal(oldWorkbook, original) {
		t.Fatalf("old citation did not retain original workbook: %d %v", status, err)
	}
}

func updateWorkbookAmount(t *testing.T, original []byte) []byte {
	t.Helper()
	input, err := zip.NewReader(bytes.NewReader(original), int64(len(original)))
	if err != nil {
		t.Fatal(err)
	}
	var updated bytes.Buffer
	output := zip.NewWriter(&updated)
	changed := false
	for _, file := range input.File {
		if file.Name != "xl/worksheets/sheet1.xml" {
			if err := output.Copy(file); err != nil {
				t.Fatal(err)
			}
			continue
		}
		xml, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		contents, err := io.ReadAll(xml)
		xml.Close()
		if err != nil {
			t.Fatal(err)
		}
		before, after := []byte(">310<"), []byte(">731<")
		if bytes.Count(contents, before) != 1 {
			t.Fatal("fixture must contain one July cell with 310")
		}
		member, err := output.Create(file.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write(bytes.Replace(contents, before, after, 1)); err != nil {
			t.Fatal(err)
		}
		changed = true
	}
	if !changed {
		t.Fatal("July worksheet missing from fixture")
	}
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	return updated.Bytes()
}
