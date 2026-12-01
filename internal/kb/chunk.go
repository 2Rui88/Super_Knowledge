package kb

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var heading = regexp.MustCompile(`^(#{1,6})[ \t]+(.+)$`)

func splitMarkdown(document Document, version string, chunkRunes int) []Chunk {
	var chunks []Chunk
	var outline [6]string
	var lines []string
	start := 0
	flush := func(end int) {
		if len(lines) == 0 {
			return
		}
		section := strings.Join(nonempty(outline[:]), " / ")
		body := []rune(strings.Join(lines, "\n"))
		for len(body) > 0 {
			cut := min(len(body), chunkRunes)
			if cut < len(body) {
				for i := cut - 1; i > cut/2; i-- {
					if unicode.IsSpace(body[i]) || strings.ContainsRune("。？！；", body[i]) {
						cut = i + 1
						break
					}
				}
			}
			part := strings.TrimSpace(string(body[:cut]))
			body = body[cut:]
			if part == "" {
				continue
			}
			ordinal := len(chunks) + 1
			id := chunkID(document, version, ordinal)
			chunks = append(chunks, Chunk{
				ID: id, Library: document.Library, Document: document.ID, Version: version,
				Title: document.Title, Section: section, Body: part, Ordinal: ordinal, StartLine: start, EndLine: end,
			})
		}
		lines = nil
	}
	inFence := false
	var fence byte
	rawLines := strings.Split(strings.ReplaceAll(document.Markdown, "\r\n", "\n"), "\n")
	for index, raw := range rawLines {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "\x60\x60\x60") || strings.HasPrefix(trimmed, "~~~") {
			if !inFence {
				inFence, fence = true, trimmed[0]
			} else if fence == trimmed[0] {
				inFence = false
			}
		}
		if !inFence {
			if match := heading.FindStringSubmatch(trimmed); match != nil {
				flush(index)
				level := len(match[1]) - 1
				outline[level] = strings.TrimSpace(match[2])
				clear(outline[level+1:])
				continue
			}
			if trimmed == "" {
				flush(index)
				continue
			}
		}
		if len(lines) == 0 {
			start = index + 1
		}
		lines = append(lines, raw)
	}
	flush(len(rawLines))
	return chunks
}

func chunkID(document Document, version string, ordinal int) string {
	return fingerprint(fmt.Sprintf("%s\x00%s\x00%s\x00%d", document.Library, document.ID, version, ordinal))
}

var codeToken = regexp.MustCompile("[A-Za-z0-9]+(?:[-_./][A-Za-z0-9]+)*")

func ExactQueryTerms(text string) []string {
	var terms []string
	for _, token := range codeToken.FindAllString(strings.ToLower(text), -1) {
		if len(token) <= 128 {
			terms = append(terms, token)
		}
	}
	return terms
}

func ExcelIdentifier(name, value string) string {
	name = strings.ToLower(name)
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) == 0 || len(value) > 128 || codeToken.FindString(value) != value {
		return ""
	}
	knownName := strings.Contains(name, "编号") || strings.Contains(name, "编码") ||
		strings.Contains(name, "单号") || name == "sku" || name == "id" || name == "code" ||
		strings.HasSuffix(name, " id") || strings.HasSuffix(name, " code")
	if knownName || (strings.ContainsAny(value, "0123456789") && strings.ContainsAny(value, "abcdefghijklmnopqrstuvwxyz")) {
		return value
	}
	return ""
}

func excelIdentifiers(fields []ExcelField) ([]ExcelField, []string) {
	var identifiers []ExcelField
	var terms []string
	for _, field := range fields {
		if value := ExcelIdentifier(field.Name, field.Value); value != "" {
			identifiers = append(identifiers, field)
			terms = append(terms, value)
		}
	}
	return identifiers, terms
}

func splitExcel(document Document, version string, records []ExcelRecord, budget int) []Chunk {
	budget = max(1, budget)
	var chunks []Chunk
	var sheet string
	var rows []int
	var lines, terms []string
	size := 0
	flush := func() {
		if len(rows) == 0 {
			return
		}
		ordinal := len(chunks) + 1
		slices.Sort(terms)
		chunks = append(chunks, Chunk{
			ID: chunkID(document, version, ordinal), Library: document.Library, Document: document.ID,
			Version: version, Title: document.Title, Section: sheet, Sheet: sheet, Ordinal: ordinal,
			Body: strings.Join(lines, "\n"), Rows: rows, StartLine: rows[0], EndLine: rows[len(rows)-1],
			exactTerms: slices.Compact(terms),
		})
		lines, rows, terms, size = nil, nil, nil, 0
	}

	for _, record := range records {
		length := utf8.RuneCountInString(record.Text)
		if record.Sheet != sheet || (len(rows) > 0 && size+1+length > budget) {
			flush()
		}
		sheet = record.Sheet
		ids, codes := excelIdentifiers(record.Fields)
		if length > budget {
			for _, part := range splitExcelFields(record.Fields, ids, budget) {
				rows, lines, terms = []int{record.Row}, []string{part}, slices.Clone(codes)
				flush()
			}
			continue
		}
		if len(rows) > 0 {
			size++
		}
		rows = append(rows, record.Row)
		lines = append(lines, record.Text)
		terms = append(terms, codes...)
		size += length
	}
	flush()
	return chunks
}

func splitExcelFields(fields, identifiers []ExcelField, budget int) []string {
	var parts []string
	var shared []string
	copied := map[int]bool{}
	prefixLength := 0
	for _, field := range identifiers {
		text := field.Name + ": " + field.Value
		length := utf8.RuneCountInString(text) + 2
		// Reserve payload space, while favoring at least one complete identifier.
		if prefixLength+length <= budget/2 || prefixLength == 0 && length < budget-4 {
			shared = append(shared, text)
			copied[field.Column] = true
			prefixLength += length
		}
	}
	prefix := strings.Join(shared, ", ")
	if prefix != "" {
		prefix += ", "
	}
	bodyLimit := budget - prefixLength
	var current string
	size := 0
	for _, field := range fields {
		if copied[field.Column] {
			continue
		}
		label, value := field.Name+": ", []rune(field.Value)
		labelLength := utf8.RuneCountInString(label)
		if size > 0 && size+2+labelLength+len(value) > bodyLimit {
			parts = append(parts, prefix+current)
			current, size = "", 0
		}
		if labelLength >= bodyLimit {
			value = []rune(label + field.Value)
			label, labelLength = "", 0
		}
		valueLimit := bodyLimit - labelLength
		for len(value) > valueLimit {
			parts = append(parts, prefix+label+string(value[:valueLimit]))
			value = value[valueLimit:]
		}
		if size > 0 {
			current += ", "
			size += 2
		}
		current += label + string(value)
		size += labelLength + len(value)
	}
	if current != "" {
		parts = append(parts, prefix+current)
	}
	return parts
}
