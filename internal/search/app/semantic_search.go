package app

import (
	"context"
	"errors"
)

// ErrNoIndex is a store holding no semantic index yet, because no pass has
// written one: not consulted, as ErrNotGranted is, and never no results.
var ErrNoIndex = errors.New("no semantic index is held")

// QueryEmbedder embeds a query with the model that embedded the passages.
type QueryEmbedder interface {
	EmbedQuery(ctx context.Context, query string) ([]float32, error)
}
