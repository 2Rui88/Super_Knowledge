package kb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
)

type candidate struct {
	chunk string
	score float64
	kind  string
}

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

func (s Store) Libraries(ctx context.Context, scope Scope) ([]Library, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,name,keyword_enabled,embedding_model FROM kb_libraries
		WHERE tenant_id=$1 AND id=ANY($2) ORDER BY id`, scope.Tenant, scope.Libraries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	libraries := []Library{}
	for rows.Next() {
		var lib Library
		if err := rows.Scan(&lib.ID, &lib.Name, &lib.Keyword, &lib.EmbeddingModel); err != nil {
			return nil, err
		}
		libraries = append(libraries, lib)
	}
	return libraries, rows.Err()
}

func (s Store) Search(ctx context.Context, scope Scope, args SearchArgs) (SearchResult, error) {
	args.Query = strings.TrimSpace(args.Query)
	args.Mode = strings.ToLower(strings.TrimSpace(args.Mode))
	if args.Mode == "" {
		args.Mode = "hybrid"
	}
	if args.Query == "" || len(args.Query) > 16000 || !slices.Contains([]string{"hybrid", "keyword", "semantic"}, args.Mode) || len(args.LibraryIDs) > 10 {
		return SearchResult{}, errors.New("invalid query, mode, or knowledge base count")
	}
	if len(args.LibraryIDs) > 0 {
		libraries := []string{}
		for _, id := range args.LibraryIDs {
			if !scope.permits(id) {
				return SearchResult{}, ErrForbidden
			}
			if !slices.Contains(libraries, id) {
				libraries = append(libraries, id)
			}
		}
		scope.Libraries = libraries
	}
	if len(scope.Libraries) == 0 || scope.Tenant == "" {
		return SearchResult{}, ErrForbidden
	}
	if args.Limit <= 0 {
		args.Limit = DefaultLimit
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

	maxMatches := max(30, args.Limit)
	groupResults := make([]groupResult, len(groups))
	slots := make(chan struct{}, 4)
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
	result.Results = selectMMR(candidates, args.Limit)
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

func (s Store) searchGroup(ctx context.Context, group searchGroup, query string, vector []float32, matchCount int) groupResult {
	topK := min(500, max(matchCount*5, 50)*len(group.scope.Libraries))
	outcome := groupResult{branch: Branch{Libraries: group.scope.Libraries, TopK: topK}}
	var vectorHits, keywordHits []candidate
	var vectorErr, keywordErr error
	var wg sync.WaitGroup
	if group.vector {
		wg.Go(func() {
			if len(vector) == 0 {
				vectorErr = errors.New("query embedding failed")
				return
			}
			vectorHits, vectorErr = s.vector(ctx, group.scope, vector, topK)
		})
	}
	if group.keyword {
		wg.Go(func() { keywordHits, keywordErr = s.keyword(ctx, group.scope, query, topK) })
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
	fused := fuse(vectorHits, keywordHits)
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

const entryScope = `i.tenant_id=@tenant AND i.knowledge_base_id=ANY(@libraries) AND i.is_enabled
	AND (cardinality(@documents::text[])=0 OR i.knowledge_id=ANY(@documents))
	AND EXISTS (SELECT 1 FROM kb_documents d
		WHERE d.tenant_id=i.tenant_id AND d.library_id=i.knowledge_base_id AND d.id=i.knowledge_id AND d.active
			AND (cardinality(@tags::text[])=0 OR d.tags && @tags))`

func (s Store) keyword(ctx context.Context, scope Scope, query string, limit int) ([]candidate, error) {
	args := scope.filters()
	args["query"], args["limit"] = query, limit
	return recall(ctx, s.Pool, `SELECT i.chunk_id,paradedb.score(i.id)::double precision AS score
		FROM kb_index_entries i WHERE i.content ||| @query AND `+entryScope+
		` ORDER BY score DESC,i.id LIMIT @limit`, args, "keyword")
}

func (s Store) vector(ctx context.Context, scope Scope, vector []float32, limit int) ([]candidate, error) {
	args := scope.filters()
	args["embedding"], args["limit"], args["candidate_limit"] = VectorLiteral(vector), limit, min(500, max(limit, min(200, max(100, limit*2))))
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	// Continue the HNSW scan when the tenant, document, or tag filters exclude neighbors.
	if _, err := tx.Exec(ctx, "SET LOCAL hnsw.iterative_scan = 'strict_order'"); err != nil {
		return nil, err
	}
	hits, err := recall(ctx, tx, `WITH neighbors AS MATERIALIZED (
			SELECT i.id,i.chunk_id,i.embedding <=> @embedding::text::vector AS distance
			FROM kb_index_entries i WHERE i.embedding IS NOT NULL AND `+entryScope+
		` ORDER BY i.embedding <=> @embedding::text::vector LIMIT @candidate_limit)
		SELECT chunk_id,1-distance FROM neighbors WHERE distance <= 0.8
		ORDER BY distance,id LIMIT @limit`, args, "vector")
	if err != nil {
		return nil, err
	}
	return hits, tx.Commit(ctx)
}

type recallReader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func recall(ctx context.Context, db recallReader, statement string, args pgx.NamedArgs, kind string) ([]candidate, error) {
	rows, err := db.Query(ctx, statement, args)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []candidate
	for rows.Next() {
		hit := candidate{kind: kind}
		if err := rows.Scan(&hit.chunk, &hit.score); err != nil {
			return nil, err
		}
		hits = append(hits, hit)
	}
	return hits, rows.Err()
}

func (s Store) hydrate(ctx context.Context, scope Scope, candidates []candidate, limit int) ([]Hit, error) {
	ids := make([]string, len(candidates))
	for i, candidate := range candidates {
		ids[i] = candidate.chunk
	}
	args := scope.filters()
	args["ids"] = ids
	chunks, err := s.readChunks(ctx, args, "c.id=ANY(@ids) AND d.current_version=c.version")
	if err != nil {
		return nil, fmt.Errorf("hydrate candidates: %w", err)
	}
	byID := make(map[string]Chunk, len(chunks))
	for _, chunk := range chunks {
		byID[chunk.ID] = chunk
	}
	out := []Hit{}
	for _, candidate := range candidates {
		chunk, found := byID[candidate.chunk]
		if !found {
			continue
		}
		body := []rune(chunk.Body)
		out = append(out, Hit{Chunk: chunk, Score: candidate.score, MatchType: candidate.kind, Snippet: string(body[:min(len(body), 160)])})
		if len(out) == limit {
			break
		}
	}
	return out, nil
}
