package memory

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"superknowledge/internal/model"
	"superknowledge/internal/run"
)

type Settings struct {
	RecentCount      int `yaml:"recent_count"`
	HistoryTokens    int `yaml:"history_tokens"`
	SummaryTokens    int `yaml:"summary_tokens"`
	SummaryInput     int `yaml:"summary_input_tokens"`
	SummaryThreshold int `yaml:"summary_threshold"`
}

type History interface {
	Head(context.Context, run.Key) (int64, error)
	Recent(context.Context, run.Key, int) ([]run.Record, error)
	HistoryRange(context.Context, run.Key, int64, int64, int) ([]run.Record, error)
	Summary(context.Context, run.Key) (run.Summary, error)
	LockSummary(context.Context, run.Key) (release func(), acquired bool, err error)
	UpdateSummary(context.Context, run.Key, int64, run.Summary) (bool, error)
}

type Cache interface {
	LoadWindow(context.Context, run.Key) ([]run.Record, error)
	SaveWindow(context.Context, run.Key, []run.Record, int, bool)
	LoadSummary(context.Context, run.Key) (run.Summary, error)
	SaveSummary(context.Context, run.Key, run.Summary)
}

type Store struct {
	History  History
	Cache    Cache
	Settings Settings
}

type Window struct {
	Summary  string
	Messages []model.Message
}

func (s Store) CacheCommitted(ctx context.Context, key run.Key, records []run.Record) {
	if s.Cache != nil && len(records) > 0 {
		s.Cache.SaveWindow(ctx, key, records, s.Settings.RecentCount, true)
	}
}

func (s Store) recent(ctx context.Context, key run.Key) ([]run.Record, error) {
	head, err := s.History.Head(ctx, key)
	if err != nil || head == 0 {
		return nil, err
	}
	if s.Cache != nil {
		records, err := s.Cache.LoadWindow(ctx, key)
		if err == nil && continuous(records, head, s.Settings.RecentCount) {
			return records, nil
		}
	}
	records, err := s.History.Recent(ctx, key, s.Settings.RecentCount)
	if s.Cache != nil && err == nil && len(records) > 0 {
		s.Cache.SaveWindow(ctx, key, records, s.Settings.RecentCount, false)
	}
	return records, err
}

func continuous(records []run.Record, head int64, limit int) bool {
	if int64(len(records)) != min(head, int64(limit)) {
		return false
	}
	for i, record := range records {
		if record.Sequence != head-int64(len(records)-1-i) || record.Message.Role == "" {
			return false
		}
	}
	return true
}

func (s Store) readSummary(ctx context.Context, key run.Key) (run.Summary, error) {
	if s.Cache != nil {
		if cached, err := s.Cache.LoadSummary(ctx, key); err == nil && cached.Text != "" {
			return cached, nil
		}
	}
	summary, err := s.History.Summary(ctx, key)
	if s.Cache != nil && err == nil && summary.Text != "" {
		s.Cache.SaveSummary(ctx, key, summary)
	}
	return summary, err
}

var oldReferences = regexp.MustCompile(`<ref\b[^>]*>`)

func replay(msg model.Message) model.Message {
	if msg.Role == "tool" {
		msg.Content = "历史工具记录。需要查证时，请从本轮授权资料中重新检索。"
	} else if msg.Role == "assistant" {
		msg.Content = oldReferences.ReplaceAllString(msg.Content, "")
	}
	return msg
}

func (s Store) Load(ctx context.Context, key run.Key, budget int) (Window, error) {
	budget = min(s.Settings.HistoryTokens, budget)
	if budget < 1 {
		return Window{}, nil
	}
	records, err := s.recent(ctx, key)
	if err != nil {
		return Window{}, err
	}
	var messages []model.Message
	for _, record := range records {
		messages = append(messages, replay(record.Message))
	}
	return s.fit(ctx, key, messages, budget), nil
}

