package kb

import (
	"container/heap"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// maxFlowNodes bounds how many node lines one diagram contributes to the index.
const maxFlowNodes = 500

// Very large diagrams keep short overview and lane lines instead of listing every node.
const (
	maxFlowLaneNodes  = 50
	maxFlowTerminals  = 5
	flowTruncatedNote = "（图中共有 %d 个可转写的节点，此处只转写前 %d 个。）"
)

// defaultShapeName matches Visio's automatic names for shapes that were never given one.
var defaultShapeName = regexp.MustCompile(`(?i)^sheet\.\d+$`)

// FlowNodeSpan locates one node line inside the figure text, in Unicode code points.
type FlowNodeSpan struct {
	ID    string
	Name  string
	Start int
	End   int
}

type flowLine struct {
	text   string
	nodeID string
	node   string
	refs   []FlowNodeRef
}

type flowEdgeInfo struct {
	target, name, condition string
	isDefault               bool
	legacy                  bool
}

// flowText collapses Visio text, which may carry line breaks, into one line.
func flowText(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// flowNodeName returns the text worth indexing, or "" when the node only has an ID or a default shape name.
func flowNodeName(node FlowNode) string {
	name := flowText(node.Name)
	if name == "" || name == node.ID || defaultShapeName.MatchString(name) {
		return ""
	}
	return name
}

func flowKind(kind string) string {
	switch kind {
	case "startEvent":
		return "起点"
	case "endEvent":
		return "终点"
	case "exclusiveGateway":
		return "判定"
	default:
		return "处理步骤"
	}
}

func flowPageTitle(page string) string {
	if digits := strings.TrimPrefix(page, "page"); digits != page && digits != "" && strings.Trim(digits, "0123456789") == "" {
		return "第 " + digits + " 页"
	}
	return page
}

// renderWordFlow writes a parsed flow as indexable lines and fills each node's Description.
// The spans point at the node lines inside the returned text. ok is false when no node has readable text.
func renderWordFlow(flow *WordFlow) (text string, spans []FlowNodeSpan, ok bool) {
	if flow.Status != "parsed" || len(flow.Nodes) == 0 {
		return "", nil, false
	}
	pages := map[string][]int{}
	var order []string
	for i, node := range flow.Nodes {
		page, _, _ := strings.Cut(node.ID, ":")
		if _, seen := pages[page]; !seen {
			order = append(order, page)
		}
		pages[page] = append(pages[page], i)
	}
	var lines []flowLine
	written, skipped := 0, 0
	for _, page := range order {
		block := renderFlowPage(flow, page, pages[page])
		if len(block) == 0 {
			continue
		}
		if written >= maxFlowNodes {
			// A diagram that reached the limit keeps the rest of its structure in flows only.
			skipped += countFlowLines(block)
			continue
		}
		if len(order) > 1 {
			lines = append(lines, flowLine{text: "【" + flowPageTitle(page) + "】"})
		}
		for _, line := range block {
			if line.nodeID != "" && written >= maxFlowNodes {
				skipped++
				continue
			}
			if line.nodeID != "" {
				written++
			}
			lines = append(lines, line)
		}
	}
	if skipped > 0 {
		lines = append(lines, flowLine{text: fmt.Sprintf(flowTruncatedNote, written+skipped, written)})
		flow.warn(fmt.Sprintf("可转写的节点超过 %d 个，只转写了前 %d 个", maxFlowNodes, written))
	}
	if written == 0 {
		return "", nil, false
	}
	var body strings.Builder
	position := 0
	for _, line := range lines {
		if position > 0 {
			body.WriteByte('\n')
			position++
		}
		body.WriteString(line.text)
		length := utf8.RuneCountInString(line.text)
		if line.nodeID != "" {
			spans = append(spans, FlowNodeSpan{ID: line.nodeID, Name: line.node, Start: position, End: position + length})
		}
		for _, ref := range line.refs {
			quoted := "「" + ref.Name + "」"
			if offset := strings.Index(line.text, quoted); offset >= 0 {
				start := position + utf8.RuneCountInString(line.text[:offset])
				spans = append(spans, FlowNodeSpan{ID: ref.ID, Name: ref.Name, Start: start,
					End: start + utf8.RuneCountInString(quoted)})
			}
		}
		position += length
	}
	return body.String(), spans, true
}

func countFlowLines(block []flowLine) int {
	count := 0
	for _, line := range block {
		if line.nodeID != "" {
			count++
		}
	}
	return count
}

type flowCandidate struct {
	rank, position, pending int
	id                      string
}

type flowHeap []flowCandidate

func (h flowHeap) Len() int { return len(h) }
func (h flowHeap) Less(a, b int) bool {
	if h[a].rank != h[b].rank {
		return h[a].rank < h[b].rank
	}
	return h[a].position < h[b].position
}
func (h flowHeap) Swap(a, b int) { h[a], h[b] = h[b], h[a] }
func (h *flowHeap) Push(x any)   { *h = append(*h, x.(flowCandidate)) }
func (h *flowHeap) Pop() any {
	old := *h
	last := old[len(old)-1]
	*h = old[:len(old)-1]
	return last
}

// renderFlowPage turns the nodes of one Visio page into an overview line, lane lines and node lines.
func renderFlowPage(flow *WordFlow, page string, indexes []int) []flowLine {
	var sequence []string
	position := map[string]int{}
	names := map[string]string{}
	for _, i := range indexes {
		if name := flowNodeName(flow.Nodes[i]); name != "" {
			position[flow.Nodes[i].ID] = i
			names[flow.Nodes[i].ID] = name
			sequence = append(sequence, flow.Nodes[i].ID)
		}
	}
	if len(sequence) == 0 {
		return nil
	}
	out := map[string][]flowEdgeInfo{}
	predNames := map[string][]string{}
	pending := map[string]int{}
	document := map[string]int{}
	for order, id := range sequence {
		document[id] = order
	}
	seenEdge := map[[2]string]bool{}
	for _, edge := range flow.Edges {
		if _, ok := names[edge.Source]; !ok {
			continue
		}
		target, ok := names[edge.Target]
		if !ok || edge.Source == edge.Target || seenEdge[[2]string{edge.Source, edge.Target}] {
			continue
		}
		seenEdge[[2]string{edge.Source, edge.Target}] = true
		out[edge.Source] = append(out[edge.Source], flowEdgeInfo{target: edge.Target, name: target,
			condition: strings.ReplaceAll(flowText(edge.Condition), "\"", "'"),
			isDefault: edge.IsDefault != nil && *edge.IsDefault, legacy: edge.Direction == "vsd_formula"})
		pending[edge.Target]++
		predNames[edge.Target] = append(predNames[edge.Target], names[edge.Source])
	}
	// Nodes come out once all their predecessors are written, so neighbouring steps share a chunk.
	// Start nodes go first. When every remaining node waits inside a loop, the one with the fewest
	// unwritten predecessors breaks the loop.
	rank := func(id string) int {
		switch {
		case pending[id] == 0 && flow.Nodes[position[id]].Type == "startEvent":
			return 0
		case pending[id] == 0:
			return 1
		default:
			return 1 + pending[id]
		}
	}
	queue := &flowHeap{}
	for _, id := range sequence {
		*queue = append(*queue, flowCandidate{rank: rank(id), position: document[id], pending: pending[id], id: id})
	}
	heap.Init(queue)
	emitted := map[string]bool{}
	var ordered []string
	for queue.Len() > 0 {
		candidate := heap.Pop(queue).(flowCandidate)
		if emitted[candidate.id] || candidate.pending != pending[candidate.id] {
			continue
		}
		emitted[candidate.id] = true
		ordered = append(ordered, candidate.id)
		for _, next := range out[candidate.id] {
			if !emitted[next.target] {
				pending[next.target]--
				heap.Push(queue, flowCandidate{rank: rank(next.target), position: document[next.target], pending: pending[next.target], id: next.target})
			}
		}
	}
	var lanes []string
	laneSeen := map[string]bool{}
	for _, lane := range flow.Lanes {
		if name := flowText(lane.Name); strings.HasPrefix(lane.ID, page+":") && name != "" && !laneSeen[name] {
			lanes, laneSeen[name] = append(lanes, name), true
		}
	}
	var starts, ends []string
	members := map[string][]string{}
	for _, id := range ordered {
		node := &flow.Nodes[position[id]]
		if lane := flowText(node.Lane); lane != "" {
			members[lane] = append(members[lane], names[id])
			if !laneSeen[lane] {
				lanes, laneSeen[lane] = append(lanes, lane), true
			}
		}
		switch node.Type {
		case "startEvent":
			starts = append(starts, names[id])
		case "endEvent":
			ends = append(ends, names[id])
		}
	}
	var used []string
	for _, lane := range lanes {
		if len(members[lane]) > 0 {
			used = append(used, lane)
		}
	}
	overview := fmt.Sprintf("概览：共 %d 个节点", len(sequence))
	if len(used) > 0 {
		overview += "，泳道：" + strings.Join(used, "、")
	}
	overview += "。"
	if term := flowTerminals("起点", starts); term != "" {
		overview += term
		if end := flowTerminals("终点", ends); end != "" {
			overview += "，" + end
		}
		overview += "。"
	} else if end := flowTerminals("终点", ends); end != "" {
		overview += end + "。"
	}
	lines := []flowLine{{text: overview}}
	for _, lane := range used {
		lines = append(lines, flowLine{text: flowLaneLine(lane, members[lane])})
	}
	for _, id := range ordered {
		node := &flow.Nodes[position[id]]
		line := flowNodeLine(*node, predNames[id], out[id])
		node.Description = line
		entry := flowLine{text: line, nodeID: id, node: names[id]}
		for _, next := range out[id] {
			if next.legacy {
				entry.refs = append(entry.refs, FlowNodeRef{ID: next.target, Name: next.name})
			}
		}
		lines = append(lines, entry)
	}
	return lines
}

func flowQuoteList(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = "「" + name + "」"
	}
	return strings.Join(quoted, "、")
}

func flowTerminals(label string, names []string) string {
	if len(names) == 0 {
		return ""
	}
	if len(names) > maxFlowTerminals {
		return fmt.Sprintf("%s共 %d 个：%s等", label, len(names), flowQuoteList(names[:maxFlowTerminals]))
	}
	return label + flowQuoteList(names)
}

func flowLaneLine(lane string, names []string) string {
	if len(names) > maxFlowLaneNodes {
		return fmt.Sprintf("泳道\"%s\"负责 %d 个节点：%s等", lane, len(names), strings.Join(names[:maxFlowLaneNodes], "、"))
	}
	return "泳道\"" + lane + "\"负责：" + strings.Join(names, "、") + "。"
}

// flowNodeLine writes one node as a sentence that makes sense without the rest of the diagram.
func flowNodeLine(node FlowNode, predecessors []string, successors []flowEdgeInfo) string {
	var line strings.Builder
	fmt.Fprintf(&line, "「%s」是%s", flowNodeName(node), flowKind(node.Type))
	if lane := flowText(node.Lane); lane != "" {
		fmt.Fprintf(&line, "（%s泳道）", lane)
	}
	if len(predecessors) > 0 {
		line.WriteString("，在" + flowQuoteList(predecessors) + "之后")
	}
	plain := true
	for _, next := range successors {
		if next.condition != "" || next.isDefault {
			plain = false
			break
		}
	}
	switch {
	case len(successors) == 0:
	case plain:
		names := make([]string, len(successors))
		for i, next := range successors {
			names[i] = next.name
		}
		line.WriteString("，之后进入" + flowQuoteList(names))
	default:
		phrases := make([]string, 0, len(successors))
		for _, next := range successors {
			switch {
			case next.condition != "":
				phrases = append(phrases, "\""+next.condition+"\"进入「"+next.name+"」")
			case next.isDefault:
				phrases = append(phrases, "默认进入「"+next.name+"」")
			default:
				phrases = append(phrases, "进入「"+next.name+"」")
			}
		}
		line.WriteString("；" + strings.Join(phrases, "，"))
	}
	line.WriteString("。")
	return line.String()
}
