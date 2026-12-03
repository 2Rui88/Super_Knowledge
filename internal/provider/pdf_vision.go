package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"superknowledge/internal/kb"
)

func (c Client) RecognizePDF(ctx context.Context, image []byte, kind string) (kb.PDFRecognition, error) {
	var out kb.PDFRecognition
	prompt := "逐字转录图中可见内容，保留标题、单位、注释和阅读顺序，表格输出 Markdown 或保留合并单元格的 HTML。不可辨认的字符标记为[不清晰]。只返回 JSON，text 为原文，caption 为简短图片说明。"
	if kind == "scan" {
		prompt += "这是扫描文档页，caption 留空。"
	}
	payload := map[string]any{"model": kb.PDFVisionModel, "messages": []any{
		map[string]any{"role": "system", "content": prompt}, map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]string{"url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(image)}}}}}, "response_format": map[string]string{"type": "json_object"}}
	resp, err := c.send(ctx, "/chat/completions", payload)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	var envelope struct {
		Choices []struct {
			Message struct{ Content string }
			Finish  string `json:"finish_reason"`
		}
	}
	if err = json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&envelope); err != nil {
		return out, err
	}
	if len(envelope.Choices) != 1 || envelope.Choices[0].Finish == "length" {
		return out, errors.New("incomplete PDF recognition")
	}
	var result struct {
		Text    *string `json:"text"`
		Caption string  `json:"caption"`
	}
	if err = json.Unmarshal([]byte(envelope.Choices[0].Message.Content), &result); err != nil {
		return out, err
	}
	if result.Text == nil {
		return out, errors.New("missing PDF transcription")
	}
	out.Text = *result.Text
	if kind != "scan" {
		out.Caption = result.Caption
	}
	return out, nil
}
