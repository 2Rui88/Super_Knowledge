package rediscache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"
	"superknowledge/internal/run"
)

type Cache struct {
	Client     redis.UniversalClient
	Timeout    time.Duration
	HistoryTTL time.Duration
	SummaryTTL time.Duration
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
for i = 6, #ARGV do redis.call('RPUSH', KEYS[1], ARGV[i]) end
redis.call('LTRIM', KEYS[1], -tonumber(ARGV[5]), -1)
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
redis.call('SET', KEYS[1], ARGV[2], 'EX', ARGV[3])
return 1
`)

func cacheKey(key run.Key) string {
	data, _ := json.Marshal(key)
	digest := sha256.Sum256(data)
	return "sk:memory:{" + hex.EncodeToString(digest[:]) + "}"
}

func (c Cache) LoadWindow(ctx context.Context, key run.Key) ([]run.Record, error) {
	op, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	rows, err := c.Client.LRange(op, cacheKey(key)+":messages", 0, -1).Result()
	if err != nil {
		return nil, err
	}
	data := make([]run.Record, len(rows))
	for i, row := range rows {
		if err := json.Unmarshal([]byte(row), &data[i]); err != nil {
			return nil, err
		}
	}
	return data, nil
}

func (c Cache) SaveWindow(ctx context.Context, key run.Key, records []run.Record, limit int, appendOnly bool) {
	if len(records) == 0 {
		return
	}
	op, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	prefix := cacheKey(key)
	mode := "replace"
	if appendOnly {
		mode = "append"
	}
	args := []any{mode, records[0].Sequence - 1, records[len(records)-1].Sequence, int64(c.HistoryTTL.Seconds()), limit}
	for _, record := range records {
		encoded, _ := json.Marshal(record)
		args = append(args, string(encoded))
	}
	_ = writeWindow.Run(op, c.Client, []string{prefix + ":messages", prefix + ":revision"}, args...).Err()
}

func (c Cache) LoadSummary(ctx context.Context, key run.Key) (run.Summary, error) {
	var summary run.Summary
	op, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	data, err := c.Client.Get(op, cacheKey(key)+":summary").Bytes()
	if err == nil {
		err = json.Unmarshal(data, &summary)
	}
	return summary, err
}

func (c Cache) SaveSummary(ctx context.Context, key run.Key, summary run.Summary) {
	if summary.Text == "" {
		return
	}
	op, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	encoded, _ := json.Marshal(summary)
	_ = writeSummary.Run(op, c.Client, []string{cacheKey(key) + ":summary"}, summary.Through, string(encoded), int64(c.SummaryTTL.Seconds())).Err()
}
