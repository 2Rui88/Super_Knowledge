package httpapp

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"superknowledge/internal/kb"
)

func (a App) uploadWorkbook(w http.ResponseWriter, r *http.Request) {
	library, id := r.PathValue("library"), r.PathValue("document")
	if !validID.MatchString(id) {
		respond(w, 400, map[string]string{"error": "文档 ID 无效。"})
		return
	}
	if !a.baseScope().AllowsLibraries(a.Principal.Tenant, []string{library}) {
		a.failure(w, kb.ErrForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, kb.MaxWorkbookBytes+(64<<10))
	file, err := workbookForm(r)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			respond(w, 413, map[string]string{"error": "工作簿不得超过 16 MiB。"})
		} else {
			respond(w, 400, map[string]string{"error": "请提交有效的 Excel 文件和表头行号。"})
		}
		return
	}
	result, err := a.Ingestion.Upload(r.Context(), a.Principal.Tenant, kb.Document{
		ID: id, Library: library, Title: file.Filename, Workbook: &file,
	})
	if errors.Is(err, kb.ErrWorkbookIndexes) {
		respond(w, 422, map[string]string{"error": "导入 Excel 需要同时启用关键词和向量索引的知识库。"})
		return
	}
	if errors.Is(err, kb.ErrInvalidWorkbook) {
		respond(w, 422, map[string]string{"error": "无法解析 Excel，或工作簿没有可索引的记录。"})
		return
	}
	if err != nil {
		a.failure(w, err)
		return
	}
	respond(w, http.StatusAccepted, result)
}

func workbookForm(r *http.Request) (kb.Workbook, error) {
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		return kb.Workbook{}, err
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("file")
	if err != nil {
		return kb.Workbook{}, err
	}
	defer file.Close()
	filename := header.Filename
	if !kb.IsExcel(filename) || !utf8.ValidString(filename) || strings.ContainsAny(filename, "/\\\r\n\x00") || len(filename) > 255 {
		return kb.Workbook{}, kb.ErrInvalidWorkbook
	}
	headerRow := 1
	if value := r.PostFormValue("header_row"); value != "" {
		headerRow, err = strconv.Atoi(value)
		if err != nil || headerRow < 1 || headerRow > 1048576 {
			return kb.Workbook{}, kb.ErrInvalidWorkbook
		}
	}
	if header.Size > kb.MaxWorkbookBytes {
		return kb.Workbook{}, &http.MaxBytesError{Limit: kb.MaxWorkbookBytes}
	}
	data, err := io.ReadAll(file)
	return kb.Workbook{Filename: filename, HeaderRow: headerRow, Content: data}, err
}

func (a App) workbookSource(w http.ResponseWriter, r *http.Request, scope kb.Scope, chunk kb.Chunk, view string) {
	switch view {
	case "worksheet":
		rows, err := a.Knowledge.Worksheet(r.Context(), scope, chunk)
		if errors.Is(err, kb.ErrInvalidWorkbook) {
			respond(w, 404, map[string]string{"error": "无法验证原表位置。"})
		} else if err != nil {
			a.failure(w, err)
		} else {
			respond(w, 200, map[string]any{"sheet": chunk.Sheet, "records": rows})
		}
	case "download":
		book, err := a.Knowledge.Workbook(r.Context(), scope, chunk)
		if err != nil {
			a.failure(w, err)
			return
		}
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": book.Filename}))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(book.Content)
	default:
		respond(w, 400, map[string]string{"error": "引用显示方式无效。"})
	}
}
