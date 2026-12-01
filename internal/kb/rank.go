package kb

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
)

func fuse(vector, keyword []Candidate, settings Settings) []Candidate {
	byID := map[string]Candidate{}
	if len(vector) == 0 || len(keyword) == 0 {
		list := vector
		if len(vector) == 0 {
			list = keyword
		}
		topKeyword := 1.0
		if len(vector) == 0 && len(keyword) > 0 && keyword[0].Score > 0 {
			topKeyword = keyword[0].Score
		}
		for _, hit := range list {
			hit.Score /= topKeyword
			previous, exists := byID[hit.ChunkID]
			if !exists || hit.Kind == "exact" || previous.Kind != "exact" && hit.Score > previous.Score {
				byID[hit.ChunkID] = hit
			}
		}
	} else {
		for i, list := range [][]Candidate{vector, keyword} {
			weight := []float64{settings.VectorWeight, settings.KeywordWeight}[i]
			normalizer := (settings.RRFConstant + 1) / (settings.VectorWeight + settings.KeywordWeight)
			seen := map[string]bool{}
			for rank, hit := range list {
				if seen[hit.ChunkID] {
					continue
				}
				seen[hit.ChunkID] = true
				fused, ok := byID[hit.ChunkID]
				if !ok {
					fused = Candidate{ChunkID: hit.ChunkID, Kind: hit.Kind}
				}
				if hit.Kind == "exact" {
					fused.Kind = hit.Kind
				}
				fused.Score += normalizer * weight / (settings.RRFConstant + 1 + float64(rank))
				byID[hit.ChunkID] = fused
			}
		}
	}
	out := make([]Candidate, 0, len(byID))
	for _, hit := range byID {
		out = append(out, hit)
	}
	slices.SortFunc(out, func(a, b Candidate) int {
		if exact := exactOrder(a.Kind, b.Kind); exact != 0 {
			return exact
		}
		if score := cmp.Compare(b.Score, a.Score); score != 0 {
			return score
		}
		return cmp.Compare(a.ChunkID, b.ChunkID)
	})
	return out
}

func exactOrder(a, b string) int {
	if a == b {
		return 0
	}
	if a == "exact" {
		return -1
	}
	if b == "exact" {
		return 1
	}
	return 0
}

func scoreOrder(a, b Hit) int {
	if exact := exactOrder(a.MatchType, b.MatchType); exact != 0 {
		return exact
	}
	if score := cmp.Compare(b.Score, a.Score); score != 0 {
		return score
	}
	return cmp.Compare(a.ID, b.ID)
}

func selectMMR(hits []Hit, limit int, lambda float64) []Hit {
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
		if ids[hit.ID] || positions[position] || hit.Sheet == "" && content[signature] {
			continue
		}
		ids[hit.ID], positions[position] = true, true
		if hit.Sheet == "" {
			content[signature] = true
		}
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
			score := lambda*hit.Score - (1-lambda)*similarity
			if best < 0 || (exactOrder(hit.MatchType, dedup[best].MatchType) < 0 ||
				exactOrder(hit.MatchType, dedup[best].MatchType) == 0 && score > bestScore) {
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
