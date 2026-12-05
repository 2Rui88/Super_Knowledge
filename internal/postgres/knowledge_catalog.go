package postgres

import (
	"context"

	"superknowledge/internal/kb"
)

func (s Knowledge) CatalogDocuments(ctx context.Context, scope kb.Scope, library string, offset, limit int) ([]kb.CatalogDocument, error) {
	args := scopeArgs(scope)
	args["library"], args["offset"], args["limit"] = library, offset, limit
	rows, err := s.Pool.Query(ctx, `
		WITH latest_upload AS (
			SELECT DISTINCT ON (u.document) u.document, u.format, u.filename, j.state, j.created_at
			FROM kb_uploads u JOIN sk_jobs j ON j.id=u.root_id AND j.tenant=u.tenant
			WHERE u.tenant=@tenant AND u.library=@library
			ORDER BY u.document,u.seq DESC
		), published AS (
			SELECT id,current_version,tags FROM kb_documents
			WHERE tenant_id=@tenant AND library_id=@library AND active
		), catalog AS (
			SELECT coalesce(d.id,u.document) AS id, coalesce(d.current_version,'') AS version,
				u.format,u.filename,coalesce(u.state,'done') AS state,u.created_at
			FROM published d FULL JOIN latest_upload u ON d.id=u.document
			WHERE (cardinality(@documents::text[])=0 OR coalesce(d.id,u.document)=ANY(@documents))
				AND (cardinality(@tags::text[])=0 OR d.tags && @tags)
			ORDER BY u.created_at DESC NULLS LAST,coalesce(d.id,u.document)
			OFFSET @offset LIMIT @limit
		)
		SELECT d.id,coalesce(c.title,d.id),
			coalesce(nullif(d.filename,''),w.filename,x.filename,p.filename,''),
			coalesce(d.format,CASE WHEN w.filename IS NOT NULL THEN 'word'
				WHEN x.filename IS NOT NULL THEN 'excel' WHEN p.filename IS NOT NULL THEN 'pdf' ELSE 'markdown' END),
			d.version,c.total,d.state,d.created_at
		FROM catalog d
		LEFT JOIN kb_word_files w ON w.tenant_id=@tenant AND w.library_id=@library
			AND w.document_id=d.id AND w.version=d.version
		LEFT JOIN kb_workbooks x ON x.tenant_id=@tenant AND x.library_id=@library
			AND x.document_id=d.id AND x.version=d.version
		LEFT JOIN LATERAL (
			SELECT filename FROM kb_pdf_files WHERE tenant=@tenant AND library=@library
				AND source_id=d.id AND version=d.version AND published_at IS NOT NULL
			ORDER BY published_at DESC,document DESC LIMIT 1
		) p ON true
		CROSS JOIN LATERAL (
			SELECT min(title) AS title, count(*) AS total FROM kb_chunks
			WHERE tenant_id=@tenant AND library_id=@library AND document_id=d.id AND version=d.version
		) c
		ORDER BY d.created_at DESC NULLS LAST,d.id`, args)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	documents := make([]kb.CatalogDocument, 0)
	for rows.Next() {
		var doc kb.CatalogDocument
		if err := rows.Scan(&doc.ID, &doc.Title, &doc.Filename, &doc.Format, &doc.Version,
			&doc.ChunkCount, &doc.State, &doc.UploadedAt); err != nil {
			return nil, err
		}
		documents = append(documents, doc)
	}
	return documents, rows.Err()
}
