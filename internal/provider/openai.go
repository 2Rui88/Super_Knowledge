package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"sort"
	"strings"

	"superknowledge/internal/kb"
	"superknowledge/internal/model"
)

type Client struct {
	BaseURL        string
	APIKey         string
	ChatModel      string
	EmbeddingModel string
	ExtraBody      map[string]any
	HTTP           *http.Client
}

func (c Client) ID() string {
	return strings.TrimRight(c.BaseURL, "/") + "#" + c.EmbeddingModel
}

func (c Client) send(ctx context.Context, path string, data any) (*http.Response, error) {
	// Extra fields never replace the fields of the request itself.
	if request, ok := data.(map[string]any); ok && len(c.ExtraBody) > 0 {
		merged := make(map[string]any, len(request)+len(c.ExtraBody))
		maps.Copy(merged, request)
		for key, value := range c.ExtraBody {
			if _, exists := request[key]; !exists {
				merged[key] = value
			}
		}
		data = merged
	}
	body, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", model.ErrTemporary, err)
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return res, nil
	}
	defer res.Body.Close()
	var result struct {
		Error struct {
			Code    any
			Message string
		}
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&result)
	code := strings.ToLower(fmt.Sprint(result.Error.Code) + " " + result.Error.Message)
	switch {
	case strings.Contains(code, "context_length_exceeded"), strings.Contains(code, "maximum context length"):
		return nil, model.ErrContext
	case res.StatusCode == 429 || res.StatusCode >= 500:
		return nil, fmt.Errorf("%w: HTTP %d", model.ErrTemporary, res.StatusCode)
	default:
		return nil, fmt.Errorf("model provider returned HTTP %d", res.StatusCode)
	}
}

func (c Client) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	body := map[string]any{"model": c.EmbeddingModel, "input": texts, "dimensions": kb.Dimensions, "encoding_format": "float"}
	res, err := c.send(ctx, "/embeddings", body)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var reply struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&reply); err != nil {
		return nil, err
	}
	output := make([][]float32, len(texts))
	for _, record := range reply.Data {
		if record.Index < 0 || record.Index >= len(output) || output[record.Index] != nil {
			return nil, errors.New("invalid embedding response index")
		}
		output[record.Index] = record.Embedding
	}
	return output, nil
}

type streamChunk struct {
	Usage struct {
		Input  *int `json:"prompt_tokens"`
		Output *int `json:"completion_tokens"`
	} `json:"usage"`
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Finish string `json:"finish_reason"`
		Delta  struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int                `json:"index"`
				ID       string             `json:"id"`
				Type     string             `json:"type"`
				Function model.FunctionCall `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
}

func (c Client) Complete(ctx context.Context, req model.Request, emit func(string) error) (model.Response, error) {
	body := map[string]any{"model": c.ChatModel, "messages": req.Messages, "stream": true,
		"stream_options": map[string]bool{"include_usage": true}, "max_completion_tokens": req.MaxTokens}
	if len(req.Tools) > 0 {
		body["tools"], body["tool_choice"] = req.Tools, "auto"
	}
	res, err := c.send(ctx, "/chat/completions", body)
	if err != nil {
		return model.Response{}, err
	}
	defer res.Body.Close()
	return readStream(res.Body, emit)
}

func readStream(source io.Reader, emit func(string) error) (model.Response, error) {
	var result model.Response
	var text strings.Builder
	calls := map[int]model.ToolCall{}
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 4096), 4<<20)
	for scanner.Scan() {
		event, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		event = strings.TrimSpace(event)
		if event == "[DONE]" {
			break
		}
		var chunk streamChunk
		if err := json.Unmarshal([]byte(event), &chunk); err != nil {
			return result, fmt.Errorf("%w: invalid model stream event", model.ErrTemporary)
		}
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return result, fmt.Errorf("%w: model stream failed", model.ErrTemporary)
		}
		if chunk.Usage.Input != nil {
			result.Usage.Input = *chunk.Usage.Input
			result.InputUsageReported = true
		}
		if chunk.Usage.Output != nil {
			result.Usage.Output = *chunk.Usage.Output
			result.OutputUsageReported = true
		}
		for _, choice := range chunk.Choices {
			if choice.Finish != "" {
				result.Finish = choice.Finish
			}
			text.WriteString(choice.Delta.Content)
			if emit != nil && choice.Delta.Content != "" {
				if err := emit(choice.Delta.Content); err != nil {
					return result, err
				}
			}
			for _, delta := range choice.Delta.ToolCalls {
				call := calls[delta.Index]
				if delta.ID != "" {
					call.ID = delta.ID
				}
				if delta.Type != "" {
					call.Type = delta.Type
				}
				if delta.Function.Name != "" {
					call.Function.Name = delta.Function.Name
				}
				call.Function.Arguments += delta.Function.Arguments
				calls[delta.Index] = call
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return result, fmt.Errorf("%w: model stream interrupted", model.ErrTemporary)
	}
	if result.Finish == "" {
		return result, fmt.Errorf("%w: missing model completion", model.ErrTemporary)
	}
	indices := make([]int, 0, len(calls))
	for index := range calls {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	for _, index := range indices {
		result.Calls = append(result.Calls, calls[index])
	}
	result.Text = text.String()
	return result, nil
}
