package kb

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// assembleWord writes the searchable bodies once. Source offsets count Unicode
// code points in this exact Markdown, including separators and heading markup.
func assembleWord(parsed ParsedWord) ([]rune, []WordTextSource) {
	units := slices.Clone(parsed.Units)
	for _, table := range parsed.Tables {
		units = append(units, WordUnit{Type: "table_boundary", Block: table.Block})
	}
	slices.SortStableFunc(units, func(a, b WordUnit) int {
		if a.Block != b.Block {
			return a.Block - b.Block
		}
		if a.Type == b.Type && a.Type == "table_boundary" {
			return 0
		}
		if a.Type == "table_boundary" {
			return -1
		}
		if b.Type == "table_boundary" {
			return 1
		}
		if a.RowStart != b.RowStart {
			return a.RowStart - b.RowStart
		}
		if a.Type == "table_summary" && b.Type != "table_summary" {
			return -1
		}
		if b.Type == "table_summary" && a.Type != "table_summary" {
			return 1
		}
		if a.Position != b.Position {
			return a.Position - b.Position
		}
		if a.Type == "image" && b.Type != "image" {
			return 1
		}
		if b.Type == "image" && a.Type != "image" {
			return -1
		}
		return 0
	})
	var markdown []rune
	sources := make([]WordTextSource, 0, len(units))
	for _, unit := range units {
		text := strings.TrimSpace(unit.Text)
		switch unit.Type {
		case "heading":
			text = strings.Repeat("#", min(6, max(1, unit.Level))) + " " + text
		case "table_boundary", "image_boundary":
			sources = append(sources, WordTextSource{Start: len(markdown), End: len(markdown), WordUnit: unit})
			continue
		}
		if text == "" {
			continue
		}
		if len(markdown) > 0 {
			markdown = append(markdown, '\n', '\n')
		}
		start := len(markdown)
		unit.NodeSpans = slices.Clone(unit.NodeSpans)
		for i := range unit.NodeSpans {
			unit.NodeSpans[i].Start += start
			unit.NodeSpans[i].End += start
		}
		markdown = append(markdown, []rune(text)...)
		unit.Text = ""
		sources = append(sources, WordTextSource{Start: start, End: len(markdown), WordUnit: unit})
	}
	return markdown, sources
}

