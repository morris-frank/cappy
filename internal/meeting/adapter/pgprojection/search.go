package pgprojection

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// searchable is every listing class the search index holds besides
// meetings, whose changes Apply owes it itself; 'capture' rows are custody's
// and never searchable.
var searchable = map[string]bool{ClassConversation: true, ClassLibrary: true}

// EnqueueSearch is the OnDocuments hook that owes the search outbox each
// searchable row a listing write upserted or removed, in its transaction. A
// replay's every row is enqueued; the index skips what it already holds.
func EnqueueSearch(ctx context.Context, tx pgx.Tx, upserted, removed []DocumentKey) error {
	batch := &pgx.Batch{}
	for _, key := range upserted {
		if searchable[key.Class] {
			batch.Queue("INSERT INTO search_outbox (locator, class, op) VALUES ($1, $2, 'upsert')", key.Locator, key.Class)
		}
	}
	for _, key := range removed {
		if searchable[key.Class] {
			batch.Queue("INSERT INTO search_outbox (locator, class, op) VALUES ($1, $2, 'delete')", key.Locator, key.Class)
		}
	}
	if batch.Len() == 0 {
		return nil
	}
	return tx.SendBatch(ctx, batch).Close()
}

// Regrant owes the search outbox an upsert of every searchable document,
// current meetings and searchable listing rows, where digest, the roster's,
// differs from the one last checked, and records it; it answers whether it
// did. The index regrants what changed access and leaves the rest.
func (s *Store) Regrant(ctx context.Context, digest string) (bool, error) {
	changed := false
	err := s.write(ctx, func(ctx context.Context, tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO search_grant (digest) VALUES ($1)
			ON CONFLICT (singleton) DO UPDATE SET digest = EXCLUDED.digest WHERE search_grant.digest <> EXCLUDED.digest`, digest)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		changed = true
		_, err = tx.Exec(ctx, `INSERT INTO search_outbox (locator, class, op)
			SELECT hash, 'meeting', 'upsert' FROM meeting_document WHERE state = 'current'
			UNION ALL
			SELECT locator, class, 'upsert' FROM document WHERE class = ANY($1)`, []string{ClassConversation, ClassLibrary})
		return err
	})
	return changed, err
}

// InClasses is every row of classes, with its body: what a pass diffs the
// corpus it gathered against. It fails closed before a replay.
func (s *Store) InClasses(ctx context.Context, classes []string) ([]Document, error) {
	return s.select1(ctx, "class = ANY($1)", nonNil(classes))
}

// Backlog is what the search outbox still owes the index: how many entries,
// and when the oldest was enqueued, zero where none is.
type Backlog struct {
	Depth  int
	Oldest time.Time
}

// Outbox answers the search outbox's backlog.
func (s *Store) Outbox(ctx context.Context) (Backlog, error) {
	var backlog Backlog
	var oldest *time.Time
	err := s.pool.QueryRow(ctx, "SELECT count(*), min(enqueued_at) FROM search_outbox").Scan(&backlog.Depth, &oldest)
	if oldest != nil {
		backlog.Oldest = oldest.UTC()
	}
	return backlog, err
}
