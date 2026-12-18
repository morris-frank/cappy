package app

import (
	"context"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// DocumentReader reads back the canonical meeting documents. It speaks content
// hashes rather than keys, because the hash is the document's identity and the
// key is the adapter's business: hashes are keys, names are projections.
type DocumentReader interface {
	// List names every stored document.
	List(ctx context.Context) ([]string, error)
	// Read returns one document's bytes. Verifying that they still hash to the
	// name they were found under belongs to the implementation, which is the
	// only thing that knows where it looked.
	Read(ctx context.Context, hash string) ([]byte, error)
}

// UnreadableDocument is one stored document this build could not read, and why.
//
// Reported rather than dropped. A document cappy wrote and cannot read back is
// evidence about the format rather than about the record — that is what widened
// the date enum — and a rebuild that silently skipped one would present a
// partial projection as a complete one.
type UnreadableDocument struct {
	Hash   string
	Reason string
}

// withdrawn is every held override domain.InForce drops, which a document may
// still name from before it was taken back.
func withdrawn(held []domain.Override) map[string]bool {
	out := make(map[string]bool, len(held))
	for _, override := range held {
		out[override.Hash] = true
	}
	for _, override := range domain.InForce(held) {
		delete(out, override.Hash)
	}
	return out
}
