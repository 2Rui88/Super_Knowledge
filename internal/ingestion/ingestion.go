package ingestion

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"

	"superknowledge/internal/jobs"
	"superknowledge/internal/kb"
	"superknowledge/internal/postgres"
)

type Service struct {
	Queue     *jobs.Scheduler
	Knowledge kb.Service
	Store     postgres.Knowledge
	PDF       kb.PDFPipeline
	Converter kb.WordConverter
}

type source struct {
	kb.Document
	ID       string          `json:"-"`
	Type     string          `json:"-"`
	Filename string          `json:"-"`
	Header   int             `json:"-"`
	Bytes    []byte          `json:"-"`
	DOCX     []byte          `json:"-"`
	Hash     string          `json:"-"`
	PDF      *kb.PDFSettings `json:"-"`
}

type uploadMetadata struct {
	kb.Document
	PDF *kb.PDFSettings `json:"pdf_settings,omitempty"`
}

type payload struct {
	Upload string `json:"upload"`
	Page   int    `json:"page,omitempty"`
	Asset  string `json:"asset,omitempty"`
}

type Status struct {
	jobs.Job
	Document string       `json:"document"`
	PDF      *PDFProgress `json:"pdf,omitempty"`
}

var ErrSuperseded = errors.New("ingestion has been superseded")

func (s Service) Register() {
	s.Queue.Handlers[jobs.Ingest] = s.ingest
	s.Queue.Handlers[jobs.Convert] = s.convert
	s.Queue.Handlers[jobs.PDFPage] = s.pdfPage
	s.Queue.Handlers[jobs.PDFVision] = s.pdfVision
	s.Queue.Finalizers[jobs.Ingest] = s.finalizePDF
	s.Queue.Finalizers[jobs.Convert] = s.finalizeConversion
}

func (s Service) EnsureLibrary(ctx context.Context, tenant string, lib kb.Library) error {
	return s.Knowledge.EnsureLibrary(ctx, tenant, lib)
}

func (s Service) Ingest(ctx context.Context, tenant string, doc kb.Document) (kb.IngestResult, error) {
	status, err := s.Upload(ctx, tenant, doc)
	if err != nil {
		return kb.IngestResult{}, err
	}
	ticker := time.NewTicker(s.Knowledge.Settings.SeedPoll)
	defer ticker.Stop()
	for {
		if status.State == "done" {
			var result kb.IngestResult
			err := json.Unmarshal(status.Result, &result)
			return result, err
		}
		if jobs.Terminal(status.State) {
			return kb.IngestResult{}, fmt.Errorf("ingestion %s: %s", status.State, status.Error)
		}
		select {
		case <-ctx.Done():
			return kb.IngestResult{}, ctx.Err()
		case <-ticker.C:
		}
		status, err = s.Get(ctx, tenant, doc.Library, status.ID)
		if err != nil {
			return kb.IngestResult{}, err
		}
	}
}

func (s Service) Upload(ctx context.Context, tenant string, doc kb.Document) (Status, error) {
	up := source{Document: doc, Type: "markdown", Bytes: []byte(doc.Markdown)}
	switch {
	case doc.Word != nil:
		up.Type, up.Filename, up.Bytes = "word", doc.Word.Filename, doc.Word.Content
		if len(up.Bytes) == 0 || !kb.IsWord(up.Filename) {
			return Status{}, kb.ErrInvalidWord
		}
	case doc.Workbook != nil:
		up.Type, up.Filename, up.Bytes, up.Header = "excel", doc.Workbook.Filename, doc.Workbook.Content, doc.Workbook.HeaderRow
		if len(up.Bytes) == 0 || !kb.IsExcel(up.Filename) {
			return Status{}, kb.ErrInvalidWorkbook
		}
	}
	return s.upload(ctx, tenant, up, "")
}

func lock(ctx context.Context, tx pgx.Tx, tenant, target string) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", tenant+"/"+target)
	return err
}

