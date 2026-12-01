package kb

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

const docJoin = `JOIN kb_documents d ON d.tenant_id=c.tenant_id AND d.library_id=c.library_id AND d.id=c.document_id`
const chunkColumns = `c.id,c.library_id,c.document_id,c.version,c.title,c.section,c.body,c.ordinal,c.start_line,c.end_line`
const chunkScope = `c.tenant_id=@tenant AND c.library_id=ANY(@libraries) AND d.active
	AND (cardinality(@documents::text[])=0 OR c.document_id=ANY(@documents))
	AND (cardinality(@tags::text[])=0 OR d.tags && @tags)`

type DocumentRef struct {
	Library  string
	Document string
	Version  string
}

type ReadArgs struct {
	Context int
	Offset  int
	Limit   int
	Query   string
	Regex   bool
}

func (s Store) Chunk(ctx context.Context, scope Scope, id string, current bool) (Chunk, error) {
	args := scope.filters()
	args["id"] = id
	query := "SELECT " + chunkColumns + " FROM kb_chunks c " + docJoin + " WHERE " + chunkScope + " AND c.id=@id"
	if current {
		query += " AND d.current_version=c.version"
	}
	var chunk Chunk
	err := scanChunk(s.Pool.QueryRow(ctx, query, args), &chunk)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrForbidden
	}
	return chunk, err
}

func (s Store) ReadAround(ctx context.Context, scope Scope, id string, adjacent int) ([]Chunk, error) {
	if adjacent < 0 || adjacent > 5 {
		return nil, errors.New("context must be from 0 to 5")
	}
	focus, err := s.Chunk(ctx, scope, id, true)
	if err != nil {
		return nil, err
	}
	args := scope.filters()
	args["library"], args["document"], args["version"] = focus.Library, focus.Document, focus.Version
	args["start"], args["end"] = focus.Ordinal-adjacent, focus.Ordinal+adjacent
	return s.readChunks(ctx, args, `c.library_id=@library AND c.document_id=@document AND c.version=@version
		AND c.ordinal BETWEEN @start AND @end AND d.current_version=c.version ORDER BY c.ordinal`)
}

func (s Store) ReadDocument(ctx context.Context, scope Scope, ref DocumentRef, request ReadArgs) ([]Chunk, error) {
	if request.Offset < 0 || request.Limit < 0 || request.Limit > 100 {
		return nil, errors.New("invalid document pagination")
	}
	if request.Limit == 0 {
		request.Limit = 20
	}
	args := scope.filters()
	args["library"], args["document"], args["version"] = ref.Library, ref.Document, ref.Version
	args["offset"], args["limit"], args["query"] = request.Offset, request.Limit, request.Query
	where := "c.library_id=@library AND c.document_id=@document AND c.version=@version AND d.current_version=c.version"
	if request.Query != "" {
		if request.Regex {
			where += " AND c.body ~* @query"
		} else {
			where += " AND strpos(lower(c.body),lower(@query))>0"
		}
	}
	return s.readChunks(ctx, args, where+" ORDER BY c.ordinal OFFSET @offset LIMIT @limit")
}

func (s Store) readChunks(ctx context.Context, args pgx.NamedArgs, where string) ([]Chunk, error) {
	rows, err := s.Pool.Query(ctx, "SELECT "+chunkColumns+" FROM kb_chunks c "+docJoin+" WHERE "+chunkScope+" AND "+where, args)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	chunks := []Chunk{}
	for rows.Next() {
		var chunk Chunk
		if err := scanChunk(rows, &chunk); err != nil {
			return nil, fmt.Errorf("read chunk: %w", err)
		}
		chunks = append(chunks, chunk)
	}
	return chunks, rows.Err()
}

type scanner interface{ Scan(...any) error }

func scanChunk(row scanner, chunk *Chunk) error {
	return row.Scan(&chunk.ID, &chunk.Library, &chunk.Document, &chunk.Version, &chunk.Title, &chunk.Section,
		&chunk.Body, &chunk.Ordinal, &chunk.StartLine, &chunk.EndLine)
}
