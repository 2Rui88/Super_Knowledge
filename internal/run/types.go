package run

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"superknowledge/internal/kb"
	"superknowledge/internal/model"
)

var (
	ErrNotFound = errors.New("run or citation not found")
	ErrActive   = errors.New("this session already has an active run")
	ErrTerminal = errors.New("run is no longer active")
)

type Key struct {
	Tenant  string
	Actor   string
	Agent   string
	Session string
}

type Run struct {
	Key         Key         `json:"-"`
	ID          string      `json:"run_id"`
	AssistantID string      `json:"assistant_message_id"`
	Question    string      `json:"question"`
	Status      string      `json:"status"`
	Answer      string      `json:"answer"`
	Reason      string      `json:"reason,omitempty"`
	Usage       model.Usage `json:"usage"`
	Scope       kb.Scope    `json:"-"`
	Sequence    int64       `json:"last_event_id"`
	Created     time.Time   `json:"created_at"`
}

func (r Run) Done() bool {
	return r.Status == "completed" || r.Status == "failed" || r.Status == "stopped"
}

type Citation struct {
	ID     string   `json:"citation_id"`
	Handle string   `json:"handle"`
	Chunk  kb.Chunk `json:"source"`
	// Nodes names the flow nodes the cited sentences rely on, for look-back highlighting.
	Nodes []string `json:"nodes,omitempty"`
	Edges []string `json:"edges,omitempty"`
}

// CitationRecord is what the citation endpoint needs about one stored citation.
type CitationRecord struct {
	Chunk string
	Nodes []string
	Edges []string
	Scope kb.Scope
}

type Event struct {
	Sequence int64
	Kind     string
	Data     json.RawMessage
}

type Step struct {
	Round    int             `json:"round"`
	Position int             `json:"position"`
	Call     model.ToolCall  `json:"call"`
	Result   json.RawMessage `json:"result"`
	TookMS   int64           `json:"took_ms"`
}

type Record struct {
	Sequence int64         `json:"sequence"`
	Message  model.Message `json:"message"`
}

type Summary struct {
	Through int64  `json:"through"`
	Text    string `json:"summary"`
}

type Outcome struct {
	Status    string
	Answer    string
	Reason    string
	Usage     model.Usage
	History   []model.Message
	Citations []Citation
}

func ID() string { return strings.ToLower(rand.Text()) }