func (s Service) upload(ctx context.Context, tenant string, up source, expectedRoot string) (Status, error) {
	if up.Type == "excel" {
		libs, err := s.Knowledge.Libraries(ctx, kb.Scope{Tenant: tenant, Libraries: []string{up.Library}})
		if err != nil {
			return Status{}, err
		}
		if len(libs) == 0 || !libs[0].Keyword || libs[0].EmbeddingModel == "" {
			return Status{}, kb.ErrWorkbookIndexes
		}
	} else if _, err := s.Store.LibraryEmbeddingModel(ctx, tenant, up.Library); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = kb.ErrForbidden
		}
		return Status{}, err
	}
	meta, err := json.Marshal(up.Document)
	if err != nil {
		return Status{}, err
	}
	hash := sha256.New()
	fmt.Fprintf(hash, "%s\x00%s\x00%d\x00%s\x00", up.Type, up.Filename, up.Header, meta)
	hash.Write(up.Bytes)
	if up.PDF != nil {
		if suffix := up.PDF.LayoutSuffix(); suffix != "" {
			fmt.Fprintf(hash, "\x00layout=%s", suffix)
		}
		meta, err = json.Marshal(uploadMetadata{Document: up.Document, PDF: up.PDF})
		if err != nil {
			return Status{}, err
		}
	}
	up.Hash = fmt.Sprintf("%x", hash.Sum(nil))
	target := up.Library + "/" + up.Document.ID
	var root jobs.Job
	err = pgx.BeginFunc(ctx, s.Queue.DB, func(tx pgx.Tx) error {
		if err := lock(ctx, tx, tenant, target); err != nil {
			return err
		}
		var priorID, priorHash string
		err := tx.QueryRow(ctx, `SELECT root_id,content_hash FROM kb_uploads WHERE tenant=$1 AND library=$2 AND document=$3
   ORDER BY seq DESC LIMIT 1`, tenant, up.Library, up.Document.ID).Scan(&priorID, &priorHash)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if expectedRoot != "" && expectedRoot != priorID {
			return ErrSuperseded
		}
		var prior jobs.Job
		if priorHash == up.Hash {
			prior, err = s.Queue.GetTx(ctx, tx, priorID)
			if err != nil {
				return err
			}
			if !jobs.Terminal(prior.State) {
				root = prior
				return nil
			}
		}
		up.ID = uuid.NewString()
		root, err = s.stageRoot(ctx, tx, tenant, target, up)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO kb_uploads(id,tenant,library,document,root_id,format,filename,header_row,metadata,content,content_hash)
   VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, up.ID, tenant, up.Library, up.Document.ID, root.ID, up.Type, up.Filename, up.Header, meta, up.Bytes, up.Hash)
		if err != nil {
			return err
		}
		if up.Type == "pdf" {
			return s.stagePDFRetry(ctx, tx, up, prior)
		}
		return nil
	})
	if err != nil {
		return Status{}, err
	}
	if root.State == "queued" {
		s.Queue.Dispatch(root)
	}
	return s.Get(ctx, tenant, up.Library, root.ID)
}

func (s Service) stageRoot(ctx context.Context, tx pgx.Tx, tenant, target string, up source) (jobs.Job, error) {
	kind := jobs.Ingest
	if up.Type == "word" && kb.IsLegacyWord(up.Bytes) {
		kind = jobs.Convert
	}
	return s.stage(ctx, tx, tenant, target, "", kind, payload{Upload: up.ID})
}

func (s Service) stage(ctx context.Context, tx pgx.Tx, tenant, target, parent, kind string, p payload) (jobs.Job, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return jobs.Job{}, err
	}
	return s.Queue.Stage(ctx, tx, jobs.Job{Kind: kind, Tenant: tenant, Target: target, Parent: parent, Payload: data})
}

func decode(j jobs.Job) (payload, error) {
	var p payload
	err := json.Unmarshal(j.Payload, &p)
	return p, err
}

