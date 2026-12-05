package agent

import (
	"reflect"
	"testing"

	"superknowledge/internal/kb"
)

func citationEvidence() map[string]kb.Chunk {
	return map[string]kb.Chunk{
		"chunk://1": {ID: "flow", Body: "「验收」是处理步骤。", Word: &kb.WordChunkMeta{Type: "image", Figure: 3,
			Nodes: []kb.FlowNodeRef{{ID: "page1:8", Name: "验收"}, {ID: "page1:9", Name: "归档"}}}},
		"chunk://2": {ID: "text", Body: "正文。"},
	}
}

func TestParseAnswerKeepsCitedNodesOutOfTheText(t *testing.T) {
	answer, refs, ok := parseAnswer(
		`由后勤验收 <ref id="chunk://1" nodes="验收|归档"/>；归档在验收之后 <ref id="chunk://1" nodes=" 归档 | 不存在的 "/>；另见 <ref id="chunk://2" nodes="验收"/>。`,
		citationEvidence())
	if !ok || answer != "由后勤验收 <ref id=\"chunk://1\"/>；归档在验收之后 <ref id=\"chunk://1\"/>；另见 <ref id=\"chunk://2\"/>。" {
		t.Fatalf("answer %q ok=%v", answer, ok)
	}
	if len(refs) != 2 || refs[0].Handle != "chunk://1" || refs[0].Chunk.ID != "flow" ||
		!reflect.DeepEqual(refs[0].Nodes, []string{"验收", "归档"}) || refs[1].Handle != "chunk://2" || refs[1].Nodes != nil {
		t.Fatalf("refs: %+v", refs)
	}
}

func TestParseAnswerStoresOnlyEdgesFromTheCitedChunk(t *testing.T) {
	evidence := citationEvidence()
	evidence["chunk://1"].Word.Edges = []kb.FlowEdgeRef{{ID: "page1:10"}, {ID: "page1:11"}}
	answer, refs, ok := parseAnswer(
		`结论 <ref id="chunk://1" nodes="验收" edges="page1:10|unknown"/>，另见 <ref id="chunk://1" edges="page1:10|page1:11"/>。`,
		evidence)
	if !ok || answer != "结论 <ref id=\"chunk://1\"/>，另见 <ref id=\"chunk://1\"/>。" ||
		len(refs) != 1 || !reflect.DeepEqual(refs[0].Edges, []string{"page1:10", "page1:11"}) {
		t.Fatalf("answer %q refs=%+v ok=%v", answer, refs, ok)
	}
}

func TestParseAnswerDropsUnknownNodesWithoutFailingTheCitation(t *testing.T) {
	answer, refs, ok := parseAnswer(`结论 <ref id="chunk://1" nodes="提交申请|归档"/>。`, citationEvidence())
	if !ok || !reflect.DeepEqual(refs[0].Nodes, []string{"归档"}) || answer != "结论 <ref id=\"chunk://1\"/>。" {
		t.Fatalf("unknown names are dropped one by one: %q %+v", answer, refs)
	}
	if _, refs, ok := parseAnswer(`结论 <ref id="chunk://1" nodes="提交申请"/>。`, citationEvidence()); !ok || refs[0].Nodes != nil {
		t.Fatalf("a citation whose names are all unknown stays valid without nodes: %+v %v", refs, ok)
	}
	if _, refs, ok := parseAnswer(`结论 <ref id="chunk://2" nodes="验收"/>。`, citationEvidence()); !ok || refs[0].Nodes != nil {
		t.Fatalf("nodes on a chunk without flow nodes are ignored: %+v %v", refs, ok)
	}
	many := ""
	for i := 0; i <= maxCitedNodes; i++ {
		many += "验收|归档|"
	}
	if _, refs, ok := parseAnswer(`结论 <ref id="chunk://1" nodes="`+many+`"/>。`, citationEvidence()); !ok || len(refs[0].Nodes) != 2 {
		t.Fatalf("duplicate names collapse: %+v", refs)
	}
}

func TestCitationStreamHidesHalfMarkersAndNodeLists(t *testing.T) {
	var stream citationStream
	if got := stream.push(`结论 <ref id="chunk://1" nod`); got != "结论 " {
		t.Fatalf("a half marker is held back: %q", got)
	}
	if got := stream.push(`es="验收"/>。另见 <ref id="chunk://1"/> 和 <re`); got != `<ref id="chunk://1"/>。另见 <ref id="chunk://1"/> 和 ` {
		t.Fatalf("complete markers come out in the plain form: %q", got)
	}
	if got := stream.push(`f id="chunk://2"`); got != "" {
		t.Fatalf("nothing is shown while a marker is still arriving: %q", got)
	}
	if got := stream.rest(); got != `<ref id="chunk://2"` {
		t.Fatalf("a marker that never completed is released at the end: %q", got)
	}
	if got := stream.push("没有标记的普通文本。"); got != "没有标记的普通文本。" {
		t.Fatalf("plain text passes through: %q", got)
	}
	if got := stream.push("结论 x<"); got != "结论 x" {
		t.Fatalf("a trailing bracket may start a marker and is held: %q", got)
	}
	if got := stream.push(" y。另见 <r"); got != "< y。另见 " {
		t.Fatalf("the bracket is released once it is no marker: %q", got)
	}
	if got := stream.push(`ef id="chunk://2"/`); got != "" {
		t.Fatalf("nothing is shown while a marker is still arriving: %q", got)
	}
	if got := stream.push(">。"); got != `<ref id="chunk://2"/>。` || stream.rest() != "" {
		t.Fatalf("the closed marker arrives in one piece: %q", got)
	}
}

func TestParseAnswerStillRejectsBrokenCitations(t *testing.T) {
	for _, draft := range []string{
		`结论 <ref id="chunk://9"/>。`,
		`结论 <ref id="chunk://1" nodes='验收'/>。`,
		`<ref id="chunk://1" nodes="验收"/>`,
		`   `,
	} {
		if answer, _, ok := parseAnswer(draft, citationEvidence()); ok || answer != "" {
			t.Fatalf("draft %q must be rejected: %q %v", draft, answer, ok)
		}
	}
	if answer, refs, ok := parseAnswer("您想问的是采购审批还是报销审批？", citationEvidence()); !ok || len(refs) != 0 ||
		answer != "您想问的是采购审批还是报销审批？" {
		t.Fatalf("a short clarification needs no citation: %q %v", answer, ok)
	}
	if _, _, ok := parseAnswer("采购需要先提交申请。", citationEvidence()); ok {
		t.Fatal("a statement without any citation is not an acceptable answer")
	}
	if _, _, ok := parseAnswer("采购需要先提交申请。 <ref id=\"chunk://1\"/>", citationEvidence()); !ok {
		t.Fatal("plain citations keep working")
	}
}
