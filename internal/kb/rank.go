package kb

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
)

func fuse(vector, keyword []candidate) []candidate {
	byID := map[string]candidate{}
	if len(vector) == 0 || len(keyword) == 0 {
		list := vector
		if len(vector) == 0 {
			list = keyword
		}
		topKeyword := 1.0
		if len(vector) == 0 && len(keyword) > 0 && keyword[0].score > 0 {
			topKeyword = keyword[0].score
		}
		for _, hit := range list {
			hit.score /= topKeyword
			previous, exists := byID[hit.chunk]
			if !exists || hit.score > previous.score {
				byID[hit.chunk] = hit
			}
		}
	} else {
		for i, list := range [][]candidate{vector, keyword} {
			weight := []float64{0.7, 0.3}[i]
			seen := map[string]bool{}
			for rank, hit := range list {
				if seen[hit.chunk] {
					continue
				}
				seen[hit.chunk] = true
				fused, ok := byID[hit.chunk]
				if !ok {
					fused = candidate{chunk: hit.chunk, kind: hit.kind}
				}
				fused.score += 61 * weight / float64(61+rank)
				byID[hit.chunk] = fused
			}
		}
	}
	out := make([]candidate, 0, len(byID))
	for _, hit := range byID {
		out = append(out, hit)
	}
	slices.SortFunc(out, func(a, b candidate) int {
		if score := cmp.Compare(b.score, a.score); score != 0 {
			return score
		}
		return cmp.Compare(a.chunk, b.chunk)
	})
	return out
}

func scoreOrder(a, b Hit) int {
	if score := cmp.Compare(b.Score, a.Score); score != 0 {
		return score
	}
	return cmp.Compare(a.ID, b.ID)
}

func selectMMR(hits []Hit, limit int) []Hit {
	slices.SortFunc(hits, scoreOrder)
	dedup := make([]Hit, 0, len(hits))
	ids, content, positions := map[string]bool{}, map[string]bool{}, map[struct {
		library, document, version string
		ordinal                    int
	}]bool{}
	for _, hit := range hits {
		position := struct {
			library, document, version string
			ordinal                    int
		}{hit.Library, hit.Document, hit.Version, hit.Ordinal}
		signature := strings.Join(strings.Fields(strings.ToLower(hit.Body)), " ")
		if ids[hit.ID] || positions[position] || content[signature] {
			continue
		}
		ids[hit.ID], positions[position], content[signature] = true, true, true
		dedup = append(dedup, hit)
	}
	terms := make([]map[string]bool, len(dedup))
	for i, hit := range dedup {
		terms[i] = termsOf(hit.Body)
	}
	selected := make([]Hit, 0, min(len(dedup), limit))
	selectedTerms := []map[string]bool{}
	used := make([]bool, len(dedup))
	for len(selected) < limit && len(selected) < len(dedup) {
		best, bestScore := -1, math.Inf(-1)
		for i, hit := range dedup {
			if used[i] {
				continue
			}
			similarity := 0.0
			for _, prior := range selectedTerms {
				similarity = max(similarity, jaccard(terms[i], prior))
			}
			score := 0.7*hit.Score - 0.3*similarity
			if score > bestScore {
				best, bestScore = i, score
			}
		}
		used[best] = true
		selected = append(selected, dedup[best])
		selectedTerms = append(selectedTerms, terms[best])
	}
	slices.SortFunc(selected, scoreOrder)
	return selected
}

func termsOf(text string) map[string]bool {
	terms := map[string]bool{}
	var prev rune
	var token strings.Builder
	flush := func() {
		if token.Len() > 0 {
			terms[token.String()] = true
			token.Reset()
		}
	}
	for _, character := range strings.ToLower(text) {
		if unicode.Is(unicode.Han, character) {
			flush()
			if prev != 0 {
				terms[string([]rune{prev, character})] = true
			}
			terms[string(character)] = true
			prev = character
			continue
		}
		prev = 0
		if unicode.IsLetter(character) || unicode.IsNumber(character) || character == '_' {
			token.WriteRune(character)
		} else {
			flush()
		}
	}
	flush()
	return terms
}

func jaccard(a, b map[string]bool) float64 {
	shared := 0
	for term := range a {
		if b[term] {
			shared++
		}
	}
	total := len(a) + len(b) - shared
	if total == 0 {
		return 0
	}
	return float64(shared) / float64(total)
}