func (s Service) load(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id, tenant string, content bool) (source, error) {
	var up source
	up.ID = id
	var meta []byte
	err := q.QueryRow(ctx, `SELECT format,filename,header_row,metadata,
   CASE WHEN $3 THEN content END, CASE WHEN $3 THEN converted END,content_hash
   FROM kb_uploads WHERE id=$1 AND tenant=$2`, id, tenant, content).Scan(&up.Type, &up.Filename, &up.Header, &meta, &up.Bytes, &up.DOCX, &up.Hash)
	if err != nil {
		return up, err
	}
	var metadata uploadMetadata
	if err := json.Unmarshal(meta, &metadata); err != nil {
		return up, err
	}
	up.Document, up.PDF = metadata.Document, metadata.PDF
	if up.Type == "pdf" && up.PDF == nil {
		legacy := kb.LegacyPDFSettings()
		up.PDF = &legacy
	}
	return up, nil
}

func (s Service) Get(ctx context.Context, tenant, library, id string) (Status, error) {
	j, err := s.Queue.Get(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Status{}, kb.ErrForbidden
	}
	if err != nil {
		return Status{}, err
	}
	if j.Tenant != tenant || j.Parent != "" || (j.Kind != jobs.Ingest && j.Kind != jobs.Convert) {
		return Status{}, kb.ErrForbidden
	}
	p, err := decode(j)
	if err != nil {
		return Status{}, err
	}
	up, err := s.load(ctx, s.Queue.DB, p.Upload, tenant, false)
	if err != nil {
		return Status{}, err
	}
	if up.Library != library {
		return Status{}, kb.ErrForbidden
	}
	status := Status{Job: j, Document: up.Document.ID}
	if up.Type == "pdf" {
		progress, err := s.pdfProgress(ctx, s.Queue.DB, j.ID)
		if err != nil {
			return Status{}, err
		}
		status.PDF = &progress
	}
	return status, nil
}

func (s Service) Retry(ctx context.Context, tenant, library, id string) (Status, error) {
	current, err := s.Get(ctx, tenant, library, id)
	if err != nil {
		return Status{}, err
	}
	if !jobs.Terminal(current.State) {
		return current, nil
	}
	p, err := decode(current.Job)
	if err != nil {
		return Status{}, err
	}
	up, err := s.load(ctx, s.Queue.DB, p.Upload, tenant, true)
	if err != nil {
		return Status{}, err
	}
	return s.upload(ctx, tenant, up, id)
}

func (s Service) RetryJob(ctx context.Context, j jobs.Job) (Status, error) {
	p, err := decode(j)
	if err != nil {
		return Status{}, err
	}
	up, err := s.load(ctx, s.Queue.DB, p.Upload, j.Tenant, false)
	if err != nil {
		return Status{}, err
	}
	var root string
	if err := s.Queue.DB.QueryRow(ctx, "SELECT root_id FROM kb_uploads WHERE id=$1", up.ID).Scan(&root); err != nil {
		return Status{}, err
	}
	return s.Retry(ctx, j.Tenant, up.Library, root)
}

func (s Service) Cancel(ctx context.Context, tenant, library, id string) (Status, error) {
	current, err := s.Get(ctx, tenant, library, id)
	if err != nil {
		return Status{}, err
	}
	if err := s.Queue.Cancel(ctx, id); err != nil {
		return Status{}, err
	}
	if err := s.Queue.CancelChildren(ctx, id); err != nil {
		return Status{}, err
	}
	if current.PDF != nil {
		p, err := decode(current.Job)
		if err != nil {
			return Status{}, err
		}
		if err := pgx.BeginFunc(ctx, s.Queue.DB, func(tx pgx.Tx) error {
			if err := lock(ctx, tx, tenant, current.Target); err != nil {
				return err
			}
			job, err := s.Queue.GetTx(ctx, tx, id)
			if err != nil || job.State != "cancelled" {
				return err
			}
			return s.Store.DiscardPDF(ctx, tx, p.Upload)
		}); err != nil {
			return Status{}, err
		}
	}
	return s.Get(ctx, tenant, library, id)
}

func (s Service) OriginalPDF(ctx context.Context, tenant, library, id string) ([]byte, error) {
	var data []byte
	err := s.Queue.DB.QueryRow(ctx, `SELECT content FROM kb_uploads WHERE root_id=$1 AND tenant=$2 AND library=$3 AND format='pdf'`, id, tenant, library).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		err = kb.ErrForbidden
	}
	return data, err
}

