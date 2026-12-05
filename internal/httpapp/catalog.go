package httpapp

import (
	"context"
	"net/http"
	"strconv"

	"superknowledge/internal/kb"
)

type catalogKnowledge interface {
	CatalogDocuments(context.Context, kb.Scope, string, int, int) ([]kb.CatalogDocument, error)
	ReadDocument(context.Context, kb.Scope, kb.DocumentRef, kb.ReadArgs) ([]kb.Chunk, error)
}

type catalogPage[T any] struct {
	Items          []T  `json:"items"`
	PreviousOffset *int `json:"previous_offset,omitempty"`
	NextOffset     int  `json:"next_offset,omitempty"`
}

func respondCatalog[T any](w http.ResponseWriter, items []T, offset, limit int) {
	page := catalogPage[T]{Items: items}
	if offset > 0 {
		previous := max(0, offset-limit)
		page.PreviousOffset = &previous
	}
	if len(items) > limit {
		page.Items, page.NextOffset = items[:limit], offset+limit
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, http.StatusOK, page)
}

func (a App) catalogRequest(w http.ResponseWriter, r *http.Request) (catalogKnowledge, kb.Scope, int, bool) {
	service, ok := a.Knowledge.(catalogKnowledge)
	scope, err := a.baseScope().NarrowLibraries([]string{r.PathValue("library")})
	if !ok || err != nil {
		a.failure(w, kb.ErrForbidden)
		return nil, kb.Scope{}, 0, false
	}
	offset := 0
	if value := r.URL.Query().Get("offset"); value != "" {
		offset, err = strconv.Atoi(value)
		if err != nil || offset < 0 || offset > 1_000_000 {
			respond(w, http.StatusBadRequest, map[string]string{"error": "分页位置无效。"})
			return nil, kb.Scope{}, 0, false
		}
	}
	return service, scope, offset, true
}

func (a App) catalogDocuments(w http.ResponseWriter, r *http.Request) {
	service, scope, offset, ok := a.catalogRequest(w, r)
	if !ok {
		return
	}
	const limit = 24
	items, err := service.CatalogDocuments(r.Context(), scope, r.PathValue("library"), offset, limit+1)
	if err != nil {
		a.failure(w, err)
		return
	}
	respondCatalog(w, items, offset, limit)
}

func (a App) catalogChunks(w http.ResponseWriter, r *http.Request) {
	service, scope, offset, ok := a.catalogRequest(w, r)
	if !ok {
		return
	}
	version := r.URL.Query().Get("version")
	if version == "" || len(version) > 256 {
		respond(w, http.StatusBadRequest, map[string]string{"error": "请指定要查看的文档版本。"})
		return
	}
	const limit = 12
	ref := kb.DocumentRef{Library: r.PathValue("library"), Document: r.PathValue("document"), Version: version}
	items, err := service.ReadDocument(r.Context(), scope, ref, kb.ReadArgs{Offset: offset, Limit: limit + 1})
	if err != nil {
		a.failure(w, err)
		return
	}
	if len(items) == 0 && offset == 0 {
		respond(w, http.StatusNotFound, map[string]string{"error": "当前版本没有可查看的分块，请返回文档列表刷新。"})
		return
	}
	respondCatalog(w, items, offset, limit)
}
