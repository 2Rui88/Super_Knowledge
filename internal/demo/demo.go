package demo

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"superknowledge/internal/kb"
	"superknowledge/internal/model"
	"superknowledge/internal/run"
)

type Embedder struct{}

func (Embedder) ID() string { return "fixture-hash-concepts-v1" }

// A deterministic, offline vector source for the synthetic corpus.
func (Embedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	concepts := [][]string{
		{"出差", "差旅", "公干", "外派"},
		{"餐费", "膳食", "伙食", "饭钱", "餐补"},
		{"报销", "核销", "结算", "申报"},
		{"上限", "天花板", "最高", "限额", "封顶"},
		{"旅馆", "住宿", "酒店", "过夜"},
		{"冲销", "退款", "撤销付款", "退回款项"},
		{"订单", "交易", "购买单"},
		{"过期", "失效", "超期"},
		{"配送", "物流", "发货", "运输"},
		{"上海", "shanghai"},
	}
	output := make([][]float32, len(texts))
	for i, text := range texts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		vec := make([]float32, kb.Dimensions)
		text = strings.ToLower(text)
		for concept, words := range concepts {
			for _, word := range words {
				if strings.Contains(text, word) {
					vec[concept] = 5
					break
				}
			}
		}
		var ascii strings.Builder
		previous := rune(0)
		add := func(term string) {
			h := fnv.New32a()
			_, _ = h.Write([]byte(term))
			index := len(concepts) + int(h.Sum32()%uint32(kb.Dimensions-len(concepts)))
			vec[index] += 0.35
		}
		flush := func() {
			if ascii.Len() > 0 {
				add(ascii.String())
				ascii.Reset()
			}
		}
		for _, r := range text {
			switch {
			case unicode.Is(unicode.Han, r):
				flush()
				if previous != 0 {
					add(string([]rune{previous, r}))
				}
				add(string(r))
				previous = r
			case unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_':
				previous = 0
				ascii.WriteRune(r)
			default:
				flush()
				previous = 0
			}
		}
		flush()
		if strings.TrimSpace(text) == "" {
			vec[len(concepts)] = 1
		}
		output[i] = vec
	}
	return output, nil
}

type Model struct{}

type evidence struct {
	ID        string `json:"id"`
	Content   string `json:"content"`
	Sheet     string `json:"sheet"`
	MatchType string `json:"match_type"`
}

type toolOutput struct {
	Status  string     `json:"status"`
	Results []evidence `json:"results"`
}

var amount = regexp.MustCompile(`[0-9]+(?:\.[0-9]+)?\s*元`)

