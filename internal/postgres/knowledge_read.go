package postgres

import (
	"context"
	"errors"
	"fmt"
	"superknowledge/internal/kb"

	"github.com/jackc/pgx/v5"
)

const docJoin = `JOIN kb_documents d ON d.tenant_id=c.tenant_id AND d.library_id=c.library_id AND d.id=c.document_id`
const chunkColumns = `c.id,c.library_id,c.document_id,c.version,c.title,c.section,c.body,c.ordinal,c.start_line,c.end_line,c.sheet,c.source_rows,c.word_meta,c.pdf_meta`
const chunkScope = `c.tenant_id=@tenant AND c.library_id=ANY(@libraries) AND d.active
	AND (cardinality(@documents::text[])=0 OR c.document_id=ANY(@documents))
	AND (cardinality(@tags::text[])=0 OR d.tags && @tags)`

func (s Knowledge) Chunk(ctx context.Context, scope kb.Scope, id string, current bool) (kb.Chunk, error) {
	args := scopeArgs(scope)
	args["id"] = id
	query := "SELECT " + chunkColumns + " FROM kb_chunks c " + docJoin + " WHERE " + chunkScope + " AND c.id=@id"
	if current {
		query += " AND d.current_version=c.version"
	}
	var chunk kb.Chunk
	err := scanChunk(s.Pool.QueryRow(ctx, query, args), &chunk)
	if errors.Is(err, pgx.ErrNoRows) {
		err = kb.ErrForbidden
	}
	return chunk, err
}

func (s Knowledge) AdjacentChunks(ctx context.Context, scope kb.Scope, focus kb.Chunk, adjacent int) ([]kb.Chunk, error) {
	args := scopeArgs(scope)
	args["library"], args["document"], args["version"] = focus.Library, focus.Document, focus.Version
	args["start"], args["end"] = focus.Ordinal-adjacent, focus.Ordinal+adjacent
	return s.readChunks(ctx, args, `c.library_id=@library AND c.document_id=@document AND c.version=@version
		AND c.ordinal BETWEEN @start AND @end AND d.current_version=c.version ORDER BY c.ordinal`)
}

