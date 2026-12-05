package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"superknowledge/internal/kb"
	"superknowledge/internal/model"
)

var toolDefinitions = []model.Tool{
	{Type: "function", Function: model.Function{Name: "search_knowledge", Description: strings.TrimSpace(searchPrompt), Parameters: json.RawMessage(`{
		"type":"object","properties":{
			"query":{"type":"string","minLength":1},"mode":{"type":"string","enum":["hybrid","keyword","semantic"]},
			"knowledge_base_ids":{"type":"array","items":{"type":"string"},"maxItems":10},
			"limit":{"type":"integer","minimum":1,"maximum":30}
		},"required":["query"],"additionalProperties":false
	}`)}},
	{Type: "function", Function: model.Function{Name: "read_document", Description: strings.TrimSpace(readPrompt), Parameters: json.RawMessage(`{
		"type":"object","properties":{
			"id":{"type":"string","minLength":1},"context":{"type":"integer","minimum":0,"maximum":5},
			"offset":{"type":"integer","minimum":0},"limit":{"type":"integer","minimum":1,"maximum":100},
			"query":{"type":"string"},"regex":{"type":"boolean"},"table":{"type":"boolean"},"figure":{"type":"boolean"}
		},"required":["id"],"additionalProperties":false
	}`)}},
}

type Evidence struct {
	ID         string           `json:"id"`
	DocumentID string           `json:"document_id"`
	LibraryID  string           `json:"knowledge_base_id"`
	Title      string           `json:"title"`
	Version    string           `json:"version"`
	Section    string           `json:"section,omitempty"`
	Content    string           `json:"content"`
	Ordinal    int              `json:"chunk_index"`
	StartLine  int              `json:"start_line"`
	EndLine    int              `json:"end_line"`
	Sheet      string           `json:"sheet,omitempty"`
	Rows       []int            `json:"rows,omitempty"`
	Kind       string           `json:"kind,omitempty"`
	Table      int              `json:"table_id,omitempty"`
	Figure     int              `json:"figure_id,omitempty"`
	FlowNodes  []string         `json:"flow_nodes,omitempty"`
	FlowEdges  []kb.FlowEdgeRef `json:"flow_edges,omitempty"`
	RowRanges  [][2]int         `json:"row_ranges,omitempty"`
	Score      *float64         `json:"score,omitempty"`
	MatchType  string           `json:"match_type,omitempty"`
	Snippet    string           `json:"match_snippet,omitempty"`
	Role       string           `json:"role,omitempty"`
}

type result struct {
	Status    string      `json:"status"`
	Message   string      `json:"message,omitempty"`
	Mode      string      `json:"requested_mode,omitempty"`
	Fallbacks []string    `json:"mode_fallbacks,omitempty"`
	Failures  []string    `json:"partial_failures,omitempty"`
	Branches  []kb.Branch `json:"branches,omitempty"`
	Results   []Evidence  `json:"results,omitempty"`
	Truncated bool        `json:"truncated,omitempty"`
}

type toolState struct {
	knowledge    Knowledge
	scope        kb.Scope
	handles      map[string]string
	docHandles   map[kb.DocumentRef]string
	docs         map[string]kb.DocumentRef
	chunks       map[string]kb.Chunk
	exposed      map[string]kb.Chunk
	lastStatus   string
	outputBudget int
}

func newTools(store Knowledge, scope kb.Scope, outputBudget int) *toolState {
	return &toolState{knowledge: store, scope: scope, outputBudget: outputBudget, handles: map[string]string{},
		docHandles: map[kb.DocumentRef]string{}, docs: map[string]kb.DocumentRef{},
		chunks: map[string]kb.Chunk{}, exposed: map[string]kb.Chunk{}}
}

func decodeArgs(raw string, dst any) error {
	if len(raw) > 32<<10 || !strings.HasPrefix(strings.TrimSpace(raw), "{") {
		return errors.New("tool arguments must be a JSON object")
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return errors.New("invalid tool arguments")
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("invalid tool arguments")
	}
	return nil
}

func (t *toolState) execute(ctx context.Context, call model.ToolCall) result {
	switch call.Function.Name {
	case "search_knowledge":
		return t.search(ctx, call.Function.Arguments)
	case "read_document":
		return t.read(ctx, call.Function.Arguments)
	default:
		return result{Status: "invalid_arguments", Message: "当前运行未注册此工具。"}
	}
}

