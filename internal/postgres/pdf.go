package postgres

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"superknowledge/internal/kb"
)

func (s Knowledge) QueuePDF(ctx context.Context, tenant, library, name string, data []byte) (kb.PDFStatus, error) {
	var status kb.PDFStatus
	if len(data) > kb.MaxPDFBytes || !bytes.HasPrefix(data, []byte("%PDF-")) {
		return status, kb.ErrInvalidPDF
	}
	id := fmt.Sprintf("pdf-%x", md5.Sum(data))
	version := fmt.Sprintf("%x", sha256.Sum256(data))
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return status, err
	}
	defer tx.Rollback(ctx)
	sourceID := fmt.Sprintf("pdf-file-%x", sha256.Sum256([]byte(name)))
	// Serialize upload decisions for the same contents, including renamed duplicates.
	_, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", tenant+"/"+library+"/"+id)
	if err != nil {
		return status, err
	}
	var saved string
	err = tx.QueryRow(ctx, "SELECT version,source_id FROM kb_pdf_files WHERE tenant=$1 AND library=$2 AND document=$3", tenant, library, id).Scan(&saved, &sourceID)
	fresh := errors.Is(err, pgx.ErrNoRows)
	if !fresh && err != nil {
		return status, err
	}
	if !fresh && saved != version {
		return status, kb.ErrInvalidPDF
	}
	_, err = tx.Exec(ctx, `INSERT INTO kb_documents(tenant_id,library_id,id,current_version) VALUES($1,$2,$3,$4)
 ON CONFLICT(tenant_id,library_id,id) DO UPDATE SET current_version=excluded.current_version`, tenant, library, sourceID, version)
	if err != nil {
		return status, err
	}
	_, err = tx.Exec(ctx, `UPDATE kb_index_entries i SET is_enabled=(c.version=$4) FROM kb_chunks c
 WHERE i.tenant_id=$1 AND i.knowledge_base_id=$2 AND i.knowledge_id=$3 AND c.tenant_id=i.tenant_id AND c.id=i.chunk_id
 AND i.is_enabled IS DISTINCT FROM (c.version=$4)`, tenant, library, sourceID, version)
	if err != nil {
		return status, err
	}
	if fresh {
		_, err = tx.Exec(ctx, `INSERT INTO kb_pdf_files(tenant,library,document,filename,version,content,source_id) VALUES($1,$2,$3,$4,$5,$6,$7)`, tenant, library, id, name, version, data, sourceID)
		if err != nil {
			return status, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO kb_pdf_tasks(tenant,library,document,page,kind) VALUES($1,$2,$3,1,'page')`, tenant, library, id)
	} else {
		_, err = tx.Exec(ctx, `UPDATE kb_pdf_tasks SET state='pending',error='' WHERE tenant=$1 AND library=$2 AND document=$3 AND state='failed'`, tenant, library, id)
	}
	if err != nil {
		return status, err
	}
	if err = tx.Commit(ctx); err != nil {
		return status, err
	}
	return s.PDFStatus(ctx, tenant, library, id)
}

func (s Knowledge) PDFStatus(ctx context.Context, tenant, library, id string) (kb.PDFStatus, error) {
	out := kb.PDFStatus{Document: id}
	err := s.Pool.QueryRow(ctx, `SELECT count(*) FILTER(WHERE state='pending' AND kind='page'),
 count(*) FILTER(WHERE state='done'),count(*) FILTER(WHERE state='failed'),
 count(*) FILTER(WHERE state='pending' AND kind<>'page'),coalesce(sum(chunks),0),coalesce(max(nullif(error,'')),'')
 FROM kb_pdf_tasks WHERE tenant=$1 AND library=$2 AND document=$3 GROUP BY document`, tenant, library, id).Scan(&out.Pending, &out.Done, &out.Failed, &out.Waiting, &out.Chunks, &out.Error)
	if errors.Is(err, pgx.ErrNoRows) {
		err = kb.ErrForbidden
	}
	return out, err
}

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
 JOIN kb_pdf_files f ON (f.tenant,f.library,f.source_id,f.version)=(c.tenant_id,c.library_id,c.document_id,c.version)
 WHERE `+chunkScope+` AND c.id=@id`, args).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		err = kb.ErrForbidden
	}
	return data, err
}

