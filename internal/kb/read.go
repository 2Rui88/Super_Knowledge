package kb

import (
	"context"
	"errors"
)

type DocumentRef struct {
	Library  string
	Document string
	Version  string
}

type ReadArgs struct {
	Context int
	Offset  int
	Limit   int
	Query   string
	Regex   bool
}

func (s Service) Chunk(ctx context.Context, scope Scope, id string, current bool) (Chunk, error) {
	return s.Repository.Chunk(ctx, scope, id, current)
}

func (s Service) ReadAround(ctx context.Context, scope Scope, id string, adjacent int) ([]Chunk, error) {
	if adjacent < 0 || adjacent > 5 {
		return nil, errors.New("context must be from 0 to 5")
	}
	focus, err := s.Repository.Chunk(ctx, scope, id, true)
	if err != nil {
		return nil, err
	}
	if focus.Sheet != "" {
		return []Chunk{focus}, nil
	}
	return s.Repository.AdjacentChunks(ctx, scope, focus, adjacent)
}

func (s Service) ReadDocument(ctx context.Context, scope Scope, ref DocumentRef, request ReadArgs) ([]Chunk, error) {
	if request.Offset < 0 || request.Limit < 0 || request.Limit > 100 {
		return nil, errors.New("invalid document pagination")
	}
	if request.Limit == 0 {
		request.Limit = 20
	}
	return s.Repository.ReadDocument(ctx, scope, ref, request)
}