func classify(err error) result {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return result{Status: "timeout", Message: "知识库操作超时或已取消。"}
	case errors.Is(err, kb.ErrForbidden):
		return result{Status: "forbidden", Message: "当前范围内无法访问所选资料。"}
	case errors.Is(err, kb.ErrNoIndexes):
		return result{Status: "unavailable", Message: "当前范围没有可用的片段索引。"}
	default:
		return result{Status: "failed", Message: "知识库操作失败。"}
	}
}

func (t *toolState) search(ctx context.Context, raw string) result {
	var args kb.SearchArgs
	if err := decodeArgs(raw, &args); err != nil {
		return result{Status: "invalid_arguments", Message: err.Error()}
	}
	mode := strings.ToLower(strings.TrimSpace(args.Mode))
	if strings.TrimSpace(args.Query) == "" || len(args.Query) > 16000 || len(args.LibraryIDs) > 10 ||
		(mode != "" && mode != "hybrid" && mode != "keyword" && mode != "semantic") {
		return result{Status: "invalid_arguments", Message: "请检查查询词、检索模式和知识库数量。"}
	}
	for i, id := range args.LibraryIDs {
		args.LibraryIDs[i] = strings.TrimPrefix(id, "kb://")
	}
	reply, err := t.knowledge.Search(ctx, t.scope, args)
	if err != nil {
		failure := classify(err)
		failure.Mode, failure.Failures, failure.Fallbacks, failure.Branches = reply.Mode, reply.Failures, reply.Fallbacks, reply.Branches
		return failure
	}
	out := result{Status: "ok", Mode: reply.Mode, Failures: reply.Failures, Fallbacks: reply.Fallbacks, Branches: reply.Branches}
	for _, hit := range reply.Results {
		if !t.add(&out, hit.Chunk, &hit, "") {
			break
		}
	}
	if len(out.Results) == 0 {
		out.Status = "no_match"
	}
	return out
}

type readArgs struct {
	ID      string `json:"id"`
	Context *int   `json:"context"`
	Offset  int    `json:"offset"`
	Limit   int    `json:"limit"`
	Query   string `json:"query"`
	Regex   bool   `json:"regex"`
	Table   bool   `json:"table"`
	Figure  bool   `json:"figure"`
}

func (t *toolState) read(ctx context.Context, raw string) result {
	var args readArgs
	if err := decodeArgs(raw, &args); err != nil {
		return result{Status: "invalid_arguments", Message: err.Error()}
	}
	adjacent := 1
	if args.Context != nil {
		adjacent = *args.Context
	}
	if args.ID == "" || adjacent < 0 || adjacent > 5 || args.Offset < 0 || args.Limit < 0 || args.Limit > 100 || utf8.RuneCountInString(args.Query) > 500 {
		return result{Status: "invalid_arguments", Message: "请检查资料标识、上下文段数和分页参数。"}
	}
	var chunks []kb.Chunk
	var focus kb.Chunk
	var err error
	if args.Table && args.Figure {
		return result{Status: "invalid_arguments", Message: "table 和 figure 不能同时设置。"}
	}
	if args.Figure {
		c, exists := t.chunks[args.ID]
		reader, ok := t.knowledge.(interface {
			ReadWordFigure(context.Context, kb.Scope, string) ([]kb.Chunk, error)
		})
		if !exists || !ok || c.Word == nil || c.Word.Figure <= 0 {
			return result{Status: "invalid_arguments", Message: "请传入本轮证据中的图片片段 ID。"}
		}
		chunks, err = reader.ReadWordFigure(ctx, t.scope, c.ID)
	} else if args.Table {
		c, exists := t.chunks[args.ID]
		reader, ok := t.knowledge.(interface {
			ReadWordTable(context.Context, kb.Scope, string) ([]kb.Chunk, error)
		})
		if !exists || !ok || c.Word == nil || c.Word.Table <= 0 || c.Word.Figure != 0 {
			return result{Status: "invalid_arguments", Message: "请传入本轮证据中的 Word 表格片段 ID。"}
		}
		chunks, err = reader.ReadWordTable(ctx, t.scope, c.ID)
	} else if c, ok := t.chunks[args.ID]; ok {
		focus = c
		chunks, err = t.knowledge.ReadAround(ctx, t.scope, c.ID, adjacent)
	} else if d, ok := t.docs[args.ID]; ok {
		chunks, err = t.knowledge.ReadDocument(ctx, t.scope, d, kb.ReadArgs{Offset: args.Offset, Limit: args.Limit, Query: args.Query, Regex: args.Regex})
	} else {
		return result{Status: "forbidden", Message: "请使用本轮工具结果返回的 doc:// 或 chunk:// 句柄。"}
	}
	if err != nil {
		return classify(err)
	}
	out := result{Status: "ok"}
	if (args.Table || args.Figure) && len(chunks) > 100 {
		chunks = chunks[:100]
		out.Truncated = true
	}
	for _, chunk := range chunks {
		role := ""
		if focus.ID != "" {
			switch {
			case chunk.Ordinal < focus.Ordinal:
				role = "context_before"
			case chunk.Ordinal > focus.Ordinal:
				role = "context_after"
			default:
				role = "focus"
			}
		}
		if !t.add(&out, chunk, nil, role) {
			break
		}
	}
	if len(out.Results) == 0 {
		out.Status = "no_match"
	}
	return out
}