func (s Service) latest(ctx context.Context, tx pgx.Tx, j jobs.Job, up source) error {
	if err := lock(ctx, tx, j.Tenant, j.Target); err != nil {
		return err
	}
	var id string
	if err := tx.QueryRow(ctx, `SELECT id FROM kb_uploads WHERE tenant=$1 AND library=$2 AND document=$3 ORDER BY seq DESC LIMIT 1`, j.Tenant, up.Library, up.Document.ID).Scan(&id); err != nil {
		return err
	}
	if id != up.ID {
		return fmt.Errorf("upload superseded by a newer version: %w", asynq.SkipRetry)
	}
	if j.Parent != "" {
		var state string
		if err := tx.QueryRow(ctx, "SELECT state FROM sk_jobs WHERE id=$1 FOR UPDATE", j.Parent).Scan(&state); err != nil {
			return err
		}
		if state == "cancelled" {
			return fmt.Errorf("upload cancelled: %w", asynq.SkipRetry)
		}
	}
	return nil
}

func classified(err error) error {
	if kb.Invalid(err) {
		return fmt.Errorf("%v: %w", err, asynq.SkipRetry)
	}
	return err
}

func (s Service) ingest(ctx context.Context, j jobs.Job) (jobs.Outcome, error) {
	p, err := decode(j)
	if err != nil {
		return jobs.Outcome{}, err
	}
	up, err := s.load(ctx, s.Queue.DB, p.Upload, j.Tenant, true)
	if err != nil {
		return jobs.Outcome{}, err
	}
	if up.Type == "pdf" {
		return s.startPDF(ctx, j, up)
	}
	doc := up.Document
	switch up.Type {
	case "word":
		doc.Word = &kb.WordFile{Filename: up.Filename, Content: up.Bytes, DOCX: up.DOCX}
	case "excel":
		doc.Workbook = &kb.Workbook{Filename: up.Filename, HeaderRow: up.Header, Content: up.Bytes}
	default:
		doc.Markdown = string(up.Bytes)
	}
	prepared, err := s.Knowledge.Prepare(ctx, j.Tenant, doc)
	if err != nil {
		return jobs.Outcome{}, classified(err)
	}
	return jobs.Outcome{Result: prepared.Result, Write: func(ctx context.Context, tx pgx.Tx) error {
		if err := s.latest(ctx, tx, j, up); err != nil {
			return err
		}
		return s.Store.PublishTx(ctx, tx, j.Tenant, prepared.Document, prepared.Result.Version, prepared.Model, prepared.Chunks, prepared.Entries)
	}}, nil
}

func (s Service) convert(ctx context.Context, j jobs.Job) (jobs.Outcome, error) {
	p, err := decode(j)
	if err != nil {
		return jobs.Outcome{}, err
	}
	up, err := s.load(ctx, s.Queue.DB, p.Upload, j.Tenant, true)
	if err != nil {
		return jobs.Outcome{}, err
	}
	if s.Converter == nil {
		return jobs.Outcome{}, kb.ErrWordUnavailable
	}
	docx, err := s.Converter.Convert(ctx, up.Bytes)
	if err != nil {
		return jobs.Outcome{}, classified(err)
	}
	return jobs.Outcome{Children: 1, Write: func(ctx context.Context, tx pgx.Tx) error {
		if err := s.latest(ctx, tx, j, up); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE kb_uploads SET converted=$2 WHERE id=$1", up.ID, docx); err != nil {
			return err
		}
		_, err := s.stage(ctx, tx, j.Tenant, j.Target, j.ID, jobs.Ingest, p)
		return err
	}}, nil
}

func (s Service) finalizeConversion(ctx context.Context, tx pgx.Tx, j jobs.Job) (jobs.Outcome, error) {
	var state, message string
	var result json.RawMessage
	err := tx.QueryRow(ctx, "SELECT state,error,result FROM sk_jobs WHERE parent_id=$1", j.ID).Scan(&state, &message, &result)
	if err != nil {
		return jobs.Outcome{}, err
	}
	if state != "done" {
		return jobs.Outcome{}, fmt.Errorf("入库失败: %s: %w", message, asynq.SkipRetry)
	}
	return jobs.Outcome{Result: result}, nil
}
