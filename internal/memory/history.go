package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"superknowledge/internal/model"
	"superknowledge/internal/run"

	"github.com/redis/go-redis/v9"
)

const (
	RecentCount      = 200
	HistoryTokens    = 64_000
	SummaryTokens    = 2_000
	SummaryInput     = 12_000
	SummaryThreshold = 20
)

type Store struct {
	SQL   run.Store
	Redis redis.UniversalClient
}

type Window struct {
	Summary  string
	Messages []model.Message
}

var writeWindow = redis.NewScript(`
local prior = tonumber(redis.call('GET', KEYS[2])) or 0
local newest = tonumber(ARGV[3])
if prior > newest then return 0 end
local tail = redis.call('LINDEX', KEYS[1], -1)
if ARGV[1] == 'append' then
  local ok, record = pcall(cjson.decode, tail or '{"sequence":0}')
  if ok and record.sequence == newest then return 0 end
  if not ok or record.sequence ~= tonumber(ARGV[2]) then
    redis.call('DEL', KEYS[1])
    redis.call('SET', KEYS[2], newest, 'EX', ARGV[4])
    return 0
  end
else
  redis.call('DEL', KEYS[1])
end
for i = 5, #ARGV do redis.call('RPUSH', KEYS[1], ARGV[i]) end
redis.call('LTRIM', KEYS[1], -200, -1)
redis.call('EXPIRE', KEYS[1], ARGV[4])
redis.call('SET', KEYS[2], newest, 'EX', ARGV[4])
return 1
`)

var writeSummary = redis.NewScript(`
local prior = redis.call('GET', KEYS[1])
if prior then
  local ok, record = pcall(cjson.decode, prior)
  if ok and tonumber(record.through) > tonumber(ARGV[1]) then return 0 end
end
redis.call('SET', KEYS[1], ARGV[2], 'EX', 3600)
return 1
`)

func cacheKey(key run.Key) string {
	data, _ := json.Marshal(key)
	digest := sha256.Sum256(data)
	return "sk:memory:{" + hex.EncodeToString(digest[:]) + "}"
}

func (s Store) CacheCommitted(ctx context.Context, key run.Key, records []run.Record) {
	s.cache(ctx, key, "append", records)
}

func (s Store) cache(ctx context.Context, key run.Key, mode string, records []run.Record) {
	if s.Redis == nil || len(records) == 0 {
		return
	}
	op, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	prefix := cacheKey(key)
	args := []any{mode, records[0].Sequence - 1, records[len(records)-1].Sequence, 7 * 86400}
	for _, record := range records {
		encoded, _ := json.Marshal(record)
		args = append(args, string(encoded))
	}
	_ = writeWindow.Run(op, s.Redis, []string{prefix + ":messages", prefix + ":revision"}, args...).Err()
}

func (s Store) recent(ctx context.Context, key run.Key) ([]run.Record, error) {
	head, err := s.SQL.Head(ctx, key)
	if err != nil || head == 0 {
		return nil, err
	}
	if s.Redis != nil {
		op, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
		rows, err := s.Redis.LRange(op, cacheKey(key)+":messages", 0, -1).Result()
		cancel()
		if err == nil && int64(len(rows)) == min(head, RecentCount) {
			data := make([]run.Record, len(rows))
			valid := true
			for i, raw := range rows {
				if json.Unmarshal([]byte(raw), &data[i]) != nil || data[i].Sequence != head-int64(len(rows)-1-i) {
					valid = false
					break
				}
			}
			if valid {
				return data, nil
			}
		}
	}
	data, err := s.SQL.Recent(ctx, key, RecentCount)
	if err == nil {
		s.cache(ctx, key, "replace", data)
	}
	return data, err
}

func (s Store) readSummary(ctx context.Context, key run.Key) (run.Summary, error) {
	var summary run.Summary
	if s.Redis != nil {
		op, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
		raw, err := s.Redis.Get(op, cacheKey(key)+":summary").Bytes()
		cancel()
		if err == nil && json.Unmarshal(raw, &summary) == nil {
			return summary, nil
		}
	}
	summary, err := s.SQL.Summary(ctx, key)
	if err == nil {
		s.cacheSummary(ctx, key, summary)
	}
	return summary, err
}

func (s Store) cacheSummary(ctx context.Context, key run.Key, summary run.Summary) {
	if s.Redis == nil || summary.Text == "" {
		return
	}
	op, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	encoded, _ := json.Marshal(summary)
	_ = writeSummary.Run(op, s.Redis, []string{cacheKey(key) + ":summary"}, summary.Through, string(encoded)).Err()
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
	budget = min(HistoryTokens, budget)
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
	reserve := min(SummaryTokens, budget/2)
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
	lock, err := s.SQL.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer lock.Rollback(ctx)
	var acquired bool
	if err := lock.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))", cacheKey(key)+":summary").Scan(&acquired); err != nil || !acquired {
		return false, err
	}
	prior, err := s.SQL.Summary(ctx, key)
	if err != nil {
		return false, err
	}
	head, err := s.SQL.Head(ctx, key)
	if err != nil || head-prior.Through < SummaryThreshold {
		return false, err
	}
	records, err := s.SQL.HistoryRange(ctx, key, prior.Through, head, RecentCount)
	if err != nil {
		return false, err
	}
	var transcript strings.Builder
	transcript.WriteString("上一版摘要：\n" + prior.Text + "\n\n增量消息：\n")
	remaining := SummaryInput - model.Tokens(transcript.String())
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
	reply, err := chat.Complete(ctx, model.Request{Purpose: "summary", MaxTokens: SummaryTokens,
		Messages: []model.Message{{Role: "system", Content: prompt}, {Role: "user", Content: transcript.String()}}}, nil)
	if err != nil || strings.TrimSpace(reply.Text) == "" {
		return false, err
	}
	next := run.Summary{Through: through, Text: model.Truncate(reply.Text, SummaryTokens)}
	changed, err := s.SQL.UpdateSummary(ctx, key, prior.Through, next)
	if changed && err == nil {
		s.cacheSummary(ctx, key, next)
	}
	return changed, err
}
