package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"superknowledge/internal/kb"
	"superknowledge/internal/langfuse"
	"superknowledge/internal/memory"
	"superknowledge/internal/model"
	"superknowledge/internal/run"
)

type Settings struct {
	MaxRounds        int           `yaml:"max_rounds"`
	ContextWindow    int           `yaml:"context_tokens"`
	MaxOutput        int           `yaml:"output_tokens"`
	ToolTimeout      time.Duration `yaml:"tool_timeout"`
	ToolOutputBudget int           `yaml:"tool_output_runes"`
}

type Knowledge interface {
	Libraries(context.Context, kb.Scope) ([]kb.Library, error)
	Search(context.Context, kb.Scope, kb.SearchArgs) (kb.SearchResult, error)
	ReadAround(context.Context, kb.Scope, string, int) ([]kb.Chunk, error)
	ReadDocument(context.Context, kb.Scope, kb.DocumentRef, kb.ReadArgs) ([]kb.Chunk, error)
}

type History interface {
	Load(context.Context, run.Key, int) (memory.Window, error)
}

type Recorder interface {
	Emit(context.Context, string, string, any) error
	RecordStep(context.Context, string, run.Step) error
}

type Engine struct {
	Chat      model.Chat
	ChatModel string
	Knowledge Knowledge
	History   History
	Recorder  Recorder
	Settings  Settings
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
	state := &execution{engine: e, run: r, tools: newTools(e.Knowledge, r.Scope, e.Settings.ToolOutputBudget),
		base:    model.Message{Role: "system", Content: strings.TrimSpace(systemPrompt)},
		current: model.Message{Role: "user", Content: string(input)}}
	initial := []model.Message{state.base, state.current}
	budget := max(0, state.inputLimit()-model.InputCost(initial, toolDefinitions)-16)
	state.window, err = e.History.Load(ctx, r.Key, budget)
	if err != nil {
		return run.Outcome{}, err
	}
	return state.loop(ctx)
}

func (s *execution) emit(ctx context.Context, kind string, data any) error {
	return s.engine.Recorder.Emit(ctx, s.run.ID, kind, data)
}

func (s *execution) loop(ctx context.Context) (run.Outcome, error) {
	seenIDs, seenQueries := map[string]bool{}, map[string]int{}
	lastReason := "round_limit"
	for round := 1; round <= s.engine.Settings.MaxRounds; round++ {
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
			toolCtx, toolSpan := langfuse.StartTool(ctx, call.Function.Name, round)
			toolCtx, cancel := context.WithTimeout(toolCtx, s.engine.Settings.ToolTimeout)
			result := s.tools.execute(toolCtx, call)
			cancel()
			langfuse.FinishTool(toolSpan, result.Status, len(result.Results))
			s.tools.lastStatus = result.Status
			data, err := json.Marshal(result)
			if err != nil {
				return s.outcome("", nil, "tool_result_error"), err
			}
			step := run.Step{Round: round, Position: position, Call: call, Result: data, TookMS: time.Since(start).Milliseconds()}
			if err := s.engine.Recorder.RecordStep(ctx, s.run.ID, step); err != nil {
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
	reply, err := s.call(ctx, "final", finalPrompt, nil, nil, s.engine.Settings.MaxRounds+1)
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