func (Model) Complete(ctx context.Context, req model.Request, emit func(string) error) (model.Response, error) {
	if err := ctx.Err(); err != nil {
		return model.Response{}, err
	}
	if req.Purpose == "summary" {
		source := req.Messages[len(req.Messages)-1].Content
		lines := []string{}
		for _, line := range strings.Split(source, "\n") {
			if strings.HasPrefix(line, "user:") && len(lines) < 10 {
				lines = append(lines, strings.TrimSpace(strings.TrimPrefix(line, "user:")))
			}
		}
		return textResponse(req, "已讨论的用户条件与问题："+strings.Join(lines, "；"), nil)
	}
	question := ""
	libraries := map[string]bool{}
	current := 0
	history := ""
	var results []toolOutput
	for i, msg := range req.Messages {
		if msg.Role != "user" {
			continue
		}
		var request struct {
			Question string `json:"question"`
			Context  struct {
				Libraries []struct {
					ID string `json:"id"`
				} `json:"knowledge_bases"`
			} `json:"runtime_context"`
		}
		if json.Unmarshal([]byte(msg.Content), &request) == nil && request.Question != "" {
			question = request.Question
			current = i
			for _, lib := range request.Context.Libraries {
				libraries[lib.ID] = true
			}
		}
	}
	for i, msg := range req.Messages {
		if i < current {
			history += "\n" + msg.Content
			continue
		}
		if msg.Role != "tool" {
			continue
		}
		var output toolOutput
		if json.Unmarshal([]byte(msg.Content), &output) == nil {
			results = append(results, output)
		}
	}
	isHotel := strings.Contains(question, "住宿") || strings.Contains(question, "酒店")
	isMeal := strings.Contains(question, "报销上限") || strings.Contains(question, "餐费")
	isOrder := strings.Contains(question, "ERR_4012")
	if len(results) == 0 && req.Purpose == "agent" {
		switch {
		case isHotel && libraries["kb://finance"]:
			query := "差旅 住宿 报销 限额"
			if strings.Contains(question, "上海") || strings.Contains(history, "上海") {
				query = "上海 住宿 报销上限"
			}
			return toolResponse(req, "search_knowledge", map[string]any{"query": query, "mode": "hybrid", "knowledge_base_ids": []string{"kb://finance"}, "limit": 3}), nil
		case isMeal && libraries["kb://finance"]:
			return toolResponse(req, "search_knowledge", map[string]any{"query": "境内差旅 餐费 报销上限 计算口径", "mode": "hybrid", "knowledge_base_ids": []string{"kb://finance"}, "limit": 1}), nil
		case isOrder && libraries["kb://product"]:
			return toolResponse(req, "search_knowledge", map[string]any{"query": "ERR_4012", "mode": "keyword", "knowledge_base_ids": []string{"kb://product"}, "limit": 1}), nil
		case strings.Contains(question, "上海") && !isHotel && !isMeal:
			return textResponse(req, "你想查上海出差的住宿标准，还是餐费标准？", emit)
		default:
			return toolResponse(req, "search_knowledge", map[string]any{"query": question, "limit": 3}), nil
		}
	}
	var found []evidence
	for _, list := range results {
		found = append(found, list.Results...)
	}
	if isMeal && len(results) == 1 && req.Purpose == "agent" && len(found) > 0 {
		return toolResponse(req, "read_document", map[string]any{"id": found[0].ID, "context": 1}), nil
	}
	if isMeal {
		var value, id, condition string
		for _, part := range found {
			if strings.Contains(part.Content, "餐费报销上限") {
				value, id = amount.FindString(part.Content), part.ID
			}
			if strings.Contains(part.Content, "每人每天") && strings.Contains(part.Content, "境内") {
				condition = part.ID
			}
		}
		if value != "" && condition != "" {
			return textResponse(req, "境内出差的餐费报销上限是每人每天 "+value+"。"+ref(id)+ref(condition), emit)
		}
	}
	if isHotel && (strings.Contains(question, "上海") || strings.Contains(history, "上海")) {
		for _, part := range found {
			if strings.Contains(part.Content, "上海") && strings.Contains(part.Content, "住宿") {
				return textResponse(req, part.Content+ref(part.ID), emit)
			}
		}
	}
	if len(found) > 0 {
		part := found[0]
		content := part.Content
		if part.Sheet != "" && part.MatchType == "exact" {
			terms := kb.ExactQueryTerms(question)
			for _, row := range strings.Split(content, "\n") {
				if matchesRecord(row, terms) {
					content = row
					break
				}
			}
		}
		return textResponse(req, strings.NewReplacer("<", "＜", ">", "＞").Replace(content)+ref(part.ID), emit)
	}
	return textResponse(req, "当前资料未提供足够依据，暂时无法确认。", emit)
}

func matchesRecord(row string, terms []string) bool {
	for _, field := range strings.Split(row, ", ") {
		name, value, ok := strings.Cut(field, ": ")
		if !ok {
			continue
		}
		if slices.Contains(terms, kb.ExcelIdentifier(name, value)) {
			return true
		}
	}
	return false
}

func ref(id string) string { return "<ref id=\"" + id + "\"/>" }

func toolResponse(req model.Request, name string, args any) model.Response {
	encoded, _ := json.Marshal(args)
	return model.Response{Finish: "tool_calls", Calls: []model.ToolCall{{Type: "function", ID: "call_" + run.ID(),
		Function: model.FunctionCall{Name: name, Arguments: string(encoded)}}},
		Usage: model.Usage{Input: model.InputCost(req.Messages, req.Tools), Output: model.Tokens(string(encoded))}}
}

func textResponse(req model.Request, text string, emit func(string) error) (model.Response, error) {
	if emit != nil {
		runes := []rune(text)
		for len(runes) > 0 {
			n := min(len(runes), 12)
			if err := emit(string(runes[:n])); err != nil {
				return model.Response{}, err
			}
			runes = runes[n:]
		}
	}
	return model.Response{Text: text, Finish: "stop", Usage: model.Usage{Input: model.InputCost(req.Messages, req.Tools), Output: model.Tokens(text)}}, nil
}