// A task holds only its own row lock during extraction. A stopped worker
// rolls back its claim; output, follow-up tasks and completion commit together.
func (s Knowledge) ProcessPDFTask(ctx context.Context, vision bool, process func(context.Context, kb.PDFTask) (kb.PDFOutput, error)) (bool, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	var sourceID string
	var t kb.PDFTask
	err = tx.QueryRow(ctx, `SELECT j.id,j.tenant,j.library,j.document,j.page,j.kind,j.box,
 CASE WHEN j.kind='page' THEN f.content ELSE j.jpeg END,f.filename,f.version,l.embedding_model,f.source_id
 FROM kb_pdf_tasks j JOIN kb_pdf_files f USING(tenant,library,document)
 JOIN kb_libraries l ON l.id=j.library AND l.tenant_id=j.tenant
 WHERE j.state='pending' AND (j.kind='page' OR $1)
 ORDER BY (j.kind='page') DESC,j.id LIMIT 1 FOR UPDATE OF j SKIP LOCKED`, vision).Scan(&t.ID, &t.Tenant, &t.Library, &t.Document, &t.Page, &t.Kind, &t.Box, &t.Data, &t.Filename, &t.Version, &t.Model, &sourceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	timeout, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	out, err := process(timeout, t)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		reason := "页面解析或索引失败"
		if t.Kind != "page" {
			reason = "视觉识别或索引失败"
		}
		_, saveErr := tx.Exec(ctx, `UPDATE kb_pdf_tasks SET state='failed',error=$2 WHERE id=$1`, t.ID, fmt.Sprintf("第 %d 页：%s", t.Page, reason))
		if saveErr != nil {
			return false, saveErr
		}
		if saveErr = tx.Commit(ctx); saveErr != nil {
			return false, saveErr
		}
		return true, fmt.Errorf("PDF page %d (%s): %w", t.Page, t.Kind, err)
	}
	if t.Kind == "page" && t.Page == 1 {
		_, err = tx.Exec(ctx, `INSERT INTO kb_pdf_tasks(tenant,library,document,page,kind) SELECT $1,$2,$3,n,'page' FROM generate_series(2,$4::int)n`, t.Tenant, t.Library, t.Document, out.Pages)
		if err != nil {
			return false, err
		}
	}
	for _, a := range out.Assets {
		_, err = tx.Exec(ctx, `INSERT INTO kb_pdf_tasks(tenant,library,document,page,kind,box,jpeg)VALUES($1,$2,$3,$4,$5,$6,$7)`, t.Tenant, t.Library, t.Document, t.Page, a.Kind, a.Box, a.JPEG)
		if err != nil {
			return false, err
		}
	}
	// Serialize ordinal allocation across independent page and image tasks.
	var next int
	err = tx.QueryRow(ctx, `UPDATE kb_pdf_files SET chunk_count=chunk_count+$4 WHERE tenant=$1 AND library=$2 AND document=$3 RETURNING chunk_count-$4`, t.Tenant, t.Library, t.Document, len(out.Pieces)).Scan(&next)
	if err != nil {
		return false, err
	}
	var enabled bool
	err = tx.QueryRow(ctx, "SELECT current_version=$4 FROM kb_documents WHERE tenant_id=$1 AND library_id=$2 AND id=$3 FOR SHARE", t.Tenant, t.Library, sourceID, t.Version).Scan(&enabled)
	if err != nil {
		return false, err
	}
	for i, p := range out.Pieces {
		ordinal := next + i + 1
		id := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%d", t.Version, t.ID, i))))
		section := fmt.Sprintf("第 %d 页", t.Page)
		_, err = tx.Exec(ctx, `INSERT INTO kb_chunks(tenant_id,id,library_id,document_id,version,ordinal,title,section,body,start_line,end_line,pdf_meta)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$10,$11)`, t.Tenant, id, t.Library, sourceID, t.Version, ordinal, t.Filename, section, p.Body, t.Page, p.Location)
		if err != nil {
			return false, err
		}
		var vector any
		if len(p.Vector) > 0 {
			vector = vectorLiteral(p.Vector)
		}
		_, err = tx.Exec(ctx, `INSERT INTO kb_index_entries(tenant_id,knowledge_base_id,knowledge_id,chunk_id,source_id,source_type,content,embedding,embedding_model,exact_terms,is_enabled)VALUES($1,$2,$3,$4,$4,'chunk',$5,$6::text::vector,$7,$8,$9)`, t.Tenant, t.Library, sourceID, id, t.Filename+"\n"+section+"\n"+p.Body, vector, t.Model, nonNil(kb.ExactQueryTerms(p.Body)), enabled)
		if err != nil {
			return false, err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE kb_pdf_tasks SET state='done',chunks=$2 WHERE id=$1`, t.ID, len(out.Pieces))
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
