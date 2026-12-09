package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"superknowledge/internal/langfuse"
	"superknowledge/internal/memory"
	"superknowledge/internal/model"
)

func (s *execution) inputLimit() int {
	contextWindow := s.engine.Settings.ContextWindow
	return contextWindow - max(64, min(4096, contextWindow/12)) - s.outputLimit()
}

func (s *execution) outputLimit() int {
	output := s.engine.Settings.MaxOutput
	contextWindow := s.engine.Settings.ContextWindow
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
	for attempt := 1; ; attempt++ {
		req, err := s.request(purpose, instruction, data, tools, limit)
		if err != nil {
			return model.Response{}, err
		}
		if err := s.emit(ctx, "model_round", map[string]any{"round": round, "purpose": purpose, "messages": len(req.Messages),
			"input_tokens_estimate": model.InputCost(req.Messages, tools)}); err != nil {
			return model.Response{}, err
		}
		var pending strings.Builder
		var stream citationStream
		flush := func() error {
			if pending.Len() == 0 {
				return nil
			}
			text := stream.push(pending.String())
			pending.Reset()
			if text == "" {
				return nil
			}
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
		callCtx, span := langfuse.StartGeneration(ctx, s.engine.ChatModel, purpose, round, attempt)
		if span.IsRecording() {
			emit := onDelta
			firstText := true
			onDelta = func(text string) error {
				if firstText && text != "" {
					firstText = false
					span.SetAttributes(attribute.String("langfuse.observation.completion_start_time",
						time.Now().UTC().Format(time.RFC3339Nano)))
				}
				if emit != nil {
					return emit(text)
				}
				return nil
			}
		}
		reply, err := s.engine.Chat.Complete(callCtx, req, onDelta)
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
		langfuse.FinishGeneration(span, reply, usage, err)
		s.tools.observe(req.Messages)
		s.usage.Add(usage)
		if err == nil {
			err = flush()
			if err == nil {
				if text := stream.rest(); text != "" {
					err = s.emit(ctx, "answer_delta", map[string]string{"text": text})
				}
			}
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
