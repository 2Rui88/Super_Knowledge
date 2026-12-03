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

func TestDescribeFigureUsesMultimodalJSONWithoutExternalAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" || r.Header.Get("Authorization") != "Bearer local-fixture" {
			t.Errorf("unexpected request: %s %v", r.URL.Path, r.Header)
		}
		var payload struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if payload.Model != "vision-fixture" || len(payload.Messages) != 2 ||
			!strings.Contains(string(payload.Messages[0].Content), "description") ||
			!strings.Contains(string(payload.Messages[1].Content), "data:image/png;base64,eA==") {
			t.Errorf("wrong multimodal payload: %+v", payload)
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"{\"description\":\"Shows ERR_4012.\",\"summary\":\"Timeout.\"}"}}]}`)
	}))
	defer server.Close()
	client := Client{BaseURL: server.URL, APIKey: "local-fixture", ChatModel: "vision-fixture", HTTP: server.Client()}
	got, err := client.DescribeFigure(context.Background(), kb.FigureInput{Content: []byte("x"), MediaType: "image/png"})
	if err != nil || got.Description != "Shows ERR_4012." || got.Summary != "Timeout." {
		t.Fatalf("description: %+v %v", got, err)
	}
}
