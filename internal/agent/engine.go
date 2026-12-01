package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"superknowledge/internal/kb"
	"superknowledge/internal/memory"
	"superknowledge/internal/model"
	"superknowledge/internal/run"
)

const (
	maxRounds      = 5
	DefaultContext = 128_000
	DefaultOutput  = 4_096
	toolTimeout    = 5 * time.Second
	RunTimeout     = 60 * time.Second
)

type Engine struct {
	Chat          model.Chat
	Knowledge     kb.Store
	Memory        memory.Store
	Store         run.Store
	ContextWindow int
	MaxOutput     int
}

type execution struct {
	engine     Engine
	run        run.Run
	tools      *toolState
	base       model.Message
	window     memory.Window
	current    model.Message
	transcript []model.Message
	note       string
	usage      model.Usage
}

func (e Engine) Execute(ctx context.Context, r run.Run) (run.Outcome, error) {
	libraries, err := e.Knowledge.Libraries(ctx, r.Scope)
	if err != nil {
		return run.Outcome{}, err
	}
	type source struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	allowed := make([]source, 0, len(libraries))
	for _, lib := range libraries {
		allowed = append(allowed, source{ID: "kb://" + lib.ID, Name: lib.Name})
	}
	input, err := json.Marshal(map[string]any{"question": r.Question, "runtime_context": map[string]any{
		"knowledge_bases": allowed, "document_filters": r.Scope.Documents, "tag_filters": r.Scope.Tags,
	}})
	if err != nil {
		return run.Outcome{}, err
	}
	state := &execution{engine: e, run: r, tools: newTools(e.Knowledge, r.Scope),
		base:    model.Message{Role: "system", Content: strings.TrimSpace(systemPrompt)},
		current: model.Message{Role: "user", Content: string(input)}}
	initial := []model.Message{state.base, state.current}
	budget := max(0, state.inputLimit()-model.InputCost(initial, toolDefinitions)-16)
	state.window, err = e.Memory.Load(ctx, r.Key, budget)
	if err != nil {
		return run.Outcome{}, err
	}
	return state.loop(ctx)
}

func (s *execution) emit(ctx context.Context, kind string, data any) error {
	return s.engine.Store.Emit(ctx, s.run.ID, kind, data)
}

func (s *execution) loop(ctx context.Context) (run.Outcome, error) {
	seenIDs, seenQueries := map[string]bool{}, map[string]int{}
	lastReason := "round_limit"
	for round := 1; round <= maxRounds; round++ {
		reply, err := s.call(ctx, "agent", "", nil, toolDefinitions, round)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, run.ErrTerminal) {
				return s.outcome("", nil, "stopped"), err
			}
			if round == 1 || !errors.Is(err, model.ErrContext) && !errors.Is(err, model.ErrTemporary) {
				return s.outcome("", nil, "model_error"), err
			}
			lastReason = "model_retry_exhausted"
			break
		}
		if len(reply.Calls) == 0 && natural(reply.Finish) && strings.TrimSpace(reply.Text) != "" {
			return s.finishDraft(ctx, reply.Text, "answered", true)
		}
		if len(reply.Calls) == 0 && reply.Finish == "length" {
			lastReason = "output_limit"
			break
		}
		if err := s.emit(ctx, "answer_reset", map[string]any{"round": round}); err != nil {
			return s.outcome("", nil, "stopped"), err
		}
		if !validBatch(reply, seenIDs) {
			if len(reply.Calls) == 0 && reply.Finish != "tool_calls" {
				lastReason = "unusable_reply"
				break
			}
			s.note = "工具请求不完整或 ID 重复。请提交完整、编号唯一的调用，或基于已有证据作答。"
			continue
		}
		s.note = ""
		s.transcript = append(s.transcript, model.Message{Role: "assistant", Content: reply.Text, ToolCalls: reply.Calls})
		for position, call := range reply.Calls {
			seenIDs[call.ID] = true
			if err := s.emit(ctx, "tool_started", map[string]any{"round": round, "tool": call.Function.Name, "tool_call_id": call.ID}); err != nil {
				return s.outcome("", nil, "stopped"), err
			}
			start := time.Now()
			before := len(s.tools.chunks)
			toolCtx, cancel := context.WithTimeout(ctx, toolTimeout)
			result := s.tools.execute(toolCtx, call)
			cancel()
			s.tools.lastStatus = result.Status
			data, err := json.Marshal(result)
			if err != nil {
				return s.outcome("", nil, "tool_result_error"), err
			}
			step := run.Step{Round: round, Position: position, Call: call, Result: data, TookMS: time.Since(start).Milliseconds()}
			if err := s.engine.Store.RecordStep(ctx, s.run.ID, step); err != nil {
				return s.outcome("", nil, "storage_error"), err
			}
			count := len(result.Results)
			if err := s.emit(ctx, "tool_result", map[string]any{"round": round, "tool": call.Function.Name, "tool_call_id": call.ID,
				"status": result.Status, "matches": count, "took_ms": step.TookMS}); err != nil {
				return s.outcome("", nil, "stopped"), err
			}
			s.transcript = append(s.transcript, model.Message{Role: "tool", ToolCallID: call.ID, Content: string(data)})
			hash := call.Function.Name + " " + strings.TrimSpace(call.Function.Arguments)
			seenQueries[hash]++
			if seenQueries[hash] >= 2 && before == len(s.tools.chunks) {
				s.note = "相同工具调用没有增加证据。请改变查询或根据已有证据作答。"
			}
		}
	}
	if ctx.Err() != nil {
		return s.outcome("", nil, "stopped"), ctx.Err()
	}
	reply, err := s.call(ctx, "final", finalPrompt, nil, nil, maxRounds+1)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, run.ErrTerminal) {
			return s.outcome("", nil, "stopped"), err
		}
		return s.fallbackOutcome(ctx, lastReason)
	}
	if len(reply.Calls) > 0 || !(natural(reply.Finish) || reply.Finish == "length") {
		return s.fallbackOutcome(ctx, lastReason)
	}
	return s.finishDraft(ctx, reply.Text, lastReason, false)
}

