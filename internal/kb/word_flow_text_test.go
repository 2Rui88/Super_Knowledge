package kb

import (
	"slices"
	"strings"
	"testing"
)

func flowFixture() *WordFlow {
	return &WordFlow{Figure: 3, Status: "parsed", Lanes: []FlowLane{{ID: "page1:10", Name: "销售", Order: 1}, {ID: "page1:11", Name: "财务", Order: 2}},
		Nodes: []FlowNode{
			{ID: "page1:1", Name: "提交申请", Type: "startEvent", Lane: "销售"},
			{ID: "page1:2", Name: "部门经理审批", Type: "task", Lane: "销售"},
			{ID: "page1:3", Name: "金额是否超过 5000", Type: "exclusiveGateway", Lane: "财务"},
			{ID: "page1:4", Name: "财务总监审批", Type: "task", Lane: "财务"},
			{ID: "page1:5", Name: "归档", Type: "endEvent", Lane: "财务"},
		},
		Edges: []FlowEdge{
			{Source: "page1:1", Target: "page1:2", Direction: "xml"},
			{Source: "page1:2", Target: "page1:3", Direction: "xml"},
			{Source: "page1:3", Target: "page1:4", Condition: "是", Direction: "xml"},
			{Source: "page1:3", Target: "page1:5", Condition: "否", Direction: "xml"},
			{Source: "page1:4", Target: "page1:5", Direction: "xml"},
		}}
}

func TestFlowTextWritesSelfContainedLines(t *testing.T) {
	flow := flowFixture()
	text, spans, ok := renderWordFlow(flow)
	want := strings.Join([]string{
		"概览：共 5 个节点，泳道：销售、财务。起点「提交申请」，终点「归档」。",
		"泳道\"销售\"负责：提交申请、部门经理审批。",
		"泳道\"财务\"负责：金额是否超过 5000、财务总监审批、归档。",
		"「提交申请」是起点（销售泳道），之后进入「部门经理审批」。",
		"「部门经理审批」是处理步骤（销售泳道），在「提交申请」之后，之后进入「金额是否超过 5000」。",
		"「金额是否超过 5000」是判定（财务泳道），在「部门经理审批」之后；\"是\"进入「财务总监审批」，\"否\"进入「归档」。",
		"「财务总监审批」是处理步骤（财务泳道），在「金额是否超过 5000」之后，之后进入「归档」。",
		"「归档」是终点（财务泳道），在「金额是否超过 5000」、「财务总监审批」之后。",
	}, "\n")
	if !ok || text != want {
		t.Fatalf("flow text:\n%s\n---\nok=%v", text, ok)
	}
	runes := []rune(text)
	if len(spans) != 5 {
		t.Fatalf("spans: %+v", spans)
	}
	for i, span := range spans {
		line := string(runes[span.Start:span.End])
		if line != flow.Nodes[i].Description || span.ID != flow.Nodes[i].ID || span.Name != flow.Nodes[i].Name {
			t.Fatalf("span %d does not match its node: %+v %q", i, span, line)
		}
	}
	if strings.Join([]string{string(runes[spans[0].Start:spans[0].End]), string(runes[spans[1].Start:spans[1].End])}, "\n") !=
		strings.Join(strings.Split(text, "\n")[3:5], "\n") {
		t.Fatal("node spans must cover whole lines")
	}
}

func TestFlowTextOrdersBranchesBeforeTheirMerge(t *testing.T) {
	node := func(id, name, kind string) FlowNode {
		return FlowNode{ID: "page1:" + id, Name: name, Type: kind}
	}
	yes, no := FlowEdge{Condition: "是", Direction: "xml"}, FlowEdge{Condition: "否", Direction: "xml"}
	yes.Source, no.Source = "page1:32", "page1:32"
	yes.Target, no.Target = "page1:41", "page1:51"
	flow := &WordFlow{Status: "parsed", Nodes: []FlowNode{
		node("30", "填写报修单", "startEvent"), node("10", "验收", "task"), node("20", "归档", "endEvent"),
		node("31", "后勤受理", "task"), node("32", "是否在保修期内", "exclusiveGateway"), node("41", "联系厂家维修", "task"),
		node("51", "自行安排维修", "task"), node("61", "费用是否超过 2000", "exclusiveGateway"), node("71", "主管审批", "task"),
	}, Edges: []FlowEdge{
		{Source: "page1:30", Target: "page1:31", Direction: "xml"},
		{Source: "page1:31", Target: "page1:32", Direction: "xml"},
		yes, no,
		{Source: "page1:41", Target: "page1:10", Direction: "xml"},
		{Source: "page1:51", Target: "page1:61", Direction: "xml"},
		{Source: "page1:61", Target: "page1:71", Condition: "是", Direction: "xml"},
		{Source: "page1:61", Target: "page1:10", Condition: "否", Direction: "xml"},
		{Source: "page1:71", Target: "page1:10", Direction: "xml"},
		{Source: "page1:10", Target: "page1:20", Direction: "xml"},
	}}
	text, spans, ok := renderWordFlow(flow)
	if !ok {
		t.Fatal("flow must render")
	}
	var order []string
	for _, span := range spans {
		order = append(order, span.Name)
	}
	want := []string{"填写报修单", "后勤受理", "是否在保修期内", "联系厂家维修", "自行安排维修", "费用是否超过 2000", "主管审批", "验收", "归档"}
	if !slices.Equal(order, want) {
		t.Fatalf("order: %v", order)
	}
	for _, line := range []string{
		"「验收」是处理步骤，在「联系厂家维修」、「费用是否超过 2000」、「主管审批」之后，之后进入「归档」。",
		"「归档」是终点，在「验收」之后。",
	} {
		if !strings.Contains(text, line) {
			t.Fatalf("missing %q in:\n%s", line, text)
		}
	}
	if !strings.HasPrefix(text, "概览：共 9 个节点。起点「填写报修单」，终点「归档」。\n") {
		t.Fatalf("overview: %q", strings.SplitN(text, "\n", 2)[0])
	}
}