func splitWord(document Document, version string, parsed ParsedWord, settings Settings) ([]Chunk, error) {
	if parsed.Version != "word-units-v1" {
		return nil, fmt.Errorf("%w: unsupported parser protocol", ErrInvalidWord)
	}
	target := max(1, settings.ChunkRunes)
	if settings.WordChunkRunes > 0 {
		target = min(target, settings.WordChunkRunes)
	}
	markdown, sources := assembleWord(parsed)
	var chunks []Chunk
	var segments []int
	segment := 0
	var selected []WordTextSource
	var contextTail []WordTextSource
	var currentSize int
	appendChunk := func() {
		if len(selected) == 0 {
			return
		}
		first, last := selected[0], selected[len(selected)-1]
		var texts []string
		var rows [][2]int
		for _, src := range selected {
			texts = append(texts, src.Prefix+string(markdown[src.Start:src.End]))
			if len(src.Rows) > 0 {
				rows = append(rows, src.Rows...)
			} else if src.RowStart > 0 && src.Type != "table_summary" {
				rows = append(rows, [2]int{src.RowStart, src.RowEnd})
			}
		}
		body := strings.Join(texts, "\n")
		// A chunk lists the flow nodes whose lines it carries; spans of lines that were cut in half still count.
		var nodes []FlowNodeRef
		seenNodes := map[string]bool{}
		for _, src := range selected {
			for _, span := range src.NodeSpans {
				if seenNodes[span.ID] || span.End <= src.Start || span.Start >= src.End {
					continue
				}
				seenNodes[span.ID] = true
				nodes = append(nodes, FlowNodeRef{ID: span.ID, Name: span.Name})
			}
		}
		var edges []FlowEdgeRef
		for _, edge := range first.FlowEdges {
			if seenNodes[edge.Source.ID] && seenNodes[edge.Target.ID] {
				edges = append(edges, edge)
			}
		}
		ordinal := len(chunks) + 1
		kind := first.Type
		if kind == "table_row" {
			kind = "table_rows"
		}
		terms := ExactQueryTerms(body)
		terms = slices.DeleteFunc(terms, func(t string) bool {
			return !strings.ContainsAny(t, "0123456789") || !strings.ContainsAny(t, "abcdefghijklmnopqrstuvwxyz")
		})
		slices.Sort(terms)
		chunks = append(chunks, Chunk{ID: chunkID(document, version, ordinal), Library: document.Library, Document: document.ID,
			Version: version, Title: document.Title, Section: wordSection(first), Body: body, Ordinal: ordinal,
			StartLine: first.Block, EndLine: last.Block, exactTerms: slices.Compact(terms),
			Word: &WordChunkMeta{Type: kind, Section: first.Section, Table: first.Table, Figure: first.Figure,
				Rows: mergeWordRanges(rows), Nodes: nodes, Edges: edges, Sources: slices.Clone(selected)}})
		segments = append(segments, segment)
		selected = nil
		currentSize = 0
	}
	for _, source := range sources {
		switch source.Type {
		case "heading", "table_boundary", "image_boundary":
			appendChunk()
			if source.Type != "heading" || source.Level <= 1 {
				segment++
			}
			contextTail = nil
			continue
		}
		switch source.Type {
		case "text", "image", "table_whole", "table_summary", "table_row", "table_text":
		default:
			return nil, fmt.Errorf("%w: unexpected Word unit type %q", ErrInvalidWord, source.Type)
		}
		section := wordSection(source)
		budget := target
		if limit := settings.WordIndexRunes; limit > 0 {
			budget = min(budget, limit-utf8.RuneCountInString(strings.Join(nonempty([]string{document.Title, section}), "\n"))-1)
		}
		if budget < 1 {
			return nil, fmt.Errorf("%w: Word context exceeds the index budget", ErrInvalidWord)
		}
		groupable := source.Type == "text" && source.Figure == 0 || source.Type == "table_row"
		for _, src := range wordSourcePieces(markdown, source, budget) {
			if len(selected) > 0 && (!groupable || !wordCompatible(selected[len(selected)-1], src)) {
				appendChunk()
				contextTail = nil
			}
			length := src.End - src.Start + utf8.RuneCountInString(src.Prefix)
			if len(selected) > 0 && currentSize+1+length > budget {
				if src.Type == "text" && src.Role == "body" && src.Table == 0 && settings.WordOverlapRunes > 0 {
					contextTail = wordOverlap(markdown, selected, min(settings.WordOverlapRunes, budget-(src.End-src.Start)-1))
				}
				appendChunk()
				for _, suffix := range contextTail {
					selected = append(selected, suffix)
					currentSize += suffix.End - suffix.Start
				}
				contextTail = nil
			}
			if len(selected) > 0 {
				currentSize++
			}
			selected = append(selected, src)
			currentSize += length
			if !groupable {
				appendChunk()
			}
		}
	}
	appendChunk()
	return mergeSmallWordSections(document, version, chunks, segments, target, settings.WordIndexRunes), nil
}

func mergeSmallWordSections(doc Document, version string, chunks []Chunk, segments []int, target, indexBudget int) []Chunk {
	var merged []Chunk
	for i := 0; i < len(chunks); i++ {
		a := chunks[i]
		if i+1 < len(chunks) && segments[i] == segments[i+1] {
			b := chunks[i+1]
			as, bs := a.Word.Section, b.Word.Section
			if len(as) > 1 && len(as) == len(bs) && !slices.Equal(as, bs) && slices.Equal(as[:len(as)-1], bs[:len(bs)-1]) &&
				a.Word.Type == "text" && b.Word.Type == "text" && a.Word.Table == 0 && b.Word.Table == 0 &&
				(i == 0 || !slices.Equal(chunks[i-1].Word.Section, as)) &&
				(i+2 == len(chunks) || !slices.Equal(chunks[i+2].Word.Section, bs)) {
				section := strings.Join(as[len(as)-2:], " / ") + " / " + bs[len(bs)-1]
				budget := target
				if indexBudget > 0 {
					budget = min(budget, indexBudget-utf8.RuneCountInString(doc.Title+"\n"+section+"\n"))
				}
				if utf8.RuneCountInString(a.Body) < budget/2 && utf8.RuneCountInString(b.Body) < budget/2 {
					a.Section, a.Body, a.EndLine = section, a.Body+"\n"+b.Body, b.EndLine
					meta := *a.Word
					meta.Section = as[:len(as)-1]
					meta.Sources = append(slices.Clone(meta.Sources), b.Word.Sources...)
					a.Word = &meta
					a.exactTerms = append(slices.Clone(a.exactTerms), b.exactTerms...)
					slices.Sort(a.exactTerms)
					a.exactTerms = slices.Compact(a.exactTerms)
					i++
				}
			}
		}
		a.Ordinal = len(merged) + 1
		a.ID = chunkID(doc, version, a.Ordinal)
		merged = append(merged, a)
	}
	return merged
}

