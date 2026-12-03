package provider

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"superknowledge/internal/kb"
)

//go:embed word_image.txt
var wordImagePrompt string

func (c Client) DescribeFigure(ctx context.Context, input kb.FigureInput) (kb.FigureDescription, error) {
	var output kb.FigureDescription
	data, err := json.Marshal(struct {
		Caption string   `json:"caption"`
		Section []string `json:"section_path"`
		Context string   `json:"context"`
	}{input.Caption, input.Section, input.Context})
	if err != nil {
		return output, err
	}
	payload := map[string]any{
		"model":           c.ChatModel,
		"response_format": map[string]string{"type": "json_object"},
		"messages": []any{
			map[string]any{"role": "system", "content": strings.TrimSpace(wordImagePrompt)},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": "请描述这张图片。文档上下文：" + string(data)},
				map[string]any{"type": "image_url", "image_url": map[string]string{
					"url": "data:" + input.MediaType + ";base64," + base64.StdEncoding.EncodeToString(input.Content),
				}},
			}},
		},
	}
	response, err := c.send(ctx, "/chat/completions", payload)
	if err != nil {
		return output, err
	}
	defer response.Body.Close()
	var envelope struct {
		Choices []struct{ Message struct{ Content string } }
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&envelope); err != nil {
		return output, err
	}
	if len(envelope.Choices) != 1 {
		return output, errors.New("invalid image description response")
	}
	decoder := json.NewDecoder(strings.NewReader(envelope.Choices[0].Message.Content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&output); err != nil {
		return output, err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return output, errors.New("expected one image description object")
	}
	return output, nil
}
