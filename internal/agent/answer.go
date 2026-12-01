package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"superknowledge/internal/kb"
	"superknowledge/internal/model"
	"superknowledge/internal/run"
)

var refPattern = regexp.MustCompile(`<ref id="(chunk://[1-9][0-9]*)"/>`)
var anyRef = regexp.MustCompile(`(?i)<\s*/?\s*ref\b`)

func parseAnswer(text string, evidence map[string]kb.Chunk) ([]run.Citation, bool) {
	matches := refPattern.FindAllStringSubmatch(text, -1)
	var refs []run.Citation
	seen := map[string]bool{}
	for _, match := range matches {
		chunk, ok := evidence[match[1]]
		if !ok {
			return nil, false
		}
		if !seen[match[1]] {
			refs = append(refs, run.Citation{ID: run.ID(), Handle: match[1], Chunk: chunk})
			seen[match[1]] = true
		}
	}
	plain := strings.TrimSpace(refPattern.ReplaceAllString(text, ""))
	if plain == "" || anyRef.MatchString(plain) {
		return nil, false
	}
	if len(refs) == 0 {
		trim := strings.TrimRight(plain, "？?")
		clarification := trim != plain && utf8.RuneCountInString(trim) <= 150 && !strings.ContainsAny(trim, "。\n")
		return nil, clarification
	}
	return refs, true
}

func (s *execution) finishDraft(ctx context.Context, text, reason string, canRepair bool) (run.Outcome, error) {
	text = strings.TrimSpace(text)
	refs, ok := parseAnswer(text, s.tools.exposed)
	if ok {
		return s.outcome(text, refs, reason), nil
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
			if refs, ok := parseAnswer(strings.TrimSpace(reply.Text), s.tools.exposed); ok {
				return s.outcome(strings.TrimSpace(reply.Text), refs, "citation_repaired"), nil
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
