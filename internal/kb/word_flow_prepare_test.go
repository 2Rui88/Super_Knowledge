package kb

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type fixtureWordParser struct{ parsed ParsedWord }

func (p fixtureWordParser) ParseWord(context.Context, WordFile, int) (ParsedWord, error) {
	return p.parsed, nil
}

// wordSettings are the indexing settings a Word import needs; the limits leave room for the
// figures the tests describe.
var wordSettings = Settings{ChunkRunes: 800, WordChunkRunes: 512, WordParseTimeout: time.Minute,
	WordImageBudget: time.Minute, WordMaxImages: 64}


func (fixtureWordParser) ParseWordTable(context.Context, []byte, int) (WordTable, error) {
	return WordTable{}, nil
}

type fixtureDescriber struct{}

func (fixtureDescriber) DescribeFigure(context.Context, FigureInput) (FigureDescription, error) {
	return FigureDescription{Description: "流程图的视觉描述。", Summary: "概括。"}, nil
}

// wordPackage builds a DOCX package from its entries.
func wordPackage(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var document bytes.Buffer
	z := zip.NewWriter(&document)
	for name, data := range entries {
		part, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return document.Bytes()
}

func embeddedVisio(t *testing.T, pageXML string) []byte {
	var drawing bytes.Buffer
	z := zip.NewWriter(&drawing)
	page, err := z.Create("visio/pages/page1.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.Write([]byte(pageXML)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return drawing.Bytes()
}

const flowPreviewPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jB9sAAAAASUVORK5CYII="

const approvalFlowPage = `<PageContents><Shapes>
<Shape ID="1" NameU="Start/End"><Text>提交申请</Text></Shape>
<Shape ID="2" NameU="Process"><Text>部门经理审批</Text></Shape>
<Shape ID="3" NameU="Terminator"><Text>归档</Text></Shape>
<Shape ID="9" NameU="Dynamic connector"/>
<Shape ID="10" NameU="Dynamic connector"/>
</Shapes><Connects>
<Connect FromSheet="9" FromCell="BeginX" ToSheet="1"/><Connect FromSheet="9" FromCell="EndX" ToSheet="2"/>
<Connect FromSheet="10" FromCell="BeginX" ToSheet="2"/><Connect FromSheet="10" FromCell="EndX" ToSheet="3"/>
</Connects></PageContents>`

func approvalFlowDocument(part string) (Document, ParsedWord) {
	parsed := ParsedWord{Version: "word-units-v1", Units: []WordUnit{
		{Type: "text", Block: 3, Position: 1, Role: "body", Text: "审批流程如下。"},
		{Type: "text", Block: 4, Role: "figure_caption", Text: "图 1 审批流程"},
	}, Figures: []WordFigure{{ID: 1, Block: 3, Kind: "visio", Part: part, Preview: "word/media/image1.png",
		Caption: "图 1 审批流程", CaptionBlock: 4, Section: []string{"第三章", "审批"}, Position: 2}}}
	return Document{ID: "doc", Library: "kb", Title: "采购制度", Word: &WordFile{Filename: "采购.docx"}}, parsed
}

func TestPrepareWordIndexesParsedVisioFigures(t *testing.T) {
	doc, parsed := approvalFlowDocument("word/embeddings/flow.vsdx")
	doc.Word.Content = wordPackage(t, map[string][]byte{"word/embeddings/flow.vsdx": embeddedVisio(t, approvalFlowPage)})
	document, units, err := Service{WordParser: fixtureWordParser{parsed}, Settings: wordSettings}.prepareWord(context.Background(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if figure := document.Word.Figures[0]; figure.Status != "structured" {
		t.Fatalf("figure: %+v", figure)
	}
	if flow := document.Word.Flows[0]; flow.Status != "parsed" || len(flow.Nodes) != 3 ||
		flow.Nodes[0].Description != "「提交申请」是起点，之后进入「部门经理审批」。" ||
		flow.Nodes[1].Description != "「部门经理审批」是处理步骤，在「提交申请」之后，之后进入「归档」。" ||
		flow.Nodes[2].Description != "「归档」是终点，在「部门经理审批」之后。" {
		t.Fatalf("flow descriptions: %+v", flow)
	}
	var flowUnit *WordUnit
	for i := range units.Units {
		switch {
		case units.Units[i].Role == "figure_caption":
			t.Fatal("the caption joins the figure instead of becoming a chunk of its own")
		case units.Units[i].Figure == 1:
			flowUnit = &units.Units[i]
		}
	}
	if flowUnit == nil || flowUnit.Type != "image" || flowUnit.Block != 3 || flowUnit.Caption != "图 1 审批流程" ||
		len(flowUnit.NodeSpans) != 3 || !strings.HasPrefix(flowUnit.Text, "概览：共 3 个节点。起点「提交申请」，终点「归档」。\n") {
		t.Fatalf("flow unit: %+v", flowUnit)
	}
	for _, warning := range document.Word.Warnings {
		if strings.Contains(warning, "流程图") {
			t.Fatalf("a structured figure raises no warning: %v", document.Word.Warnings)
		}
	}
	chunks, err := splitWord(document, "v", units, Settings{ChunkRunes: 800, WordChunkRunes: 512})
	if err != nil || len(chunks) != 2 {
		t.Fatalf("chunks: %d %v", len(chunks), err)
	}
	flow := chunks[1].Word
	if flow.Figure != 1 || flow.Type != "image" || flow.Section[len(flow.Section)-1] != "审批" ||
		!reflect.DeepEqual(flow.Nodes, []FlowNodeRef{{ID: "page1:1", Name: "提交申请"}, {ID: "page1:2", Name: "部门经理审批"}, {ID: "page1:3", Name: "归档"}}) ||
		!strings.HasSuffix(chunks[1].Section, " / 图 1 审批流程") || strings.Contains(chunks[0].Section, "图 1") {
		t.Fatalf("flow chunk: %+v", chunks[1])
	}
}

func TestPrepareWordFallsBackToVisionForUnreadableVisio(t *testing.T) {
	png, err := base64.StdEncoding.DecodeString(flowPreviewPNG)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"word/embeddings/oleObject1.bin", "word/embeddings/flow.vsdx"} {
		// Neither package yields a node with readable text: one is not Visio, the other has only unnamed shapes.
		page := `<PageContents><Shapes><Shape ID="1" NameU="Sheet.1"/><Shape ID="2" NameU="Sheet.2"/></Shapes></PageContents>`
		if part != "word/embeddings/flow.vsdx" {
			page = "not a Visio package"
		}
		doc, parsed := approvalFlowDocument(part)
		doc.Word.Content = wordPackage(t, map[string][]byte{part: embeddedVisio(t, page), "word/media/image1.png": png})

		document, units, err := Service{WordParser: fixtureWordParser{parsed}, Settings: wordSettings}.prepareWord(context.Background(), doc)
		if err != nil {
			t.Fatal(err)
		}
		want := "流程图 1：结构解析失败，未生成描述"
		if part != "word/embeddings/flow.vsdx" {
			want = "流程图 1：没有可读的 .vsdx 源部件，未生成描述"
		}
		if document.Word.Figures[0].Status != document.Word.Flows[0].Status || len(document.Word.Flows[0].Nodes) != 0 ||
			!slices.Contains(document.Word.Warnings, want) {
			t.Fatalf("without vision %s: %+v %v", part, document.Word.Figures[0], document.Word.Warnings)
		}
		caption := units.Units[1]
		if caption.Type != "image" || caption.Figure != 1 || caption.Text != "图 1 审批流程" {
			t.Fatalf("without vision the caption stays as the figure's only text: %+v", caption)
		}

		document, units, err = Service{WordParser: fixtureWordParser{parsed}, FigureDescriber: fixtureDescriber{}, Settings: wordSettings}.prepareWord(context.Background(), doc)
		if err != nil {
			t.Fatal(err)
		}
		if document.Word.Figures[0].Status != "fallback" ||
			!slices.Contains(document.Word.Warnings, "流程图 1：结构未解析，已改用视觉描述") {
			t.Fatalf("with vision %s: %+v %v", part, document.Word.Figures[0], document.Word.Warnings)
		}
		if len(units.Units) != 2 || units.Units[1].Figure != 1 || units.Units[1].Text != "流程图的视觉描述。\n概括。" {
			t.Fatalf("with vision the description replaces the caption: %+v", units.Units)
		}
	}
}

func TestWordChunksRecordTheFlowNodesTheyCarry(t *testing.T) {
	lines := []string{
		"概览：共 5 个节点。",
		"「提交申请」是起点，之后进入「部门经理审批」。",
		"「部门经理审批」是处理步骤，在「提交申请」之后，之后进入「金额判定」。",
		"「金额判定」是判定，在「部门经理审批」之后；\"是\"进入「归档」，\"否\"进入「退回」。",
		"「归档」是终点，在「金额判定」之后。",
		"「退回」是终点，在「金额判定」之后。",
	}
	unit := WordUnit{Type: "image", Text: strings.Join(lines, "\n"), Block: 7, Position: 1, Figure: 3,
		Caption: "图 3 审批流程", Section: []string{"第三章", "审批"}}
	position := 0
	for i, line := range lines {
		if i > 0 {
			unit.NodeSpans = append(unit.NodeSpans, FlowNodeSpan{ID: "page1:" + itoa(i), Name: line[3:strings.Index(line, "」")], Start: position, End: position + utf8.RuneCountInString(line)})
		}
		position += utf8.RuneCountInString(line) + 1
	}
	parsed := ParsedWord{Version: "word-units-v1", Units: []WordUnit{
		{Type: "text", Block: 6, Role: "body", Text: "审批流程如下。"}, unit,
	}}
	chunks, err := splitWord(Document{Title: "制度", ID: "doc", Library: "kb"}, "v", parsed, Settings{ChunkRunes: 90})
	if err != nil || len(chunks) != 3 {
		t.Fatalf("chunks: %d %v", len(chunks), err)
	}
	if chunks[0].Word.Figure != 0 || chunks[0].Word.Nodes != nil {
		t.Fatalf("text chunks carry no nodes: %+v", chunks[0].Word)
	}
	var bodies []string
	var names []string
	seen := map[string]bool{}
	for _, chunk := range chunks[1:] {
		if chunk.Word.Figure != 3 || chunk.Word.Type != "image" || !strings.HasSuffix(chunk.Section, "图 3 审批流程") || len(chunk.Word.Nodes) == 0 {
			t.Fatalf("flow chunk: %+v", chunk)
		}
		bodies = append(bodies, strings.TrimRight(chunk.Body, "\n"))
		for _, node := range chunk.Word.Nodes {
			if seen[node.ID] || !strings.Contains(chunk.Body, node.Name) {
				t.Fatalf("node %s is not carried by its chunk: %q", node.ID, chunk.Body)
			}
			seen[node.ID] = true
			names = append(names, node.Name)
		}
	}
	if strings.Join(bodies, "\n") != unit.Text || !reflect.DeepEqual(names, []string{"提交申请", "部门经理审批", "金额判定", "归档", "退回"}) {
		t.Fatalf("nodes %v must split the text without loss: %q", names, strings.Join(bodies, "\n"))
	}
}

func TestWordFlowSignatureOnlyMovesVisioDocuments(t *testing.T) {
	if wordFlowSignature(nil) != "" || wordFlowSignature(&WordFile{}) != "" ||
		wordFlowSignature(&WordFile{Figures: []WordFigure{{ID: 1, Kind: "image", Status: "described"}}}) != "" {
		t.Fatal("documents without Visio keep their version")
	}
	flow := func(description string) WordFlow {
		return WordFlow{Figure: 4, Status: "parsed", Nodes: []FlowNode{{ID: "page1:1", Name: "提交", Description: description}}}
	}
	first := wordFlowSignature(&WordFile{Flows: []WordFlow{flow("「提交」是起点。")}})
	if first == "" || first == wordFlowSignature(&WordFile{Flows: []WordFlow{flow("「提交」是处理的起点。")}}) ||
		first == wordFlowSignature(&WordFile{Flows: []WordFlow{flow("「提交」是起点。")}, Figures: []WordFigure{{ID: 4, Kind: "visio", Status: "fallback"}}}) {
		t.Fatal("a changed rendering or a vision fallback changes the signature")
	}
}
