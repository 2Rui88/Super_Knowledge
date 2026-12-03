package kb

import (
	"archive/zip"
	"bytes"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestWordChunkBoundariesAndSourceRanges(t *testing.T) {
	doc := Document{Title: "报告", ID: "doc", Library: "kb"}
	parsed := ParsedWord{Version: "word-units-v1", Units: []WordUnit{
		{Type: "heading", Block: 1, Text: "小节", Level: 1},
		{Type: "text", Block: 2, Position: 1, Role: "body", Text: "图前说明。"},
		{Type: "text", Block: 2, Position: 3, Role: "body", Text: "图后说明。"},
		{Type: "image", Block: 2, Position: 2, Figure: 1, Text: "图片显示 ERR_4012。"},
		{Type: "table_whole", Block: 3, Table: 1, Text: "华东：浙江 20 万元\n华东：江西 40 万元", Rows: [][2]int{{2, 2}, {4, 4}}, RowStart: 2, RowEnd: 4},
		{Type: "text", Block: 4, Role: "body", Text: strings.Repeat("下一段内容。", 9)},
	}}
	chunks, err := splitWord(doc, "v", parsed, Settings{ChunkRunes: 35, WordOverlapRunes: 7, WordIndexRunes: 38})
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) < 6 {
		t.Fatalf("chunks: %+v", chunks)
	}
	if chunks[0].Body != "图前说明。" || chunks[1].Word.Figure != 1 ||
		chunks[2].Body != "图后说明。" || !reflect.DeepEqual(chunks[3].Word.Rows, [][2]int{{2, 2}, {4, 4}}) {
		t.Fatalf("unexpected scope or row sequence: %+v", chunks)
	}
	markdown, _ := assembleWord(parsed)
	for _, chunk := range chunks {
		if utf8.RuneCountInString(doc.Title+"\n"+chunk.Body) > 38 {
			t.Fatalf("over budget: %q", chunk.Body)
		}
		var pieces []string
		for _, span := range chunk.Word.Sources {
			pieces = append(pieces, string(markdown[span.Start:span.End]))
		}
		if strings.Join(pieces, "\n") != chunk.Body {
			t.Fatalf("source mapping is wrong: %+v", chunk)
		}
	}
}

func TestVisioReadsEndpointRecordsFromEmbeddedSource(t *testing.T) {
	var drawing bytes.Buffer
	z := zip.NewWriter(&drawing)
	page, err := z.Create("visio/pages/page1.xml")
	if err != nil {
		t.Fatal(err)
	}
	const xmlPage = `<PageContents>
<Shapes><Shape ID="10" NameU="Swimlane"><Text>Sales</Text>
<Cell N="PinX" V="4"/><Cell N="PinY" V="2"/><Cell N="Width" V="4"/><Cell N="Height" V="2"/></Shape>
<Shape ID="1" NameU="Process"><Text>Submit</Text><Cell N="PinX" V="3"/><Cell N="PinY" V="2"/></Shape>
<Shape ID="2" NameU="Process"><Text>Approve</Text></Shape>
<Shape ID="9" NameU="Dynamic connector"><Text>yes</Text></Shape></Shapes>
<Connects><Connect FromSheet="9" FromCell="EndX" ToSheet="2"/>
<Connect FromSheet="9" FromCell="BeginX" ToSheet="1"/></Connects>
</PageContents>`
	if _, err := page.Write([]byte(xmlPage)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	var document bytes.Buffer
	z = zip.NewWriter(&document)
	embedded, err := z.Create("word/embeddings/flow.vsdx")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := embedded.Write(drawing.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	pkg, err := zip.NewReader(bytes.NewReader(document.Bytes()), int64(document.Len()))
	if err != nil {
		t.Fatal(err)
	}
	flow := extractWordFlow(pkg, WordFigure{ID: 1, Part: "word/embeddings/flow.vsdx", Kind: "visio"})
	if flow.Status != "parsed" || len(flow.Nodes) != 2 || len(flow.Edges) != 1 || len(flow.Lanes) != 1 || flow.Nodes[0].Lane != "Sales" ||
		flow.Edges[0].Source != "page1:1" || flow.Edges[0].Target != "page1:2" || flow.Edges[0].Direction != "xml" {
		t.Fatalf("flow: %+v", flow)
	}
	if legacy := extractWordFlow(pkg, WordFigure{ID: 2, Part: "word/embeddings/old.vsd", Preview: "word/media/old.png"}); legacy.Status != "unavailable" || len(legacy.Nodes) != 0 {
		t.Fatalf("legacy Visio: %+v", legacy)
	}
}
