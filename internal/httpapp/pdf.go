package httpapp

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"superknowledge/internal/kb"
	"unicode/utf8"
)

func (a App) pdfAccess(w http.ResponseWriter, r *http.Request) bool {
	if a.PDF == nil {
		respond(w, 503, map[string]string{"error": "PDF 服务未启用"})
		return false
	}
	if !a.baseScope().AllowsLibraries(a.Principal.Tenant, []string{r.PathValue("library")}) {
		a.failure(w, kb.ErrForbidden)
		return false
	}
	return true
}
func (a App) uploadPDF(w http.ResponseWriter, r *http.Request) {
	if !a.pdfAccess(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, kb.MaxPDFBytes+(64<<10))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			respond(w, 413, map[string]string{"error": "PDF 超过 32 MiB"})
			return
		}
		respond(w, 400, map[string]string{"error": "无效的上传表单"})
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, h, err := r.FormFile("file")
	if err != nil {
		respond(w, 400, map[string]string{"error": "请选择 PDF 文件"})
		return
	}
	defer f.Close()
	if h.Size > kb.MaxPDFBytes {
		respond(w, 413, map[string]string{"error": "PDF 超过 32 MiB"})
		return
	}
	if !strings.EqualFold(filepath.Ext(h.Filename), ".pdf") || len(h.Filename) > 255 || !utf8.ValidString(h.Filename) || strings.ContainsAny(h.Filename, "/\\\r\n\x00") {
		respond(w, 400, map[string]string{"error": "PDF 文件名无效"})
		return
	}
	data, err := io.ReadAll(f)
	if err != nil {
		a.failure(w, err)
		return
	}
	status, err := a.PDF.QueuePDF(r.Context(), a.Principal.Tenant, r.PathValue("library"), h.Filename, data)
	if errors.Is(err, kb.ErrInvalidPDF) {
		respond(w, 422, map[string]string{"error": "无效的 PDF 文件"})
		return
	}
	if err != nil {
		a.failure(w, err)
		return
	}
	respond(w, 202, status)
}
func (a App) pdfOriginal(w http.ResponseWriter, r *http.Request) {
	if !a.pdfAccess(w, r) {
		return
	}
	data, err := a.PDF.PDFUploadOriginal(r.Context(), a.Principal.Tenant, r.PathValue("library"), r.PathValue("document"))
	if err != nil {
		a.failure(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	serve(w, "application/pdf", data)
}

func (a App) pdfStatus(w http.ResponseWriter, r *http.Request) {
	if !a.pdfAccess(w, r) {
		return
	}
	status, err := a.PDF.PDFStatus(r.Context(), a.Principal.Tenant, r.PathValue("library"), r.PathValue("document"))
	if err != nil {
		a.failure(w, err)
		return
	}
	respond(w, 200, map[string]any{"status": status, "vision_enabled": a.PDFVisionEnabled, "engine": kb.PDFEngine})
}
func (a App) pdfSource(w http.ResponseWriter, r *http.Request, scope kb.Scope, c kb.Chunk) {
	if a.PDF == nil {
		a.failure(w, kb.ErrForbidden)
		return
	}
	data, err := a.PDF.PDFOriginal(r.Context(), scope, c.ID)
	if err != nil {
		a.failure(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("view") == "page" && a.PDFPreview != nil {
		preview, err := a.PDFPreview(r.Context(), data, *c.PDF)
		if err != nil {
			a.failure(w, err)
			return
		}
		serve(w, "image/jpeg", preview)
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": c.Title}))
	serve(w, "application/pdf", data)
}