func natural(finish string) bool {
	return finish == "stop" || finish == "end_turn" || finish == "stop_sequence"
}

func validBatch(reply model.Response, seen map[string]bool) bool {
	if reply.Finish == "length" || len(reply.Calls) == 0 || len(reply.Calls) > 8 {
		return false
	}
	ids := map[string]bool{}
	for _, call := range reply.Calls {
		if call.Type != "function" || call.ID == "" || len(call.ID) > 256 || seen[call.ID] || ids[call.ID] || !json.Valid([]byte(call.Function.Arguments)) {
			return false
		}
		ids[call.ID] = true
	}
	return true
}

func (s *execution) inputLimit() int {
	contextWindow := s.engine.ContextWindow
	if contextWindow <= 0 {
		contextWindow = DefaultContext
	}
	return contextWindow - max(64, min(4096, contextWindow/12)) - s.outputLimit()
}

func (s *execution) outputLimit() int {
	output := s.engine.MaxOutput
	if output <= 0 {
		output = DefaultOutput
	}
	contextWindow := s.engine.ContextWindow
	if contextWindow <= 0 {
		contextWindow = DefaultContext
	}
	return max(1, min(output, contextWindow/3))
}

func (s *execution) request(purpose, instruction string, data *model.Message, tools []model.Tool, limit int) (model.Request, error) {
	base := s.base
	if instruction != "" {
		base.Content += "\n\n" + strings.TrimSpace(instruction)
	}
	if s.note != "" && purpose == "agent" {
		base.Content += "\n\n" + s.note
	}
	tail := slices.Clone(s.transcript)
	prefix := []model.Message{base}
	if s.window.Summary != "" {
		encoded, _ := json.Marshal(map[string]string{"same_session_summary": s.window.Summary})
		prefix = append(prefix, model.Message{Role: "user", Content: string(encoded)})
	}
	makeMessages := func(history []model.Message) []model.Message {
		msgs := append(slices.Clone(prefix), history...)
		msgs = append(msgs, s.current)
		msgs = append(msgs, tail...)
		if data != nil {
			msgs = append(msgs, *data)
		}
		return msgs
	}
	history := s.window.Messages
	for {
		msgs := makeMessages(history)
		cost := model.InputCost(msgs, tools)
		if cost <= limit {
			return model.Request{Messages: msgs, Tools: tools, MaxTokens: s.outputLimit(), Purpose: purpose}, nil
		}
		if len(history) > 0 {
			history = memory.Tail(history, max(0, model.InputCost(history, nil)-(cost-limit)-32))
			continue
		}
		if len(prefix) > 1 {
			prefix = prefix[:1]
			continue
		}
		shortened := false
		for i, msg := range tail {
			if msg.Role == "tool" && len(msg.Content) > 256 {
				tail[i].Content = "此工具结果正文已因窗口限制省略。需要时重新检索或补读。"
				shortened = true
				break
			}
		}
		if !shortened {
			return model.Request{}, model.ErrContext
		}
	}
}

func (s *execution) call(ctx context.Context, purpose, instruction string, data *model.Message, tools []model.Tool, round int) (model.Response, error) {
	limit := s.inputLimit()
	temporary, overflow, empty := false, false, false
	for {
		req, err := s.request(purpose, instruction, data, tools, limit)
		if err != nil {
			return model.Response{}, err
		}
		if err := s.emit(ctx, "model_round", map[string]any{"round": round, "purpose": purpose, "messages": len(req.Messages),
			"input_tokens_estimate": model.InputCost(req.Messages, tools)}); err != nil {
			return model.Response{}, err
		}
		var pending strings.Builder
		flush := func() error {
			if pending.Len() == 0 {
				return nil
			}
			text := pending.String()
			pending.Reset()
			return s.emit(ctx, "answer_delta", map[string]string{"text": text})
		}
		onDelta := func(text string) error {
			pending.WriteString(text)
			if pending.Len() >= 180 {
				return flush()
			}
			return nil
		}
		if purpose == "repair" {
			onDelta = nil
		}
		reply, err := s.engine.Chat.Complete(ctx, req, onDelta)
		s.tools.observe(req.Messages)
		usage := reply.Usage
		if usage.Input == 0 {
			usage.Input = model.InputCost(req.Messages, tools)
		}
		if usage.Output == 0 {
			usage.Output = model.Tokens(reply.Text)
			for _, call := range reply.Calls {
				usage.Output += model.Tokens(call.Function.Arguments)
			}
		}
		s.usage.Add(usage)
		if err == nil {
			err = flush()
		}
		if purpose != "agent" {
			return reply, err
		}
		switch {
		case errors.Is(err, model.ErrContext) && !overflow:
			overflow = true
			limit = limit * 3 / 4
		case errors.Is(err, model.ErrTemporary) && !temporary:
			temporary = true
		case err == nil && natural(reply.Finish) && len(reply.Calls) == 0 && strings.TrimSpace(reply.Text) == "" && !empty:
			empty = true
		default:
			return reply, err
		}
		if resetErr := s.emit(ctx, "answer_reset", map[string]any{"round": round}); resetErr != nil {
			return reply, resetErr
		}
	}
}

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
		reply, err := s.call(ctx, "repair", repairPrompt, &msg, nil, maxRounds+1)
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
