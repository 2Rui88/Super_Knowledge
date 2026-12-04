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
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		return s.PublishTx(ctx, tx, tenant, document, version, model, chunks, entries)
	})
}

func (s Knowledge) PublishTx(ctx context.Context, tx pgx.Tx, tenant string, document kb.Document, version, model string, chunks []kb.Chunk, entries []kb.IndexEntry) error {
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
	if file := document.Word; file != nil {
		tag, err := tx.Exec(ctx, `INSERT INTO kb_word_files
			(tenant_id,library_id,document_id,version,filename,content,docx,figures,warnings,flows)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9::jsonb,$10::jsonb) ON CONFLICT DO NOTHING`,
			tenant, document.Library, document.ID, version, file.Filename, file.Content, file.DOCX,
			nonNil(file.Figures), nonNil(file.Warnings), nonNil(file.Flows))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			// Keep the first publication's generated content and offsets together.
			_, err = tx.Exec(ctx, `UPDATE kb_index_entries i SET is_enabled=true FROM kb_chunks c
				WHERE i.tenant_id=c.tenant_id AND i.chunk_id=c.id AND c.tenant_id=$1
				AND c.library_id=$2 AND c.document_id=$3 AND c.version=$4`, tenant, document.Library, document.ID, version)
			if err != nil {
				return err
			}
			return nil
		}
	}
	if book := document.Workbook; book != nil {
		batch.Queue(`INSERT INTO kb_workbooks (tenant_id,library_id,document_id,version,filename,header_row,content)
			VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING`,
			tenant, document.Library, document.ID, version, book.Filename, book.HeaderRow, book.Content)
	}
	for _, chunk := range chunks {
		batch.Queue(`INSERT INTO kb_chunks
			(tenant_id,id,library_id,document_id,version,ordinal,title,section,body,start_line,end_line,sheet,source_rows,word_meta)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,coalesce($13::integer[],'{}'),$14::jsonb) ON CONFLICT (tenant_id,id) DO NOTHING`,
			tenant, chunk.ID, chunk.Library, chunk.Document, chunk.Version, chunk.Ordinal, chunk.Title,
			chunk.Section, chunk.Body, chunk.StartLine, chunk.EndLine, chunk.Sheet, chunk.Rows, chunk.Word)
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
	return nil
}
