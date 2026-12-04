package httpapp

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"superknowledge/internal/kb"
)

type wordKnowledge interface {
	WordSource(context.Context, kb.Scope, kb.Chunk) (kb.WordFile, error)
	WordTable(context.Context, kb.Scope, kb.Chunk) (kb.WordTable, error)
	WordPicture(context.Context, kb.Scope, kb.Chunk) (kb.WordFigure, []byte, string, error)
	WordFigureView(context.Context, kb.Scope, kb.Chunk) (kb.WordFigure, *kb.WordFlow, bool, error)
}

func (a App) uploadWord(w http.ResponseWriter, r *http.Request) {
	library, id := r.PathValue("library"), r.PathValue("document")
	if !validID.MatchString(id) {
		respond(w, 400, map[string]string{"error": "文档 ID 无效。"})
		return
	}
	if !a.baseScope().AllowsLibraries(a.Principal.Tenant, []string{library}) {
		a.failure(w, kb.ErrForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, kb.MaxWordBytes+(64<<10))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			respond(w, 413, map[string]string{"error": "Word 文档不得超过 32 MiB。"})
			return
		}
		respond(w, 400, map[string]string{"error": "请提交有效的 Word 文件。"})
		return
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("file")
	if err != nil {
		respond(w, 400, map[string]string{"error": "请提交 Word 文件。"})
		return
	}
	defer file.Close()
	name := header.Filename
	if !kb.IsWord(name) || len(name) > 255 || !utf8.ValidString(name) || strings.ContainsAny(name, "/\\\r\n\x00") {
		respond(w, 400, map[string]string{"error": "仅支持 .doc 和 .docx 文件。"})
		return
	}
	if header.Size > kb.MaxWordBytes {
		respond(w, 413, map[string]string{"error": "Word 文档不得超过 32 MiB。"})
		return
	}
	data, err := io.ReadAll(file)
	if err != nil {
		a.failure(w, err)
		return
	}
	out, err := a.Knowledge.Ingest(r.Context(), a.Principal.Tenant, kb.Document{ID: id, Library: library, Word: &kb.WordFile{Filename: name, Content: data}})
	switch {
	case errors.Is(err, kb.ErrInvalidWord):
		respond(w, 422, map[string]string{"error": "无法解析 Word 文件，或没有可索引内容。"})
	case errors.Is(err, kb.ErrWordUnavailable):
		respond(w, 503, map[string]string{"error": "Word 解析依赖不可用。请检查 DocReader；旧版 .doc 还需要 LibreOffice。"})
	case err != nil:
		a.failure(w, err)
	default:
		respond(w, 200, out)
	}
}

func (a App) wordSource(w http.ResponseWriter, r *http.Request, scope kb.Scope, chunk kb.Chunk, view string) {
	knowledge, ok := a.Knowledge.(wordKnowledge)
	if !ok {
		a.failure(w, kb.ErrForbidden)
		return
	}
	switch view {
	case "table":
		table, err := knowledge.WordTable(r.Context(), scope, chunk)
		if err != nil {
			a.failure(w, err)
			return
		}
		respond(w, 200, table)
	case "figure":
		figure, flow, available, err := knowledge.WordFigureView(r.Context(), scope, chunk)
		if err != nil {
			a.failure(w, err)
			return
		}
		respond(w, 200, map[string]any{"figure": figure, "available": available, "flow": flow})
	case "image":
		_, image, media, err := knowledge.WordPicture(r.Context(), scope, chunk)
		if err != nil {
			respond(w, 404, map[string]string{"error": "无法打开原图。"})
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		serve(w, media, image)
	case "download":
		file, err := knowledge.WordSource(r.Context(), scope, chunk)
		if err != nil {
			a.failure(w, err)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Filename}))
		serve(w, "application/octet-stream", file.Content)
	default:
		respond(w, 400, map[string]string{"error": "引用显示方式无效。"})
	}
}
