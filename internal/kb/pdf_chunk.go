package kb

import "strings"

func pdfWindows(body string, size, overlap int) []string {
	var parts []string
	walkPDFWindows([]rune(body), size, overlap, func(_, _ int, part string) { parts = append(parts, part) })
	return parts
}

func walkPDFWindows(text []rune, size, overlap int, emit func(int, int, string)) {
	for start := 0; start < len(text); {
		end := min(start+size, len(text))
		if end < len(text) {
			for i := end - 1; i >= start+size/2; i-- {
				if strings.ContainsRune("\n。！？;；", text[i]) {
					end = i + 1
					break
				}
			}
		}
		if part := strings.TrimSpace(string(text[start:end])); part != "" {
			emit(start, end, part)
		}
		if end == len(text) {
			return
		}
		start = max(start+1, end-overlap)
	}
}
func pdfPagePieces(blocks []PDFBlock, page, size, overlap int) []PDFPiece {
	var parts []PDFPiece
	appendBody := func(body, kind string, box [4]float64) {
		parts = append(parts, PDFPiece{Body: body, Location: PDFLocation{page, kind, box}})
	}
	var text []PDFBlock
	var box [4]float64
	flush := func() {
		var bodies []string
		var ends []int
		n := 0
		for _, b := range text {
			bodies = append(bodies, b.Text)
			n += len([]rune(b.Text))
			ends = append(ends, n)
			n += 2
		}
		joined := strings.Join(bodies, "\n\n")
		walkPDFWindows([]rune(joined), size, overlap, func(start, end int, body string) {
			first := true
			for i, b := range text {
				if ends[i] <= start {
					continue
				}
				if ends[i]-len([]rune(b.Text)) >= end {
					break
				}
				if first {
					box = b.Box
					first = false
				} else {
					box = [4]float64{min(box[0], b.Box[0]), min(box[1], b.Box[1]), max(box[2], b.Box[2]), max(box[3], b.Box[3])}
				}
			}
			appendBody(body, "text", box)
		})
		text = nil
	}
	for _, b := range blocks {
		if b.Kind == "text" {
			text = append(text, b)
			continue
		}
		flush()
		prefix, suffix := b.Header, ""
		if b.HTML {
			prefix, suffix = "<table>", "</table>"
		}
		body := prefix
		for _, row := range b.Rows {
			if body != prefix && len([]rune(body+"\n"+row+suffix)) > size {
				appendBody(body+suffix, "table", b.Box)
				body = prefix
			}
			body += "\n" + row
		}
		if strings.TrimSpace(body) != "" {
			appendBody(body+suffix, "table", b.Box)
		}
	}
	flush()
	return parts
}
