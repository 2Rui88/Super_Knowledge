package postgres

import (
	"context"

	"github.com/jackc/pgx/v5"
	"superknowledge/internal/kb"
)

func (s Knowledge) Libraries(ctx context.Context, scope kb.Scope) ([]kb.Library, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id,name,keyword_enabled,embedding_model FROM kb_libraries
		WHERE tenant_id=$1 AND id=ANY($2) ORDER BY id`, scope.Tenant, scope.Libraries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	libraries := []kb.Library{}
	for rows.Next() {
		var lib kb.Library
		if err := rows.Scan(&lib.ID, &lib.Name, &lib.Keyword, &lib.EmbeddingModel); err != nil {
			return nil, err
		}
		libraries = append(libraries, lib)
	}
	return libraries, rows.Err()
}

const entryScope = `i.tenant_id=@tenant AND i.knowledge_base_id=ANY(@libraries) AND i.is_enabled
	AND (cardinality(@documents::text[])=0 OR i.knowledge_id=ANY(@documents))
	AND EXISTS (SELECT 1 FROM kb_documents d
		WHERE d.tenant_id=i.tenant_id AND d.library_id=i.knowledge_base_id AND d.id=i.knowledge_id AND d.active
			AND (cardinality(@tags::text[])=0 OR d.tags && @tags))`

func (s Knowledge) Keyword(ctx context.Context, scope kb.Scope, query string, limit int) ([]kb.Candidate, error) {
	args := scopeArgs(scope)
	args["query"], args["limit"] = query, limit
	if terms := kb.ExactQueryTerms(query); len(terms) > 0 {
		exactArgs := scopeArgs(scope)
		exactArgs["terms"], exactArgs["limit"] = terms, limit
		exact, err := recall(ctx, s.Pool, `SELECT i.chunk_id,1::double precision AS score
			FROM kb_index_entries i WHERE i.source_type='chunk' AND i.exact_terms && @terms AND `+entryScope+
			` ORDER BY i.id LIMIT @limit`, exactArgs, "exact")
		if err != nil || len(exact) == limit {
			return exact, err
		}
		keyword, err := keywordRecall(ctx, s.Pool, args)
		if len(exact) == 0 {
			return keyword, err
		}
		seen := make(map[string]bool, len(exact))
		for _, hit := range exact {
			seen[hit.ChunkID] = true
		}
		for _, hit := range keyword {
			if !seen[hit.ChunkID] {
				exact = append(exact, hit)
			}
			if len(exact) == limit {
				break
			}
		}
		return exact, nil
	}
	return keywordRecall(ctx, s.Pool, args)
}

func keywordRecall(ctx context.Context, pool recallReader, args pgx.NamedArgs) ([]kb.Candidate, error) {
	return recall(ctx, pool, `SELECT i.chunk_id,paradedb.score(i.id)::double precision AS score
		FROM kb_index_entries i WHERE i.content ||| @query AND `+entryScope+
		` ORDER BY score DESC,i.id LIMIT @limit`, args, "keyword")
}

func (s Knowledge) Vector(ctx context.Context, scope kb.Scope, vector []float32, limit int, threshold float64) ([]kb.Candidate, error) {
	args := scopeArgs(scope)
	args["distance_threshold"] = 1 - threshold
	args["embedding"], args["limit"], args["candidate_limit"] = vectorLiteral(vector), limit, min(500, max(limit, min(200, max(100, limit*2))))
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
		SELECT chunk_id,1-distance FROM neighbors WHERE distance <= @distance_threshold
		ORDER BY distance,id LIMIT @limit`, args, "vector")
	if err != nil {
		return nil, err
	}
	return hits, tx.Commit(ctx)
}

type recallReader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func recall(ctx context.Context, db recallReader, statement string, args pgx.NamedArgs, kind string) ([]kb.Candidate, error) {
	rows, err := db.Query(ctx, statement, args)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []kb.Candidate
	for rows.Next() {
		hit := kb.Candidate{Kind: kind}
		if err := rows.Scan(&hit.ChunkID, &hit.Score); err != nil {
			return nil, err
		}
		hits = append(hits, hit)
	}
	return hits, rows.Err()
}
