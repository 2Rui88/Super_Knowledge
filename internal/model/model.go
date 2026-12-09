package model

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Tool struct {
	Type     string   `json:"type"`
	Function Function `json:"function"`
}

type Function struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type Usage struct {
	Input    int `json:"prompt_tokens"`
	Output   int `json:"completion_tokens"`
	Requests int `json:"requests,omitempty"`
}

func (u *Usage) Add(other Usage) {
	u.Input += other.Input
	u.Output += other.Output
	u.Requests++
}

type Request struct {
	Messages  []Message
	Tools     []Tool
	MaxTokens int
	Purpose   string
}

type Response struct {
	Text                string
	Calls               []ToolCall
	Finish              string
	Usage               Usage
	InputUsageReported  bool
	OutputUsageReported bool
}

type Chat interface {
	Complete(context.Context, Request, func(string) error) (Response, error)
}

var (
	ErrContext   = errors.New("model context window exceeded")
	ErrTemporary = errors.New("model temporarily unavailable")
)

func Tokens(text string) int {
	count, ascii := 0, 0
	for _, r := range text {
		if r < utf8.RuneSelf {
			ascii++
			continue
		}
		count += utf8.RuneLen(r) / 2
	}
	return count + (ascii+2)/3
}

func MessageCost(message Message) int {
	count := 6 + Tokens(message.Content) + Tokens(message.ToolCallID)
	for _, call := range message.ToolCalls {
		count += 8 + Tokens(call.ID) + Tokens(call.Function.Name) + Tokens(call.Function.Arguments)
	}
	return count
}

func InputCost(messages []Message, tools []Tool) int {
	count := 8
	for _, msg := range messages {
		count += MessageCost(msg)
	}
	if len(tools) != 0 {
		data, _ := json.Marshal(tools)
		count += Tokens(string(data))
	}
	return count
}

func Truncate(text string, budget int) string {
	if budget < 1 {
		return ""
	}
	if Tokens(text) <= budget {
		return text
	}
	runes := []rune(text)
	lo, hi := 0, len(runes)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if Tokens(string(runes[:mid])) <= budget {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return strings.TrimSpace(string(runes[:lo]))
}
