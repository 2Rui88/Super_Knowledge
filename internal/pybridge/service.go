package pybridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Service is the HTTP transport to one helper service.
type Service struct {
	base    string
	token   string
	timeout time.Duration
	ready   time.Duration
	poll    time.Duration
	client  *http.Client
}

// Dial prepares the transport. The URL is validated when the configuration loads; an invalid
// one still fails here so that it cannot reach a request.
func Dial(o Options) (*Service, error) {
	base := strings.TrimRight(o.URL, "/")
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return nil, fmt.Errorf("helper service URL %q must start with http:// or https://", o.URL)
	}
	return &Service{base: base, token: o.Token, timeout: o.Timeout, ready: o.ReadyTimeout, poll: o.ReadyPoll, client: &http.Client{}}, nil
}

// Call sends one request and returns the whole reply. A GET carries no body: a service built
// on Python's http.server does not read one, and would take it for the next request. Failures
// come back as a *Fault; a caller that gave up gets its own error back.
func (s *Service) Call(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	var payload io.Reader
	if method != http.MethodGet && len(body) > 0 {
		payload = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, s.base+path, payload)
	if err != nil {
		return nil, &Fault{Code: "invalid_url", Message: err.Error()}
	}
	if payload != nil {
		request.Header.Set("Content-Type", "application/octet-stream")
	}
	if s.token != "" {
		request.Header.Set("Authorization", "Bearer "+s.token)
	}
	response, err := s.client.Do(request)
	if err != nil {
		return nil, s.interrupted(parent, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxReplyBytes+1))
	if err != nil {
		return nil, s.interrupted(parent, fmt.Errorf("interrupted reply: %w", err))
	}
	if len(data) > maxReplyBytes {
		return nil, &Fault{Code: "oversized_reply", Message: fmt.Sprintf("more than %d MiB", maxReplyBytes>>20),
			Status: response.StatusCode}
	}
	if response.StatusCode/100 == 2 {
		return data, nil
	}
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(data, &envelope); err == nil && envelope.Error.Code != "" {
		return nil, &Fault{Code: envelope.Error.Code, Message: envelope.Error.Message, Status: response.StatusCode}
	}
	return nil, &Fault{Code: fmt.Sprintf("http_%d", response.StatusCode), Message: excerpt(data), Status: response.StatusCode}
}

// interrupted tells a caller that gave up apart from a service that failed to answer.
func (s *Service) interrupted(parent context.Context, err error) error {
	if parent.Err() != nil {
		return parent.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &Fault{Code: "timeout", Message: fmt.Sprintf("no answer within %s", s.timeout)}
	}
	return &Fault{Code: "unreachable", Message: err.Error()}
}

// Wait blocks until the service passes its health check and returns its /info document.
func (s *Service) Wait(ctx context.Context) ([]byte, error) {
	if s.poll <= 0 || s.ready <= 0 {
		return nil, fmt.Errorf("%w: startup requires positive ready_poll and ready_timeout", ErrUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, s.ready)
	defer cancel()
	for {
		info, err := s.info(ctx)
		if err == nil {
			return info, nil
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%w: %s did not become ready within %s: %v", ErrUnavailable, s.base, s.ready, err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(s.poll):
		}
	}
}

func (s *Service) info(ctx context.Context) ([]byte, error) {
	if _, err := s.Call(ctx, http.MethodGet, "/healthz", nil); err != nil {
		return nil, err
	}
	return s.Call(ctx, http.MethodGet, "/info", nil)
}