func TestFlowTextHandlesLoopsUnnamedNodesAndPages(t *testing.T) {
	zero := false
	flow := &WordFlow{Status: "parsed", Nodes: []FlowNode{
		{ID: "page1:1", Name: "开始", Type: "startEvent"},
		{ID: "page1:2", Name: "提交", Type: "task"},
		{ID: "page1:3", Name: "审核", Type: "exclusiveGateway"},
		{ID: "page1:4", Name: "结束", Type: "endEvent"},
		{ID: "page1:5", Name: "page1:5", Type: "task"},
		{ID: "page1:6", Name: "Sheet.6", Type: "task"},
		{ID: "page2:1", Name: "第二页的步骤", Type: "task"},
	}, Edges: []FlowEdge{
		{Source: "page1:1", Target: "page1:2", Direction: "xml"},
		{Source: "page1:2", Target: "page1:3", Direction: "xml"},
		{Source: "page1:3", Target: "page1:2", Condition: "退回", Direction: "xml"},
		{Source: "page1:3", Target: "page1:4", IsDefault: &zero, Direction: "xml"},
		{Source: "page1:4", Target: "page1:5", Direction: "xml"},
		{Source: "page1:6", Target: "page1:2", Direction: "xml"},
	}}
	text, spans, ok := renderWordFlow(flow)
	if !ok {
		t.Fatal("flow must render")
	}
	for _, line := range []string{
		"「提交」是处理步骤，在「开始」、「审核」之后，之后进入「审核」。",
		"「审核」是判定，在「提交」之后；\"退回\"进入「提交」，进入「结束」。",
		"「结束」是终点，在「审核」之后。",
		"【第 2 页】",
		"概览：共 1 个节点。",
		"「第二页的步骤」是处理步骤。",
	} {
		if !strings.Contains(text, line) {
			t.Fatalf("missing %q in:\n%s", line, text)
		}
	}
	if strings.Contains(text, "page1:5") || strings.Contains(text, "Sheet.6") || len(spans) != 5 {
		t.Fatalf("unnamed nodes must stay out of the text: %d spans\n%s", len(spans), text)
	}
	if flow.Nodes[4].Description != "" || flow.Nodes[5].Description != "" || flow.Nodes[6].Description == "" {
		t.Fatalf("descriptions: %+v", flow.Nodes)
	}
	if !strings.HasPrefix(text, "【第 1 页】\n") {
		t.Fatalf("multi-page flows start with a page title: %q", strings.SplitN(text, "\n", 2)[0])
	}
}

func TestFlowTextSkipsUnparsedFlowsAndStopsAtTheLimit(t *testing.T) {
	if _, _, ok := renderWordFlow(&WordFlow{Status: "failed"}); ok {
		t.Fatal("failed flows must not render")
	}
	if _, _, ok := renderWordFlow(&WordFlow{Status: "parsed", Nodes: []FlowNode{{ID: "page1:1", Name: "page1:1", Type: "task"}}}); ok {
		t.Fatal("flows without readable node text must not render")
	}
	flow := &WordFlow{Status: "parsed"}
	for i := 1; i <= maxFlowNodes+1; i++ {
		flow.Nodes = append(flow.Nodes, FlowNode{ID: "page1:" + itoa(i), Name: "步骤" + itoa(i), Type: "task"})
		if i > 1 {
			flow.Edges = append(flow.Edges, FlowEdge{Source: "page1:" + itoa(i-1), Target: "page1:" + itoa(i), Direction: "xml"})
		}
	}
	text, spans, ok := renderWordFlow(flow)
	if !ok || len(spans) != maxFlowNodes || strings.Contains(text, "「步骤"+itoa(maxFlowNodes+1)+"」是") {
		t.Fatalf("limit: %d spans", len(spans))
	}
	if !strings.HasSuffix(text, "（图中共有 501 个可转写的节点，此处只转写前 500 个。）") || len(flow.Warnings) != 1 {
		t.Fatalf("truncation note: %q %v", text[len(text)-60:], flow.Warnings)
	}
	if flow.Nodes[maxFlowNodes].Description == "" {
		t.Fatal("every named node gets a description even beyond the text limit")
	}
}

func itoa(value int) string {
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}
