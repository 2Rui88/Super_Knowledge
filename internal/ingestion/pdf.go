package ingestion

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"

	"superknowledge/internal/jobs"
	"superknowledge/internal/kb"
)

type PDFProgress struct {
	Pages         int        `json:"pages"`
	Pending       int        `json:"pending"`
	Waiting       int        `json:"waiting_vision"`
	Chunks        int        `json:"chunks"`
	FailedPages   []int      `json:"failed_pages,omitempty"`
	VisionEnabled bool       `json:"vision_enabled"`
	Retrying      int        `json:"retrying"`
	NextRetry     *time.Time `json:"next_attempt_at,omitempty"`
}

type pdfVersion struct{ id, hash string }

func (s Service) UploadPDF(ctx context.Context, tenant, library, name string, data []byte) (Status, error) {
	if len(data) > kb.MaxPDFBytes || !bytes.HasPrefix(data, []byte("%PDF-")) {
		return Status{}, kb.ErrInvalidPDF
	}
	doc := kb.Document{ID: fmt.Sprintf("pdf-file-%x", sha256.Sum256([]byte(name))), Library: library, Title: name}
	settings := s.Knowledge.Settings.PDF
	return s.upload(ctx, tenant, source{Document: doc, Type: "pdf", Filename: name, Bytes: data, PDF: &settings}, "")
}

