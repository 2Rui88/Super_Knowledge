package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"superknowledge/internal/kb"
	"superknowledge/internal/model"
	"superknowledge/internal/run"
)

// A citation may name the flow nodes its sentence relies on: <ref id="chunk://3" nodes="验收|归档"/>.
var refPattern = regexp.MustCompile(`<ref id="(chunk://[1-9][0-9]*)"(?: nodes="([^"]*)")?(?: edges="([^"]*)")?/>`)
var anyRef = regexp.MustCompile(`(?i)<\s*/?\s*ref\b`)

// maxCitedNodes bounds the node list one citation can carry.
const maxCitedNodes = 64

// parseAnswer checks the citations of a draft. It returns the answer with every marker rewritten to the
// plain form clients render; the cited nodes stay in the citation records only.
func parseAnswer(text string, evidence map[string]kb.Chunk) (string, []run.Citation, bool) {
	refs := []run.Citation{}
	handles := map[string]int{}
	unknown := false
	answer := refPattern.ReplaceAllStringFunc(text, func(marker string) string {
		match := refPattern.FindStringSubmatch(marker)
		chunk, ok := evidence[match[1]]
		if !ok {
			unknown = true
			return marker
		}
		index, seen := handles[match[1]]
		if !seen {
			index = len(refs)
			handles[match[1]] = index
			refs = append(refs, run.Citation{ID: run.ID(), Handle: match[1], Chunk: chunk})
		}
		// A chunk cited twice keeps one record with both node lists merged.
		for _, node := range citedNodes(match[2], chunk) {
			if !slices.Contains(refs[index].Nodes, node) {
				refs[index].Nodes = append(refs[index].Nodes, node)
			}
		}
		if chunk.Word != nil && match[3] != "" {
			for _, id := range strings.Split(match[3], "|") {
				id = strings.TrimSpace(id)
				if len(refs[index].Edges) < maxCitedNodes && !slices.Contains(refs[index].Edges, id) &&
					slices.ContainsFunc(chunk.Word.Edges, func(edge kb.FlowEdgeRef) bool { return edge.ID == id }) {
					refs[index].Edges = append(refs[index].Edges, id)
				}
			}
		}
		return "<ref id=\"" + match[1] + "\"/>"
	})
	// The answer keeps its well-formed markers, so leftovers are judged on the text without them.
	plain := strings.TrimSpace(refPattern.ReplaceAllString(text, ""))
	answer = strings.TrimSpace(answer)
	if unknown || plain == "" || anyRef.MatchString(plain) {
		return "", nil, false
	}
	if len(refs) == 0 {
		// A short question needs no citation; anything else without one is not an acceptable answer.
		trim := strings.TrimRight(plain, "？?")
		if trim != plain && utf8.RuneCountInString(trim) <= 150 && !strings.ContainsAny(trim, "。\n") {
			return answer, nil, true
		}
		return "", nil, false
	}
	return answer, refs, true
}

// citedNodes keeps the names that belong to the cited chunk. Unknown names are dropped instead of failing
// the citation: a wrong highlight must not take an otherwise valid reference away.
func citedNodes(raw string, chunk kb.Chunk) []string {
	if raw == "" || chunk.Word == nil {
		return nil
	}
	var nodes []string
	for _, name := range strings.Split(raw, "|") {
		name = strings.TrimSpace(name)
		if name == "" || slices.Contains(nodes, name) {
			continue
		}
		for _, node := range chunk.Word.Nodes {
			if node.Name == name {
				nodes = append(nodes, name)
				break
			}
		}
		if len(nodes) == maxCitedNodes {
			break
		}
	}
	return nodes
}

// plainRefs rewrites well-formed markers to the plain form, whatever nodes they name.
func plainRefs(text string) string {
	return refPattern.ReplaceAllStringFunc(text, func(marker string) string {
		return "<ref id=\"" + refPattern.FindStringSubmatch(marker)[1] + "\"/>"
	})
}

// citationStream keeps clients from seeing a half citation marker or its node list while an answer
// streams in. Complete markers come out in the plain form the answer is stored with.
type citationStream struct{ held strings.Builder }

func (c *citationStream) push(text string) string {
	c.held.WriteString(text)
	buffered := c.held.String()
	c.held.Reset()
	// Everything up to hold is shown now; the rest may still become a citation marker.
	hold := len(buffered)
	if at := strings.LastIndex(buffered, "<ref"); at >= 0 && !strings.Contains(buffered[at:], ">") {
		hold = at
	} else {
		for size := 1; size < len("<ref"); size++ {
			if strings.HasSuffix(buffered, "<ref"[:size]) {
				hold = len(buffered) - size
				break
			}
		}
	}
	c.held.WriteString(buffered[hold:])
	return plainRefs(buffered[:hold])
}

// rest releases a marker that never completed once the model is done.
func (c *citationStream) rest() string {
	text := c.held.String()
	c.held.Reset()
	return text
}

func (s *execution) finishDraft(ctx context.Context, text, reason string, canRepair bool) (run.Outcome, error) {
	text = strings.TrimSpace(text)
	answer, refs, ok := parseAnswer(text, s.tools.exposed)
	if ok {
		return s.outcome(answer, refs, reason), nil
	}
	if len(s.tools.exposed) > 0 && canRepair && ctx.Err() == nil {
		evidence := map[string]string{}
		for id, chunk := range s.tools.exposed {
			evidence[id] = chunk.Body
		}
		data, _ := json.Marshal(map[string]any{"draft": text, "available_evidence": evidence,
			"validation": "missing or invalid citation"})
		msg := model.Message{Role: "user", Content: string(data)}
		reply, err := s.call(ctx, "repair", repairPrompt, &msg, nil, s.engine.Settings.MaxRounds+1)
		if err == nil && len(reply.Calls) == 0 && natural(reply.Finish) {
			if answer, refs, ok := parseAnswer(strings.TrimSpace(reply.Text), s.tools.exposed); ok {
				return s.outcome(answer, refs, "citation_repaired"), nil
			}
		}
	}
	return s.fallbackOutcome(ctx, reason+"_limited_evidence")
}

func (s *execution) fallbackOutcome(ctx context.Context, reason string) (run.Outcome, error) {
	answer := s.tools.fallback()
	var refs []run.Citation
	for i := 1; i <= len(s.tools.handles) && len(refs) < 2; i++ {
		handle := fmt.Sprintf("chunk://%d", i)
		chunk, exists := s.tools.exposed[handle]
		if !exists {
			continue
		}
		extract := strings.NewReplacer("<", "＜", ">", "＞").Replace(model.Truncate(chunk.Body, 100))
		answer += fmt.Sprintf("\n\n资料摘录：%s <ref id=%q/>", extract, handle)
		refs = append(refs, run.Citation{ID: run.ID(), Handle: handle, Chunk: chunk})
	}
	if err := s.emit(ctx, "answer_reset", map[string]any{"reason": reason}); err != nil {
		return s.outcome("", nil, reason), err
	}
	return s.outcome(answer, refs, reason), nil
}

func (s *execution) outcome(answer string, refs []run.Citation, reason string) run.Outcome {
	history := append([]model.Message{{Role: "user", Content: s.run.Question}}, s.transcript...)
	history = append(history, model.Message{Role: "assistant", Content: answer})
	return run.Outcome{Status: "completed", Answer: answer, Reason: reason, Usage: s.usage, History: history, Citations: refs}
}
