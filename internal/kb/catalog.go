package kb

import (
	"context"
	"time"
)

type CatalogDocument struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	Filename   string     `json:"filename,omitempty"`
	Format     string     `json:"format"`
	Version    string     `json:"version,omitempty"`
	ChunkCount int        `json:"chunk_count"`
	State      string     `json:"state"`
	UploadedAt *time.Time `json:"uploaded_at,omitempty"`
}

func (s Service) CatalogDocuments(ctx context.Context, scope Scope, library string, offset, limit int) ([]CatalogDocument, error) {
	repo, ok := s.Repository.(interface {
		CatalogDocuments(context.Context, Scope, string, int, int) ([]CatalogDocument, error)
	})
	if !ok || !scope.AllowsLibraries(scope.Tenant, []string{library}) {
		return nil, ErrForbidden
	}
	return repo.CatalogDocuments(ctx, scope, library, offset, limit)
}
