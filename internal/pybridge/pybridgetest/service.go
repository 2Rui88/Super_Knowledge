// Package pybridgetest offers stand-ins for the Python helpers, so the Go clients can be
// tested without Python, LibreOffice or the real services.
package pybridgetest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
)

// Request is one request a fake service received.
type Request struct {
	Method string
	Path   string
	Query  url.Values
	Body   []byte
	Token  string
}

// Reply is what a fake service answers.
type Reply struct {
	Status      int
	Body        []byte
	ContentType string
}

// Failure is the error envelope both services answer with.
func Failure(status int, code, message string, retryable bool) Reply {
	body, _ := json.Marshal(map[string]any{"error": map[string]any{
		"code": code, "message": message, "retryable": retryable}})
	return Reply{Status: status, Body: body, ContentType: "application/json"}
}

// Service stands in for a helper service. `Answer` decides every reply; /healthz answers
// while the service is healthy. Every request but the health check is recorded.
type Service struct {
	URL     string
	answer  func(Request) Reply
	server  *httptest.Server
	mu      sync.Mutex
	log     []Request
	healthy bool
}

// NewService starts a fake on a loopback port and stops it when the test ends.
func NewService(t testing.TB, answer func(Request) Reply) *Service {
	t.Helper()
	s := &Service{answer: answer, healthy: true}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		healthy := s.healthy
		s.mu.Unlock()
		if r.URL.Path == "/healthz" {
			if !healthy {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `{"status": "ok"}`)
			return
		}
		if r.Method == http.MethodGet && r.ContentLength > 0 {
			// Like a service built on Python's http.server: a GET body is never read.
			Failure(http.StatusBadRequest, "invalid_request", "a GET carries no body", false).write(w)
			return
		}
		body, _ := io.ReadAll(r.Body)
		request := Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Body: body,
			Token: r.Header.Get("Authorization")}
		s.mu.Lock()
		s.log = append(s.log, request)
		s.mu.Unlock()
		s.answer(request).write(w)
	}))
	t.Cleanup(s.server.Close)
	s.URL = s.server.URL
	return s
}

func (reply Reply) write(w http.ResponseWriter) {
	if reply.Status == 0 {
		reply.Status = http.StatusOK
	}
	contentType := reply.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(reply.Body)))
	w.WriteHeader(reply.Status)
	_, _ = w.Write(reply.Body)
}

// SetHealthy makes the health check pass or fail.
func (s *Service) SetHealthy(healthy bool) {
	s.mu.Lock()
	s.healthy = healthy
	s.mu.Unlock()
}

// Requests returns what the service has received so far.
func (s *Service) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.log...)
}
