package postgres

import (
	"context"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"superknowledge/internal/kb"
)

func (s Knowledge) LibraryEmbeddingModel(ctx context.Context, tenant, library string) (string, error) {
	var model string
	err := s.Pool.QueryRow(ctx, "SELECT embedding_model FROM kb_libraries WHERE tenant_id=$1 AND id=$2", tenant, library).Scan(&model)
	return model, err
}

func (s Knowledge) EnsureLibrary(ctx context.Context, tenant string, library kb.Library) error {
	tag, err := s.Pool.Exec(ctx, `
		INSERT INTO kb_libraries (tenant_id,id,name,keyword_enabled,embedding_model)
		VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (tenant_id,id) DO UPDATE SET name=excluded.name
		WHERE kb_libraries.keyword_enabled=excluded.keyword_enabled
			AND kb_libraries.embedding_model=excluded.embedding_model`,
		tenant, library.ID, library.Name, library.Keyword, library.EmbeddingModel)
	if err == nil && tag.RowsAffected() == 0 {
		return errors.New("changing an existing library's index configuration requires rebuilding that library")
	}
	return err
}

func (s Knowledge) Publish(ctx context.Context, tenant string, document kb.Document, version, model string, chunks []kb.Chunk, entries []kb.IndexEntry) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// The document upsert serializes concurrent publications of the same document.
	if _, err := tx.Exec(ctx, `INSERT INTO kb_documents (tenant_id,library_id,id,current_version,tags)
		VALUES ($1,$2,$3,$4,$5) ON CONFLICT (tenant_id,library_id,id) DO UPDATE
		SET current_version=excluded.current_version,tags=excluded.tags,active=true`,
		tenant, document.Library, document.ID, version, nonNil(document.Tags)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE kb_index_entries SET is_enabled=false
		WHERE tenant_id=$1 AND knowledge_base_id=$2 AND knowledge_id=$3 AND is_enabled`,
		tenant, document.Library, document.ID); err != nil {
		return err
	}
	batch := &pgx.Batch{}
	if book := document.Workbook; book != nil {
		batch.Queue(`INSERT INTO kb_workbooks (tenant_id,library_id,document_id,version,filename,header_row,content)
			VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`,
			tenant, document.Library, document.ID, version, book.Filename, book.HeaderRow, book.Content)
	}
	for _, chunk := range chunks {
		batch.Queue(`INSERT INTO kb_chunks
			(tenant_id,id,library_id,document_id,version,ordinal,title,section,body,start_line,end_line,sheet,source_rows)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,coalesce($13::integer[],'{}')) ON CONFLICT (tenant_id,id) DO NOTHING`,
			tenant, chunk.ID, chunk.Library, chunk.Document, chunk.Version, chunk.Ordinal, chunk.Title,
			chunk.Section, chunk.Body, chunk.StartLine, chunk.EndLine, chunk.Sheet, chunk.Rows)
	}
	for _, entry := range entries {
		var embedding any
		if len(entry.Vector) > 0 {
			embedding = vectorLiteral(entry.Vector)
		}
		batch.Queue(`INSERT INTO kb_index_entries
			(tenant_id,knowledge_base_id,knowledge_id,chunk_id,source_id,source_type,content,embedding,embedding_model,exact_terms)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8::text::vector,$9,$10)
			ON CONFLICT (tenant_id,source_id,source_type) DO UPDATE SET
			content=excluded.content,embedding=excluded.embedding,exact_terms=excluded.exact_terms,is_enabled=true`,
			tenant, document.Library, document.ID, entry.ChunkID, entry.SourceID, entry.SourceType, entry.Text, embedding, model, nonNil(entry.ExactTerms))
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("publish chunks and index rows: %w", err)
	}
	return tx.Commit(ctx)
}
