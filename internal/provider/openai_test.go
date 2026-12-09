package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"superknowledge/internal/kb"
)

func TestReadStreamCombinesPartsAndUsage(t *testing.T) {
	data := `data: {"choices":[{"delta":{"content":"查","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"search_knowledge","arguments":"{\"query\":"}}]}}]}

data: {"choices":[{"delta":{"content":"阅","tool_calls":[{"index":0,"function":{"arguments":"\"报销\"}"}}]},"finish_reason":"tool_calls"}]}

data: {"choices":[],"usage":{"prompt_tokens":80,"completion_tokens":12}}

data: [DONE]
`
	var text strings.Builder
	reply, err := readStream(strings.NewReader(data), func(delta string) error { text.WriteString(delta); return nil })
	if err != nil || len(reply.Calls) != 1 || reply.Calls[0].Function.Arguments != `{"query":"报销"}` ||
		reply.Calls[0].ID != "call_1" || reply.Usage.Input != 80 || !reply.InputUsageReported ||
		reply.Usage.Output != 12 || !reply.OutputUsageReported || reply.Text != "查阅" || text.String() != reply.Text {
		t.Fatalf("unexpected stream: %+v %v", reply, err)
	}
}

func TestReadStreamDistinguishesMissingUsageFromReportedZero(t *testing.T) {
	const data = `data: {"choices":[{"finish_reason":"stop"}]}
data: {"usage": null}
data: {"usage": {"completion_tokens":0}}
data: [DONE]
`
	reply, err := readStream(strings.NewReader(data), nil)
	if err != nil || reply.InputUsageReported || !reply.OutputUsageReported || reply.Usage.Output != 0 {
		t.Fatalf("unexpected usage: %+v %v", reply, err)
	}
}

func TestEmbedMergesExtraBodyWithoutReplacingRequestFields(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if payload["model"] != "embedding-fixture" || payload["enable_thinking"] != false || payload["dimensions"] != float64(kb.Dimensions) {
			t.Errorf("unexpected payload: %+v", payload)
		}
		_, _ = io.WriteString(w, `{"data":[{"index":0,"embedding":[0.5,0.25]}]}`)
	}))
	defer server.Close()
	client := Client{BaseURL: server.URL, EmbeddingModel: "embedding-fixture", HTTP: server.Client(),
		ExtraBody: map[string]any{"enable_thinking": false, "model": "ignored"}}
	if _, err := client.Embed(context.Background(), []string{"报销"}); err != nil {
		t.Fatal(err)
	}
}
