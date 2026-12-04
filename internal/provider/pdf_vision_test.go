package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type pdfTransport func(*http.Request) (*http.Response, error)

func (f pdfTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestPDFVisionRequestOffline(t *testing.T) {
	c := Client{BaseURL: "http://unused.invalid", ChatModel: "configured-vision", HTTP: &http.Client{Transport: pdfTransport(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Model    string
			Messages []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Model != "configured-vision" || len(body.Messages) != 2 || !strings.Contains(string(body.Messages[1]), "data:image/jpeg;base64,") {
			t.Fatal("invalid PDF request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"{\"text\":\"500 元\",\"caption\":\"unused\"}"},"finish_reason":"stop"}]}`))}, nil
	})}}
	out, err := c.RecognizePDF(context.Background(), []byte("fixture"), "scan")
	if err != nil || out.Text != "500 元" || out.Caption != "" {
		t.Fatalf("%+v %v", out, err)
	}
}