func wordSourcePieces(markdown []rune, source WordTextSource, budget int) []WordTextSource {
	if source.Type == "table_whole" && source.End-source.Start > budget && len(source.Rows) > 0 {
		parts := strings.Split(string(markdown[source.Start:source.End]), "\n")
		if len(parts) == len(source.Rows) {
			var out []WordTextSource
			start := source.Start
			for i, text := range parts {
				line := source
				line.Start, line.End = start, start+utf8.RuneCountInString(text)
				line.RowStart, line.RowEnd = source.Rows[i][0], source.Rows[i][1]
				line.Rows = nil
				out = append(out, wordSourcePieces(markdown, line, budget)...)
				start = line.End + 1
			}
			return out
		}
	}
	if source.Table != 0 && source.Figure == 0 && source.Type != "table_summary" && source.End-source.Start > budget {
		text := string(markdown[source.Start:source.End])
		prefix := ""
		for _, separator := range []string{"：", " | "} {
			if at := strings.Index(text, separator); at > 0 {
				candidate := text[:at+len(separator)]
				if utf8.RuneCountInString(candidate) < budget/3 {
					prefix = candidate
				}
				break
			}
		}
		if prefix != "" {
			pieces := splitWordSource(markdown, source, budget-utf8.RuneCountInString(prefix))
			for i := 1; i < len(pieces); i++ {
				pieces[i].Prefix = prefix
			}
			return pieces
		}
	}
	return splitWordSource(markdown, source, budget)
}

func wordSection(src WordTextSource) string {
	levels := src.Section[max(0, len(src.Section)-2):]
	return strings.Join(nonempty(append(slices.Clone(levels), src.Caption)), " / ")
}

func wordCompatible(a, b WordTextSource) bool {
	return a.Type == b.Type && a.Table == b.Table && a.Figure == b.Figure && slices.Equal(a.Section, b.Section) &&
		(a.Type != "table_row" || b.RowStart <= a.RowEnd+1)
}

func splitWordSource(markdown []rune, src WordTextSource, budget int) []WordTextSource {
	var out []WordTextSource
	for src.End-src.Start > budget {
		limit := src.Start + budget
		cut := limit
		found := false
		for _, separator := range []string{"\n", "。？！.!?", "；;，,", " "} {
			for point := limit - 1; point >= src.Start+budget/2; point-- {
				if strings.ContainsRune(separator, markdown[point]) || separator == " " && unicode.IsSpace(markdown[point]) {
					cut, found = point+1, true
					break
				}
			}
			if found {
				break
			}
		}
		part := src
		part.End = cut
		out = append(out, part)
		src.Start = cut
	}
	return append(out, src)
}

func wordOverlap(markdown []rune, sources []WordTextSource, limit int) []WordTextSource {
	if limit < 1 {
		return nil
	}
	last := sources[len(sources)-1]
	if last.Role != "body" || last.Table != 0 {
		return nil
	}
	if last.End-last.Start <= limit {
		return []WordTextSource{last}
	}
	for idx := last.End - limit - 1; idx < last.End-1; idx++ {
		if strings.ContainsRune("\n。？！.!?", markdown[idx]) {
			last.Start = idx + 1
			return []WordTextSource{last}
		}
	}
	return nil
}

func mergeWordRanges(rows [][2]int) [][2]int {
	slices.SortFunc(rows, func(a, b [2]int) int { return a[0] - b[0] })
	var out [][2]int
	for _, row := range rows {
		last := len(out) - 1
		if last >= 0 && row[0] <= out[last][1]+1 {
			out[last][1] = max(out[last][1], row[1])
			continue
		}
		out = append(out, row)
	}
	return out
}