func (s Store) fit(ctx context.Context, key run.Key, messages []model.Message, budget int) Window {
	messages = Align(messages)
	if model.InputCost(messages, nil) <= budget {
		return Window{Messages: messages}
	}
	reserve := min(s.Settings.SummaryTokens, budget/2)
	messages = Tail(messages, budget-reserve)
	summary, err := s.readSummary(ctx, key)
	if err != nil || summary.Text == "" {
		return Window{Messages: messages}
	}
	return Window{Summary: model.Truncate(summary.Text, reserve), Messages: messages}
}

func Tail(messages []model.Message, budget int) []model.Message {
	start := len(messages)
	for start > 0 {
		size := model.MessageCost(messages[start-1])
		if size > budget {
			break
		}
		budget -= size
		start--
	}
	return Align(messages[start:])
}

// Align omits incomplete tool batches, including any unmatched results.
func Align(messages []model.Message) []model.Message {
	var result []model.Message
	seenUser := false
	for i := 0; i < len(messages); i++ {
		msg := messages[i]
		if msg.Role == "user" {
			seenUser = true
		}
		if !seenUser || msg.Role == "tool" {
			continue
		}
		if len(msg.ToolCalls) == 0 {
			result = append(result, msg)
			continue
		}
		pending := map[string]bool{}
		for _, call := range msg.ToolCalls {
			pending[call.ID] = true
		}
		end := i + 1
		for end < len(messages) && messages[end].Role == "tool" && pending[messages[end].ToolCallID] {
			delete(pending, messages[end].ToolCallID)
			end++
		}
		if len(pending) == 0 {
			result = append(result, messages[i:end]...)
		} else if strings.TrimSpace(msg.Content) != "" {
			msg.ToolCalls = nil
			result = append(result, msg)
		}
		i = end - 1
	}
	return result
}

func (s Store) Refresh(ctx context.Context, key run.Key, chat model.Chat, prompt string) (bool, error) {
	release, acquired, err := s.History.LockSummary(ctx, key)
	if err != nil || !acquired {
		return false, err
	}
	defer release()

	prior, err := s.History.Summary(ctx, key)
	if err != nil {
		return false, err
	}
	head, err := s.History.Head(ctx, key)
	if err != nil || head-prior.Through < int64(s.Settings.SummaryThreshold) {
		return false, err
	}
	records, err := s.History.HistoryRange(ctx, key, prior.Through, head, s.Settings.RecentCount)
	if err != nil {
		return false, err
	}
	var transcript strings.Builder
	transcript.WriteString("上一版摘要：\n" + prior.Text + "\n\n增量消息：\n")
	remaining := s.Settings.SummaryInput - model.Tokens(transcript.String())
	through := prior.Through
	for _, record := range records {
		msg := replay(record.Message)
		line := fmt.Sprintf("%s: %s\n", msg.Role, msg.Content)
		cost := model.Tokens(line)
		if cost > remaining && through > prior.Through {
			break
		}
		transcript.WriteString(model.Truncate(line, remaining))
		transcript.WriteByte('\n')
		through = record.Sequence
		remaining -= cost
		if remaining <= 0 {
			break
		}
	}
	if through == prior.Through {
		return false, nil
	}
	reply, err := chat.Complete(ctx, model.Request{Purpose: "summary", MaxTokens: s.Settings.SummaryTokens,
		Messages: []model.Message{{Role: "system", Content: prompt}, {Role: "user", Content: transcript.String()}}}, nil)
	if err != nil || strings.TrimSpace(reply.Text) == "" {
		return false, err
	}
	next := run.Summary{Through: through, Text: model.Truncate(reply.Text, s.Settings.SummaryTokens)}
	changed, err := s.History.UpdateSummary(ctx, key, prior.Through, next)
	if changed && err == nil {
		if s.Cache != nil {
			s.Cache.SaveSummary(ctx, key, next)
		}
	}
	return changed, err
}
