package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"superknowledge/internal/kb"
)

func (s Knowledge) PDFUploadOriginal(ctx context.Context, tenant, library, id string) ([]byte, error) {
	var data []byte
	err := s.Pool.QueryRow(ctx, `SELECT f.content FROM kb_pdf_files f JOIN kb_documents d
 ON (d.tenant_id,d.library_id,d.id)=(f.tenant,f.library,f.source_id)
 WHERE f.tenant=$1 AND f.library=$2 AND f.document=$3 AND d.active`, tenant, library, id).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		err = kb.ErrForbidden
	}
	return data, err
}

func (s Knowledge) PDFOriginal(ctx context.Context, scope kb.Scope, chunkID string) ([]byte, error) {
	args := scopeArgs(scope)
	args["id"] = chunkID
	var data []byte
	err := s.Pool.QueryRow(ctx, `SELECT f.content FROM kb_chunks c `+docJoin+`
 JOIN LATERAL (SELECT content FROM kb_pdf_files WHERE (tenant,library,source_id,version)=(c.tenant_id,c.library_id,c.document_id,c.version) LIMIT 1) f ON true
 WHERE `+chunkScope+` AND c.id=@id`, args).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		err = kb.ErrForbidden
	}
	return data, err
}
