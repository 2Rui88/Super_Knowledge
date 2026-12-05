package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"superknowledge/internal/kb"
	"superknowledge/internal/model"
)

// visioParser stands in for the Python DocReader: it hands back a document with one embedded Visio figure.
type visioParser struct{}

func (visioParser) ParseWord(context.Context, kb.WordFile, int) (kb.ParsedWord, error) {
	return kb.ParsedWord{Version: "word-units-v1", Units: []kb.WordUnit{
		{Type: "heading", Block: 1, Level: 1, Text: "审批流程"},
		{Type: "text", Block: 2, Position: 1, Role: "body", Text: "流程如下。", Section: []string{"审批流程"}},
		{Type: "text", Block: 3, Role: "figure_caption", Text: "图 1 审批流程", Section: []string{"审批流程"}},
	}, Figures: []kb.WordFigure{{ID: 1, Block: 2, Kind: "visio", Part: "word/embeddings/flow.vsdx", Program: "Visio.Drawing.15",
		Caption: "图 1 审批流程", CaptionBlock: 3, Section: []string{"审批流程"}, Position: 2}}}, nil
}

func (visioParser) ParseWordTable(context.Context, []byte, int) (kb.WordTable, error) {
	return kb.WordTable{}, nil
}

// visioDrawing is the .vsdx package Word embeds: a three-step approval flow.
func visioDrawing(t *testing.T) []byte {
	t.Helper()
	var drawing bytes.Buffer
	z := zip.NewWriter(&drawing)
	page, err := z.Create("visio/pages/page1.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.Write([]byte(`<PageContents><Shapes>
<Shape ID="1" NameU="Start/End"><Text>提交申请</Text></Shape>
<Shape ID="2" NameU="Process"><Text>部门经理审批</Text></Shape>
<Shape ID="3" NameU="Terminator"><Text>归档</Text></Shape>
<Shape ID="9" NameU="Dynamic connector"/>
<Shape ID="10" NameU="Dynamic connector"/>
</Shapes><Connects>
<Connect FromSheet="9" FromCell="BeginX" ToSheet="1"/><Connect FromSheet="9" FromCell="EndX" ToSheet="2"/>
<Connect FromSheet="10" FromCell="BeginX" ToSheet="2"/><Connect FromSheet="10" FromCell="EndX" ToSheet="3"/>
</Connects></PageContents>`)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return drawing.Bytes()
}

// visioFixture builds a DOCX package whose only entry is the embedded Visio drawing.
func visioFixture(t *testing.T) []byte {
	t.Helper()
	var document bytes.Buffer
	z := zip.NewWriter(&document)
	embedded, err := z.Create("word/embeddings/flow.vsdx")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := embedded.Write(visioDrawing(t)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return document.Bytes()
}

func TestVisioFlowIsIndexedCitedAndServed(t *testing.T) {
	e := integrationEnv(t)
	e.knowledge.WordParser = visioParser{}
	scope := kb.Scope{Tenant: e.principal.Tenant, Libraries: []string{"product"}}
	if err := e.knowledge.EnsureLibrary(e.ctx, e.principal.Tenant, kb.Library{
		ID: "product", Name: "流程", Keyword: true, EmbeddingModel: e.knowledge.Embedder.ID(),
	}); err != nil {
		t.Fatal(err)
	}

	var readResult, flowHandle string
	chat := scriptModel(func(_ context.Context, req model.Request, _ func(string) error) (model.Response, error) {
		var last model.Message
		round := 0
		for _, msg := range req.Messages {
			if msg.Role == "tool" {
				last, round = msg, round+1
			}
		}
		switch {
		case round == 0:
			return model.Response{Finish: "tool_calls", Calls: []model.ToolCall{{ID: "find-flow", Type: "function", Function: model.FunctionCall{
				Name: "search_knowledge", Arguments: `{"mode":"keyword","query":"部门经理审批","limit":5}`}}}}, nil
		case last.ToolCallID == "find-flow":
			// The flow chunk is the hit that carries node names, wherever it ranks.
			var found struct {
				Results []struct {
					ID        string   `json:"id"`
					FlowNodes []string `json:"flow_nodes"`
				} `json:"results"`
			}
			if json.Unmarshal([]byte(last.Content), &found) == nil {
				for _, item := range found.Results {
					if len(item.FlowNodes) > 0 {
						flowHandle = item.ID
					}
				}
			}
			return model.Response{Finish: "tool_calls", Calls: []model.ToolCall{{ID: "read-flow", Type: "function", Function: model.FunctionCall{
				Name: "read_document", Arguments: `{"id":"` + flowHandle + `","figure":true}`}}}}, nil
		default:
			readResult = last.Content
			return model.Response{Finish: "stop", Text: `部门经理审批之后进入归档 <ref id="` + flowHandle + `" nodes="部门经理审批|归档|不存在的"/>。`}, nil
		}
	})
	app := e.appWithModel(t, true, chat)

	original := visioFixture(t)
	var buffer bytes.Buffer
	form := multipart.NewWriter(&buffer)
	part, err := form.CreateFormFile("file", "flow.docx")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(original); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(e.ctx, http.MethodPut, app.URL+"/api/knowledge-bases/product/word/flow", &buffer)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer integration-test-token")
	req.Header.Set("Content-Type", form.FormDataContentType())
	res, err := app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusAccepted {
		res.Body.Close()
		t.Fatalf("upload HTTP %d", res.StatusCode)
	}
	report := waitIngest(t, e.ctx, app.URL, "product", res.Body, "done")
	if report.Word == nil || len(report.Word.Warnings) != 0 || len(report.Word.Flows) != 1 {
		t.Fatalf("upload %d: %+v", res.StatusCode, report)
	}
	flow := report.Word.Flows[0]
	if flow.Status != "parsed" || len(flow.Nodes) != 3 || !strings.HasPrefix(flow.Nodes[1].Description, "「部门经理审批」是处理步骤") {
		t.Fatalf("published flow: %+v", flow)
	}

	results, err := e.knowledge.Search(e.ctx, scope, kb.SearchArgs{Query: "部门经理审批", Mode: "keyword"})
	if err != nil || len(results.Results) == 0 {
		t.Fatalf("search: %+v %v", results, err)
	}
	var hit kb.Hit
	for _, candidate := range results.Results {
		if candidate.Word != nil && candidate.Word.Figure == 1 {
			hit = candidate
		}
	}
	if hit.ID == "" || !strings.Contains(hit.Body, "「部门经理审批」是处理步骤") ||
		!reflect.DeepEqual(hit.Word.Nodes, []kb.FlowNodeRef{{ID: "page1:1", Name: "提交申请"}, {ID: "page1:2", Name: "部门经理审批"}, {ID: "page1:3", Name: "归档"}}) ||
		!strings.HasSuffix(hit.Section, "图 1 审批流程") {
		t.Fatalf("flow chunk is not searchable with its nodes: %+v", hit)
	}
	whole, err := e.knowledge.ReadWordFigure(e.ctx, scope, hit.ID)
	if err != nil || len(whole) != 1 || whole[0].ID != hit.ID {
		t.Fatalf("figure read: %+v %v", whole, err)
	}
	_, view, available, err := e.knowledge.WordFigureView(e.ctx, scope, hit.Chunk)
	if err != nil || available || view == nil || len(view.Nodes) != 3 || len(view.Warnings) != 0 {
		t.Fatalf("figure view: available=%v %+v %v", available, view, err)
	}

	run, status := start(t, e, app.URL, "flow", "flow-one", "部门经理审批之后是什么？")
	if status != 202 {
		t.Fatalf("start: %d", status)
	}
	final := completion(t, events(t, e, app.URL, run.ID, 0))
	if flowHandle == "" || strings.Contains(final.Answer, "nodes=") ||
		!strings.Contains(final.Answer, `<ref id="`+flowHandle+`"/>`) || len(final.Citations) != 1 {
		t.Fatalf("the stored answer keeps the plain marker: %+v", final)
	}
	var read struct {
		Status  string `json:"status"`
		Results []struct {
			ID      string   `json:"id"`
			Content string   `json:"content"`
			Nodes   []string `json:"flow_nodes"`
		} `json:"results"`
	}
	if json.Unmarshal([]byte(readResult), &read) != nil || read.Status != "ok" || len(read.Results) == 0 ||
		read.Results[0].ID != flowHandle || !reflect.DeepEqual(read.Results[0].Nodes, []string{"提交申请", "部门经理审批", "归档"}) {
		t.Fatalf("figure read through the agent: %s", readResult)
	}

	link := app.URL + "/api/citations/" + final.Citations[0]["id"]
	status, body := send(t, e.ctx, "GET", link, nil, nil, true)
	var citation struct {
		kb.Chunk
		CitationNodes []string `json:"citation_nodes"`
	}
	readJSON(t, body, &citation)
	if status != 200 || !reflect.DeepEqual(citation.CitationNodes, []string{"部门经理审批", "归档"}) || citation.Word == nil || citation.Word.Figure != 1 {
		t.Fatalf("citation %d: %+v", status, citation)
	}
	status, body = send(t, e.ctx, "GET", link+"?view=figure", nil, nil, true)
	var detail struct {
		Available bool         `json:"available"`
		Flow      *kb.WordFlow `json:"flow"`
	}
	readJSON(t, body, &detail)
	if status != 200 || detail.Available || detail.Flow == nil || len(detail.Flow.Edges) != 2 || detail.Flow.Figure != 1 {
		t.Fatalf("figure view %d: %+v", status, detail)
	}
}

// wordVisioFixture builds the same document the way Word stores it: an OLE object whose ProgID is
// Visio, a PNG preview and a caption paragraph. Like the other Word fixtures it needs the Python
// environment of the DocReader.
func wordVisioFixture(t *testing.T, ctx context.Context, drawing []byte) []byte {
	t.Helper()
	python := os.Getenv("SK_DOCREADER_PYTHON")
	if python == "" {
		python = "python"
	}
	code := `
import base64, io, sys
from docx import Document
from docx.oxml import parse_xml
from docx.opc.packuri import PackURI
from docx.opc.part import Part

drawing = sys.stdin.buffer.read()
doc = Document()
doc.add_heading('审批流程', 1)
doc.add_paragraph('流程如下。')
raw = base64.b64decode(sys.argv[1])
image_rid, _ = doc.part.get_or_add_image(io.BytesIO(raw))
ole = Part(PackURI('/word/embeddings/oleObject1.vsdx'), 'application/vnd.ms-visio.drawing',
           blob=drawing, package=doc.part.package)
ole_rid = doc.part.relate_to(ole, 'http://schemas.openxmlformats.org/officeDocument/2006/relationships/oleObject')
xmlns = ('xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" '
         'xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" '
         'xmlns:v="urn:schemas-microsoft-com:vml" '
         'xmlns:o="urn:schemas-microsoft-com:office:office"')
doc.add_paragraph()._p.append(parse_xml(
    '<w:r %s><w:object w:dxaOrig="4536" w:dyaOrig="3024">'
    '<v:shape id="_x0000_i1025" type="#_x0000_t75" style="width:240pt;height:160pt" o:ole="">'
    '<v:imagedata r:id="%s" o:title=""/></v:shape>'
    '<o:OLEObject Type="Embed" ProgID="Visio.Drawing.15" ShapeID="_x0000_i1025" DrawAspect="Content" '
    'ObjectID="_1700000000" r:id="%s"/></w:object></w:r>'
    % (xmlns, image_rid, ole_rid)))
doc.add_paragraph('图 1 审批流程', style='Caption')
doc.save(sys.stdout.buffer)
`
	var preview bytes.Buffer
	if err := png.Encode(&preview, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, python, "-B", "-c", code, base64.StdEncoding.EncodeToString(preview.Bytes()))
	cmd.Stdin = bytes.NewReader(drawing)
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	data, err := cmd.Output()
	if err != nil {
		t.Fatalf("generate Visio fixture: %v %s", err, diagnostics.String())
	}
	return data
}

// Word's own package layout must survive the real Python DocReader and reach the index unchanged.
func TestVisioFlowFromWordPackage(t *testing.T) {
	e := integrationEnv(t)
	e.knowledge.WordParser = localReader(t)
	if err := e.knowledge.EnsureLibrary(e.ctx, e.principal.Tenant, kb.Library{
		ID: "product", Name: "流程", Keyword: true, EmbeddingModel: e.knowledge.Embedder.ID(),
	}); err != nil {
		t.Fatal(err)
	}
	original := wordVisioFixture(t, e.ctx, visioDrawing(t))
	parsed, err := e.knowledge.WordParser.ParseWord(e.ctx, kb.WordFile{Filename: "flow.docx", Content: original}, 512)
	if err != nil || len(parsed.Figures) != 1 {
		t.Fatalf("parse the Word package: %+v %v", parsed.Figures, err)
	}
	figure := parsed.Figures[0]
	if figure.Kind != "visio" || figure.Program != "Visio.Drawing.15" || !strings.HasSuffix(figure.Part, ".vsdx") ||
		!strings.HasPrefix(figure.Preview, "word/media/") || figure.Caption != "图 1 审批流程" {
		t.Fatalf("registered figure: %+v", figure)
	}
	document := kb.Document{ID: "flow", Library: "product", Word: &kb.WordFile{Filename: "flow.docx", Content: original}}
	first, err := e.publish(t, e.knowledge, e.principal.Tenant, document)
	if err != nil || first.Word == nil || len(first.Word.Warnings) != 0 || len(first.Word.Flows) != 1 ||
		first.Word.Flows[0].Status != "parsed" || len(first.Word.Flows[0].Nodes) != 3 {
		t.Fatalf("ingest: %+v %v", first.Word, err)
	}
	// Parsing and rendering repeat exactly, so uploading the same file keeps its version.
	again, err := e.publish(t, e.knowledge, e.principal.Tenant, document)
	if err != nil || again.Version != first.Version {
		t.Fatalf("re-import: %q then %q %v", first.Version, again.Version, err)
	}
	scope := kb.Scope{Tenant: e.principal.Tenant, Libraries: []string{"product"}}
	results, err := e.knowledge.Search(e.ctx, scope, kb.SearchArgs{Query: "部门经理审批", Mode: "keyword"})
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range results.Results {
		if candidate.Word == nil || candidate.Word.Figure != 1 {
			continue
		}
		if !strings.Contains(candidate.Body, "「部门经理审批」是处理步骤") || len(candidate.Word.Nodes) != 3 ||
			!strings.HasSuffix(candidate.Section, "图 1 审批流程") {
			t.Fatalf("flow chunk: %+v", candidate)
		}
		_, view, available, err := e.knowledge.WordFigureView(e.ctx, scope, candidate.Chunk)
		if err != nil || !available || view == nil || len(view.Edges) != 2 || len(view.Warnings) != 0 {
			t.Fatalf("figure view with the Word preview: available=%v %+v %v", available, view, err)
		}
		return
	}
	t.Fatal("the flow chunk is not a keyword hit")
}