func (s Knowledge) ReadDocument(ctx context.Context, scope kb.Scope, ref kb.DocumentRef, request kb.ReadArgs) ([]kb.Chunk, error) {
	args := scopeArgs(scope)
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

func (s Knowledge) readChunks(ctx context.Context, args pgx.NamedArgs, where string) ([]kb.Chunk, error) {
	rows, err := s.Pool.Query(ctx, "SELECT "+chunkColumns+" FROM kb_chunks c "+docJoin+" WHERE "+chunkScope+" AND "+where, args)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	chunks := []kb.Chunk{}
	for rows.Next() {
		var chunk kb.Chunk
		if err := scanChunk(rows, &chunk); err != nil {
			return nil, fmt.Errorf("read chunk: %w", err)
		}
		chunks = append(chunks, chunk)
	}
	return chunks, rows.Err()
}

func (s Knowledge) Workbook(ctx context.Context, scope kb.Scope, chunk kb.Chunk) (kb.Workbook, error) {
	args := scopeArgs(scope)
	args["id"] = chunk.ID
	var book kb.Workbook
	err := s.Pool.QueryRow(ctx, `SELECT w.filename,w.header_row,w.content
		FROM kb_chunks c `+docJoin+` JOIN kb_workbooks w ON w.tenant_id=c.tenant_id
			AND w.library_id=c.library_id AND w.document_id=c.document_id AND w.version=c.version
		WHERE `+chunkScope+` AND c.id=@id`, args).Scan(&book.Filename, &book.HeaderRow, &book.Content)
	if errors.Is(err, pgx.ErrNoRows) {
		err = kb.ErrForbidden
	}
	return book, err
}

type scanner interface{ Scan(...any) error }

func scanChunk(row scanner, chunk *kb.Chunk) error {
	return row.Scan(&chunk.ID, &chunk.Library, &chunk.Document, &chunk.Version, &chunk.Title, &chunk.Section,
		&chunk.Body, &chunk.Ordinal, &chunk.StartLine, &chunk.EndLine, &chunk.Sheet, &chunk.Rows, &chunk.Word, &chunk.PDF)
}

func (s Knowledge) WordSource(ctx context.Context, scope kb.Scope, chunk kb.Chunk) (kb.WordFile, error) {
	args := scopeArgs(scope)
	args["id"] = chunk.ID
	var file kb.WordFile
	err := s.Pool.QueryRow(ctx, `SELECT w.filename,w.content,w.docx,w.figures,w.warnings,w.flows
		FROM kb_chunks c `+docJoin+` JOIN kb_word_files w ON w.tenant_id=c.tenant_id
			AND w.library_id=c.library_id AND w.document_id=c.document_id AND w.version=c.version
		WHERE `+chunkScope+` AND c.id=@id`, args).Scan(&file.Filename, &file.Content, &file.DOCX, &file.Figures, &file.Warnings, &file.Flows)
	if errors.Is(err, pgx.ErrNoRows) {
		err = kb.ErrForbidden
	}
	return file, err
}

// CompatibleWordRegions restores original-image highlighting on historical citations only
// when the current version stores the same Word file, embedded part and rendered preview.
func (s Knowledge) CompatibleWordRegions(ctx context.Context, scope kb.Scope, chunk kb.Chunk, figure int) (map[string][4]float64, error) {
	args := scopeArgs(scope)
	args["id"], args["figure"] = chunk.ID, figure
	var regions map[string][4]float64
	err := s.Pool.QueryRow(ctx, `SELECT newFigure.value->'preview_regions'
		FROM kb_chunks c `+docJoin+`
		JOIN kb_word_files old ON (old.tenant_id,old.library_id,old.document_id,old.version)
			=(c.tenant_id,c.library_id,c.document_id,c.version)
		JOIN kb_word_files fresh ON (fresh.tenant_id,fresh.library_id,fresh.document_id,fresh.version)
			=(c.tenant_id,c.library_id,c.document_id,d.current_version)
		CROSS JOIN LATERAL jsonb_array_elements(old.figures) oldFigure
		CROSS JOIN LATERAL jsonb_array_elements(fresh.figures) newFigure
		WHERE `+chunkScope+` AND c.id=@id AND c.version<>d.current_version
			AND old.content=fresh.content
			AND oldFigure.value->'index'=to_jsonb(@figure::int)
			AND oldFigure.value->'index'=newFigure.value->'index'
			AND oldFigure.value->'part'=newFigure.value->'part'
			AND oldFigure.value->'preview_png'=newFigure.value->'preview_png'
			AND newFigure.value ? 'preview_regions' LIMIT 1`, args).Scan(&regions)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return regions, err
}

func (s Knowledge) WordTableChunks(ctx context.Context, scope kb.Scope, chunk kb.Chunk) ([]kb.Chunk, error) {
	args := scopeArgs(scope)
	args["library"], args["document"], args["version"] = chunk.Library, chunk.Document, chunk.Version
	args["table"] = chunk.Word.Table
	return s.readChunks(ctx, args, `c.library_id=@library AND c.document_id=@document AND c.version=@version
		AND d.current_version=c.version AND (c.word_meta->>'table_id')::int=@table
		AND NOT (c.word_meta ? 'figure_id') AND c.word_meta->>'type'<>'table_summary'
		ORDER BY c.ordinal LIMIT 101`)
}

func (s Knowledge) WordFigureChunks(ctx context.Context, scope kb.Scope, chunk kb.Chunk) ([]kb.Chunk, error) {
	args := scopeArgs(scope)
	args["library"], args["document"], args["version"] = chunk.Library, chunk.Document, chunk.Version
	args["figure"] = chunk.Word.Figure
	return s.readChunks(ctx, args, `c.library_id=@library AND c.document_id=@document AND c.version=@version
		AND d.current_version=c.version AND (c.word_meta->>'figure_id')::int=@figure
		ORDER BY c.ordinal LIMIT 101`)
}

func (s Knowledge) CurrentChunks(ctx context.Context, scope kb.Scope, ids []string) ([]kb.Chunk, error) {
	args := scopeArgs(scope)
	args["ids"] = ids
	return s.readChunks(ctx, args, "c.id=ANY(@ids) AND d.current_version=c.version")
}