func (s Service) stagePDFRetry(ctx context.Context, tx pgx.Tx, up source, prior jobs.Job) error {
	if prior.State != "done" {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE kb_uploads n SET retry_root=$2
		FROM kb_uploads p WHERE n.id=$1 AND p.root_id=$2 AND (p.pdf_vision OR NOT $3)`, up.ID, prior.ID, s.PDF.Vision != nil)
	return err
}

func (s Service) startPDF(ctx context.Context, j jobs.Job, up source) (jobs.Outcome, error) {
	model, err := s.Store.LibraryEmbeddingModel(ctx, j.Tenant, up.Library)
	if err != nil {
		return jobs.Outcome{}, err
	}
	var retry string
	if err := s.Queue.DB.QueryRow(ctx, "SELECT coalesce(retry_root,'') FROM kb_uploads WHERE id=$1", up.ID).Scan(&retry); err != nil {
		return jobs.Outcome{}, err
	}
	if retry != "" {
		return s.retryPDF(ctx, j, up, retry)
	}
	v := pdfVersion{id: up.ID, hash: fmt.Sprintf("pdf-v2-%x%s", sha256.Sum256(up.Bytes), up.PDF.LayoutSuffix())}
	out, err := s.PDF.Process(ctx, kb.PDFTask{Kind: "page", Page: 1, Data: up.Bytes, Model: model}, *up.PDF)
	if err != nil {
		return jobs.Outcome{}, classified(err)
	}
	children := out.Pages - 1
	if s.PDF.Vision != nil {
		children += len(out.Assets)
	}
	progress := PDFProgress{Pages: out.Pages, VisionEnabled: s.PDF.Vision != nil, Chunks: len(out.Pieces)}
	if children == 0 && len(out.Pieces) == 0 {
		return jobs.Outcome{}, fmt.Errorf("PDF 无可索引内容: %w", asynq.SkipRetry)
	}
	return jobs.Outcome{Result: progress, Children: children, Write: func(ctx context.Context, tx pgx.Tx) error {
		if err := s.latest(ctx, tx, j, up); err != nil {
			return err
		}
		if err := s.Store.StagePDF(ctx, tx, j.Tenant, up.Library, up.Document.ID, v.id, v.hash, up.Filename, up.Bytes); err != nil {
			return err
		}
		if err := s.Store.WritePDF(ctx, tx, j.Tenant, up.Library, up.Document.ID, v.id, v.hash, up.Filename, model, "page:1", 1, out.Pieces, false); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE kb_uploads SET pdf_file=$2,pdf_pages=$3,pdf_vision=$4 WHERE id=$1", up.ID, v.id, out.Pages, s.PDF.Vision != nil); err != nil {
			return err
		}
		for page := 2; page <= out.Pages; page++ {
			if _, err := s.stage(ctx, tx, j.Tenant, j.Target, j.ID, jobs.PDFPage, payload{Upload: up.ID, Page: page}); err != nil {
				return err
			}
		}
		if err := s.stageAssets(ctx, tx, j, up, j.ID, 1, out.Assets); err != nil {
			return err
		}
		if children == 0 {
			return s.Store.PublishPDF(ctx, tx, j.Tenant, up.Library, up.Document.ID, v.hash)
		}
		return nil
	}}, nil
}

type pdfTaskInput struct {
	up        source
	version   pdfVersion
	root      string
	model     string
	published bool
}

func (s Service) pdfInput(ctx context.Context, j jobs.Job, p payload, content bool) (pdfTaskInput, error) {
	var in pdfTaskInput
	up, err := s.load(ctx, s.Queue.DB, p.Upload, j.Tenant, content)
	if err != nil {
		return in, err
	}
	in.up = up
	err = s.Queue.DB.QueryRow(ctx, `SELECT u.root_id,f.document,f.version,l.embedding_model,
  u.retry_root IS NOT NULL AND d.current_version=f.version FROM kb_uploads u
  JOIN kb_pdf_files f ON (f.tenant,f.library,f.document)=(u.tenant,u.library,u.pdf_file)
  JOIN kb_libraries l ON (l.tenant_id,l.id)=(u.tenant,u.library)
  JOIN kb_documents d ON (d.tenant_id,d.library_id,d.id)=(u.tenant,u.library,u.document)
  WHERE u.id=$1`, p.Upload).Scan(&in.root, &in.version.id, &in.version.hash, &in.model, &in.published)
	return in, err
}

func (s Service) pdfPage(ctx context.Context, j jobs.Job) (jobs.Outcome, error) {
	p, err := decode(j)
	if err != nil {
		return jobs.Outcome{}, err
	}
	in, err := s.pdfInput(ctx, j, p, true)
	if err != nil {
		return jobs.Outcome{}, err
	}
	out, err := s.PDF.Process(ctx, kb.PDFTask{Kind: "page", Page: p.Page, Data: in.up.Bytes, Model: in.model}, *in.up.PDF)
	if err != nil {
		return jobs.Outcome{}, classified(err)
	}
	return jobs.Outcome{Write: func(ctx context.Context, tx pgx.Tx) error {
		if err := s.latest(ctx, tx, j, in.up); err != nil {
			return err
		}
		if err := s.Store.WritePDF(ctx, tx, j.Tenant, in.up.Library, in.up.Document.ID, in.version.id, in.version.hash, in.up.Filename, in.model, fmt.Sprintf("page:%d", p.Page), p.Page, out.Pieces, in.published); err != nil {
			return err
		}
		if s.PDF.Vision != nil && len(out.Assets) > 0 {
			if _, err := tx.Exec(ctx, "UPDATE sk_jobs SET pending_children=pending_children+$2 WHERE id=$1 AND state='waiting'", in.root, len(out.Assets)); err != nil {
				return err
			}
			return s.stageAssets(ctx, tx, j, in.up, in.root, p.Page, out.Assets)
		}
		return nil
	}}, nil
}

func (s Service) stageAssets(ctx context.Context, tx pgx.Tx, j jobs.Job, up source, root string, page int, assets []kb.PDFAsset) error {
	if s.PDF.Vision == nil {
		return nil
	}
	for i, a := range assets {
		id := uuid.NewString()
		if _, err := tx.Exec(ctx, "INSERT INTO kb_pdf_assets(id,kind,ordinal,box,jpeg) VALUES($1,$2,$3,$4,$5)", id, a.Kind, i, a.Box[:], a.JPEG); err != nil {
			return err
		}
		if _, err := s.stage(ctx, tx, j.Tenant, j.Target, root, jobs.PDFVision, payload{Upload: up.ID, Page: page, Asset: id}); err != nil {
			return err
		}
	}
	return nil
}

func (s Service) pdfVision(ctx context.Context, j jobs.Job) (jobs.Outcome, error) {
	p, err := decode(j)
	if err != nil {
		return jobs.Outcome{}, err
	}
	in, err := s.pdfInput(ctx, j, p, false)
	if err != nil {
		return jobs.Outcome{}, err
	}
	t := kb.PDFTask{Page: p.Page, Model: in.model}
	var ordinal int
	var box []float64
	if err := s.Queue.DB.QueryRow(ctx, "SELECT kind,ordinal,box,jpeg FROM kb_pdf_assets WHERE id=$1", p.Asset).Scan(&t.Kind, &ordinal, &box, &t.Data); err != nil {
		return jobs.Outcome{}, err
	}
	copy(t.Box[:], box)
	out, err := s.PDF.Process(ctx, t, *in.up.PDF)
	if err != nil {
		return jobs.Outcome{}, classified(err)
	}
	return jobs.Outcome{Write: func(ctx context.Context, tx pgx.Tx) error {
		if err := s.latest(ctx, tx, j, in.up); err != nil {
			return err
		}
		key := fmt.Sprintf("vision:%d:%d", p.Page, ordinal)
		return s.Store.WritePDF(ctx, tx, j.Tenant, in.up.Library, in.up.Document.ID, in.version.id, in.version.hash, in.up.Filename, in.model, key, p.Page, out.Pieces, in.published)
	}}, nil
}

func (s Service) retryPDF(ctx context.Context, j jobs.Job, up source, prior string) (jobs.Outcome, error) {
	rows, err := s.Queue.DB.Query(ctx, `SELECT kind,payload FROM sk_jobs WHERE parent_id=$1 AND state IN ('failed','dead','cancelled')
  AND (kind<>'pdf.vision' OR $2) ORDER BY id`, prior, s.PDF.Vision != nil)
	if err != nil {
		return jobs.Outcome{}, err
	}
	type retry struct {
		kind    string
		payload payload
	}
	retries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (retry, error) {
		var r retry
		err := row.Scan(&r.kind, &r.payload)
		return r, err
	})
	if err != nil {
		return jobs.Outcome{}, err
	}
	progress, err := s.pdfProgress(ctx, s.Queue.DB, prior)
	if err != nil {
		return jobs.Outcome{}, err
	}
	return jobs.Outcome{Result: progress, Children: len(retries), Write: func(ctx context.Context, tx pgx.Tx) error {
		if err := s.latest(ctx, tx, j, up); err != nil {
			return err
		}
		var hash string
		if err := tx.QueryRow(ctx, `UPDATE kb_uploads u SET pdf_file=old.pdf_file,pdf_pages=old.pdf_pages,pdf_vision=$3
   FROM kb_uploads old JOIN kb_pdf_files f ON (f.tenant,f.library,f.document)=(old.tenant,old.library,old.pdf_file)
   WHERE old.root_id=$2 AND u.id=$1 RETURNING f.version`, up.ID, prior, s.PDF.Vision != nil).Scan(&hash); err != nil {
			return err
		}
		for _, r := range retries {
			r.payload.Upload = up.ID
			if _, err := s.stage(ctx, tx, j.Tenant, j.Target, j.ID, r.kind, r.payload); err != nil {
				return err
			}
		}
		if len(retries) == 0 {
			return s.Store.PublishPDF(ctx, tx, j.Tenant, up.Library, up.Document.ID, hash)
		}
		return nil
	}}, nil
}

type queryRow interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s Service) pdfProgress(ctx context.Context, q queryRow, root string) (PDFProgress, error) {
	p := PDFProgress{}
	err := q.QueryRow(ctx, `SELECT u.pdf_pages,u.pdf_vision,coalesce(f.chunk_count,0),
  count(*) FILTER(WHERE j.kind='pdf.page' AND j.state IN ('queued','retry','running')),
  count(*) FILTER(WHERE j.kind='pdf.vision' AND j.state IN ('queued','retry','running')),
  count(*) FILTER(WHERE j.state='retry'),min(j.next_attempt_at) FILTER(WHERE j.state='retry'),
  coalesce(array_agg(DISTINCT (j.payload->>'page')::integer ORDER BY (j.payload->>'page')::integer)
   FILTER(WHERE j.state IN ('failed','dead','cancelled')),'{}')
  FROM kb_uploads u LEFT JOIN kb_pdf_files f ON (f.tenant,f.library,f.document)=(u.tenant,u.library,u.pdf_file)
  LEFT JOIN sk_jobs j ON j.parent_id=u.root_id WHERE u.root_id=$1 GROUP BY u.pdf_pages,u.pdf_vision,f.chunk_count`, root).Scan(&p.Pages, &p.VisionEnabled, &p.Chunks, &p.Pending, &p.Waiting, &p.Retrying, &p.NextRetry, &p.FailedPages)
	return p, err
}

func (s Service) finalizePDF(ctx context.Context, tx pgx.Tx, j jobs.Job) (jobs.Outcome, error) {
	p, err := decode(j)
	if err != nil {
		return jobs.Outcome{}, err
	}
	up, err := s.load(ctx, tx, p.Upload, j.Tenant, false)
	if err != nil {
		return jobs.Outcome{}, err
	}
	if err := s.latest(ctx, tx, j, up); err != nil {
		if errors.Is(err, asynq.SkipRetry) {
			if cleanup := s.Store.DiscardPDF(ctx, tx, up.ID); cleanup != nil {
				return jobs.Outcome{}, cleanup
			}
		}
		return jobs.Outcome{}, err
	}
	progress, err := s.pdfProgress(ctx, tx, j.ID)
	if err != nil {
		return jobs.Outcome{}, err
	}
	if progress.Chunks == 0 {
		return jobs.Outcome{}, fmt.Errorf("PDF 无可索引内容: %w", asynq.SkipRetry)
	}
	var hash string
	err = tx.QueryRow(ctx, `SELECT f.version FROM kb_uploads u JOIN kb_pdf_files f
  ON (f.tenant,f.library,f.document)=(u.tenant,u.library,u.pdf_file) WHERE u.id=$1`, up.ID).Scan(&hash)
	if err != nil {
		return jobs.Outcome{}, err
	}
	if err := s.Store.PublishPDF(ctx, tx, j.Tenant, up.Library, up.Document.ID, hash); err != nil {
		return jobs.Outcome{}, err
	}
	return jobs.Outcome{Result: progress}, nil
}
