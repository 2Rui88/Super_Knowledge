package kb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

type searchGroup struct {
	scope   Scope
	vector  bool
	keyword bool
}

type groupResult struct {
	branch   Branch
	hits     []Hit
	failures []string
	success  bool
}

func (s Service) Search(ctx context.Context, scope Scope, args SearchArgs) (SearchResult, error) {
	args.Query = strings.TrimSpace(args.Query)
	args.Mode = strings.ToLower(strings.TrimSpace(args.Mode))
	if args.Mode == "" {
		args.Mode = "hybrid"
	}
	if args.Query == "" || len(args.Query) > 16000 || !slices.Contains([]string{"hybrid", "keyword", "semantic"}, args.Mode) || len(args.LibraryIDs) > 10 {
		return SearchResult{}, errors.New("invalid query, mode, or knowledge base count")
	}
	scope, err := scope.NarrowLibraries(args.LibraryIDs)
	if err != nil {
		return SearchResult{}, err
	}
	if args.Limit <= 0 {
		args.Limit = s.Settings.DefaultLimit
	}
	args.Limit = min(args.Limit, 30)
	libraries, err := s.Libraries(ctx, scope)
	if err != nil {
		return SearchResult{}, err
	}
	result := SearchResult{Mode: args.Mode, Results: []Hit{}, Branches: []Branch{}}
	var groups []searchGroup
	for _, lib := range libraries {
		v, k := chooseBranches(args.Mode, lib.EmbeddingModel != "", lib.Keyword)
		if !v && !k {
			continue
		}
		if args.Mode == "keyword" && v || args.Mode == "semantic" && k {
			result.Fallbacks = append(result.Fallbacks, lib.ID+": requested index unavailable")
		}
		if v && (s.Embedder == nil || s.Embedder.ID() != lib.EmbeddingModel) {
			result.Failures = append(result.Failures, lib.ID+": embedding model unavailable")
			v = false
			if !k {
				continue
			}
			result.Fallbacks = append(result.Fallbacks, lib.ID+": keyword used after embedding model failure")
		}
		merged := false
		if len(scope.Documents) == 0 && len(scope.Tags) == 0 {
			for i := range groups {
				if groups[i].vector == v && groups[i].keyword == k {
					groups[i].scope.Libraries = append(groups[i].scope.Libraries, lib.ID)
					merged = true
					break
				}
			}
		}
		if !merged {
			target := scope
			target.Libraries = []string{lib.ID}
			groups = append(groups, searchGroup{scope: target, vector: v, keyword: k})
		}
	}
	if len(groups) == 0 {
		if len(result.Failures) > 0 {
			return result, ErrSearch
		}
		return result, ErrNoIndexes
	}

	var vector []float32
	for _, group := range groups {
		if group.vector {
			vectors, err := s.Embedder.Embed(ctx, []string{args.Query})
			if err == nil && len(vectors) == 1 && validateVector(vectors[0]) == nil {
				vector = vectors[0]
			}
			break
		}
	}

	maxMatches := max(s.Settings.Matches, args.Limit)
	groupResults := make([]groupResult, len(groups))
	slots := make(chan struct{}, s.Settings.GroupConcurrency)
	var wg sync.WaitGroup
	for i, group := range groups {
		wg.Go(func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				return
			}
			groupResults[i] = s.searchGroup(ctx, group, args.Query, vector, maxMatches)
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return result, err
	}
	var candidates []Hit
	success := false
	for i, outcome := range groupResults {
		result.Branches = append(result.Branches, outcome.branch)
		result.Failures = append(result.Failures, outcome.failures...)
		if groups[i].vector && len(vector) == 0 && groups[i].keyword && outcome.success {
			result.Fallbacks = append(result.Fallbacks, strings.Join(groups[i].scope.Libraries, ",")+": keyword used after query embedding failure")
		}
		candidates = append(candidates, outcome.hits...)
		success = success || outcome.success
	}
	if !success {
		return result, ErrSearch
	}
	result.Results = selectMMR(candidates, args.Limit, s.Settings.MMRLambda)
	return result, nil
}

func chooseBranches(mode string, vector, keyword bool) (bool, bool) {
	switch mode {
	case "semantic":
		return vector, !vector && keyword
	case "keyword":
		return !keyword && vector, keyword
	default:
		return vector, keyword
	}
}

func (s Service) searchGroup(ctx context.Context, group searchGroup, query string, vector []float32, matchCount int) groupResult {
	topK := min(s.Settings.RecallLimit, max(matchCount*s.Settings.RecallMultiplier, 50)*len(group.scope.Libraries))
	outcome := groupResult{branch: Branch{Libraries: group.scope.Libraries, TopK: topK}}
	var vectorHits, keywordHits []Candidate
	var vectorErr, keywordErr error
	var wg sync.WaitGroup
	if group.vector {
		wg.Go(func() {
			if len(vector) == 0 {
				vectorErr = errors.New("query embedding failed")
				return
			}
			vectorHits, vectorErr = s.Repository.Vector(ctx, group.scope, vector, topK, s.Settings.VectorThreshold)
		})
	}
	if group.keyword {
		wg.Go(func() { keywordHits, keywordErr = s.Repository.Keyword(ctx, group.scope, query, topK) })
	}
	wg.Wait()
	name := strings.Join(group.scope.Libraries, ",")
	if vectorErr != nil {
		outcome.failures = append(outcome.failures, name+": vector retrieval failed")
	}
	if keywordErr != nil {
		outcome.failures = append(outcome.failures, name+": keyword retrieval failed")
	}
	outcome.success = group.vector && vectorErr == nil || group.keyword && keywordErr == nil
	outcome.branch.VectorHits, outcome.branch.KeywordHits = len(vectorHits), len(keywordHits)
	if !outcome.success {
		return outcome
	}
	fused := fuse(vectorHits, keywordHits, s.Settings)
	if len(fused) == 0 {
		return outcome
	}
	hits, err := s.hydrate(ctx, group.scope, fused, matchCount)
	if err != nil {
		outcome.failures = append(outcome.failures, name+": passage lookup failed")
		outcome.success = false
	}
	outcome.hits = hits
	outcome.branch.Hydrated = len(hits)
	return outcome
}

func (s Service) hydrate(ctx context.Context, scope Scope, candidates []Candidate, limit int) ([]Hit, error) {
	ids := make([]string, len(candidates))
	for i, candidate := range candidates {
		ids[i] = candidate.ChunkID
	}
	chunks, err := s.Repository.CurrentChunks(ctx, scope, ids)
	if err != nil {
		return nil, fmt.Errorf("hydrate candidates: %w", err)
	}
	byID := make(map[string]Chunk, len(chunks))
	for _, chunk := range chunks {
		byID[chunk.ID] = chunk
	}
	out := []Hit{}
	for _, candidate := range candidates {
		chunk, found := byID[candidate.ChunkID]
		if !found {
			continue
		}
		body := []rune(chunk.Body)
		out = append(out, Hit{Chunk: chunk, Score: candidate.Score, MatchType: candidate.Kind, Snippet: string(body[:min(len(body), 160)])})
		if len(out) == limit {
			break
		}
	}
	return out, nil
}