func (t *toolState) add(out *result, c kb.Chunk, hit *kb.Hit, role string) bool {
	doc := kb.DocumentRef{Library: c.Library, Document: c.Document, Version: c.Version}
	id := t.handles[c.ID]
	if id == "" {
		id = "chunk://" + strconv.Itoa(len(t.handles)+1)
	}
	docID := t.docHandles[doc]
	if docID == "" {
		docID = "doc://" + strconv.Itoa(len(t.docHandles)+1)
	}
	evidence := Evidence{ID: id, DocumentID: docID, LibraryID: "kb://" + c.Library, Title: c.Title,
		Version: c.Version, Section: c.Section, Content: c.Body, Ordinal: c.Ordinal, StartLine: c.StartLine, EndLine: c.EndLine, Sheet: c.Sheet, Rows: c.Rows, Role: role}
	if c.Word != nil {
		evidence.Kind, evidence.Table, evidence.Figure, evidence.RowRanges = c.Word.Type, c.Word.Table, c.Word.Figure, c.Word.Rows
		for _, node := range c.Word.Nodes {
			evidence.FlowNodes = append(evidence.FlowNodes, node.Name)
		}
		evidence.FlowEdges = c.Word.Edges
	}
	if hit != nil {
		evidence.Score, evidence.MatchType, evidence.Snippet = &hit.Score, hit.MatchType, hit.Snippet
	}
	out.Results = append(out.Results, evidence)
	data, _ := json.Marshal(out)
	if utf8.RuneCount(data) > t.outputBudget-32 {
		out.Results = out.Results[:len(out.Results)-1]
		out.Truncated = true
		return false
	}
	t.handles[c.ID], t.chunks[id] = id, c
	t.docHandles[doc], t.docs[docID] = docID, doc
	return true
}

func (t *toolState) observe(messages []model.Message) {
	for _, msg := range messages {
		if msg.Role != "tool" {
			continue
		}
		var reply result
		if json.Unmarshal([]byte(msg.Content), &reply) != nil {
			continue
		}
		for _, evidence := range reply.Results {
			if chunk, ok := t.chunks[evidence.ID]; ok && evidence.Content == chunk.Body {
				t.exposed[evidence.ID] = chunk
			}
		}
	}
}

func (t *toolState) diagnostic() string {
	switch t.lastStatus {
	case "failed", "timeout":
		return "知识库查询暂时未完成，无法核验这个问题。"
	case "forbidden", "unavailable":
		return "当前授权资料无法用于核验这个问题。"
	default:
		return "本轮资料未提供足够的依据，暂时无法确认。"
	}
}

func (t *toolState) fallback() string {
	if len(t.exposed) == 0 {
		return t.diagnostic()
	}
	return fmt.Sprintf("已找到 %d 个可核对的资料片段，现有证据还不足以确认完整结论。", len(t.exposed))
}
