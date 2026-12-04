package postgres

import (
	"context"
	"crypto/sha256"
	"fmt"

	"github.com/jackc/pgx/v5"

	"superknowledge/internal/kb"
)

func (s Knowledge) StagePDF(ctx context.Context, tx pgx.Tx, tenant, library, document, file, version, filename string, content []byte) error {
	if _, err := tx.Exec(ctx, `INSERT INTO kb_documents(tenant_id,library_id,id,current_version,active) VALUES($1,$2,$3,'',false)
  ON CONFLICT DO NOTHING`, tenant, library, document); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO kb_pdf_files(tenant,library,document,filename,version,content,source_id)
  VALUES($1,$2,$3,$4,$5,$6,$7)`, tenant, library, file, filename, version, content, document)
	return err
}

func (s Knowledge) WritePDF(ctx context.Context, tx pgx.Tx, tenant, library, document, file, version, title, model, key string, page int, pieces []kb.PDFPiece, enabled bool) error {
	var ordinal int
	if err := tx.QueryRow(ctx, `SELECT coalesce(max(ordinal),0) FROM kb_chunks
  WHERE tenant_id=$1 AND library_id=$2 AND document_id=$3 AND version=$4`, tenant, library, document, version).Scan(&ordinal); err != nil {
		return err
	}
	section := fmt.Sprintf("第 %d 页", page)
	for i, p := range pieces {
		id := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%s/%s/%d", library, document, version, key, i))))
		tag, err := tx.Exec(ctx, `INSERT INTO kb_chunks(tenant_id,id,library_id,document_id,version,ordinal,title,section,body,start_line,end_line,pdf_meta)
   VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$10,$11) ON CONFLICT(tenant_id,id) DO NOTHING`,
			tenant, id, library, document, version, ordinal+1, title, section, p.Body, page, p.Location)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			continue
		}
		ordinal++
		var vector any
		if len(p.Vector) > 0 {
			vector = vectorLiteral(p.Vector)
		}
		_, err = tx.Exec(ctx, `INSERT INTO kb_index_entries(tenant_id,knowledge_base_id,knowledge_id,chunk_id,source_id,source_type,content,embedding,embedding_model,exact_terms,is_enabled)
   VALUES($1,$2,$3,$4,$4,'chunk',$5,$6::text::vector,$7,$8,$9)`, tenant, library, document, id, title+"\n"+section+"\n"+p.Body, vector, model, nonNil(kb.ExactQueryTerms(p.Body)), enabled)
		if err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE kb_pdf_files SET chunk_count=(SELECT count(*) FROM kb_chunks
  WHERE tenant_id=$1 AND library_id=$2 AND document_id=$4 AND version=$5)
  WHERE tenant=$1 AND library=$2 AND document=$3`, tenant, library, file, document, version)
	return err
}

func (s Knowledge) PublishPDF(ctx context.Context, tx pgx.Tx, tenant, library, document, version string) error {
	if _, err := tx.Exec(ctx, `UPDATE kb_documents SET current_version=$4,active=true WHERE tenant_id=$1 AND library_id=$2 AND id=$3`, tenant, library, document, version); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE kb_pdf_files SET published_at=now()
		WHERE tenant=$1 AND library=$2 AND source_id=$3 AND version=$4 AND published_at IS NULL`,
		tenant, library, document, version); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE kb_index_entries i SET is_enabled=(c.version=$4) FROM kb_chunks c
  WHERE i.tenant_id=$1 AND i.knowledge_base_id=$2 AND i.knowledge_id=$3 AND c.tenant_id=i.tenant_id AND c.id=i.chunk_id
  AND i.is_enabled IS DISTINCT FROM (c.version=$4)`, tenant, library, document, version)
	return err
}

func (s Knowledge) DiscardPDF(ctx context.Context, tx pgx.Tx, upload string) error {
	const unpublished = `SELECT c.tenant_id,c.id FROM kb_chunks c,kb_uploads u,kb_pdf_files f,kb_documents d
  WHERE u.id=$1 AND (f.tenant,f.library,f.document)=(u.tenant,u.library,u.pdf_file)
  AND (d.tenant_id,d.library_id,d.id)=(u.tenant,u.library,u.document)
  AND (c.tenant_id,c.library_id,c.document_id,c.version)=(u.tenant,u.library,u.document,f.version)
  AND d.current_version<>f.version
  AND NOT EXISTS (SELECT 1 FROM kb_pdf_files published WHERE
   (published.tenant,published.library,published.source_id,published.version)=(f.tenant,f.library,f.source_id,f.version)
   AND published.published_at IS NOT NULL)
  AND NOT EXISTS (SELECT 1 FROM kb_uploads newer WHERE
   (newer.tenant,newer.library,newer.document)=(u.tenant,u.library,u.document) AND newer.seq>u.seq AND newer.content_hash=u.content_hash)`
	if _, err := tx.Exec(ctx, `DELETE FROM kb_index_entries WHERE (tenant_id,chunk_id) IN (`+unpublished+`)`, upload); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM kb_chunks WHERE (tenant_id,id) IN (`+unpublished+`)`, upload)
	return err
}
