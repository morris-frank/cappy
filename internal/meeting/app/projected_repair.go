package app

import (
	"context"
	"fmt"
	"slices"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// ClassMeeting is a stored meeting document's class in the search outbox,
// its locator the document's hash, as the search index keys a meeting.
const ClassMeeting = "meeting"

// Outbox operations.
const (
	OpUpsert = "upsert"
	OpDelete = "delete"
)

// SearchChange is one change the search index is owed.
type SearchChange struct {
	Locator, Class, Op string
}

// OutboxEntry is one SearchChange as the outbox holds it. Current is, for a
// meeting, whether its document is current in the projection as it is read.
type OutboxEntry struct {
	Seq int64
	SearchChange
	Current bool
}

// SearchSink is the search index a drain pushes to: Upsert writes each
// locator of class whole, as it stands now, and Remove deletes each.
type SearchSink interface {
	Upsert(ctx context.Context, class string, locators []string) error
	Remove(ctx context.Context, class string, locators []string) error
}

// Objects is the bucket objects the projection was written from: stored
// meeting documents and override records, each by hash with the digest the
// bucket's listing reports for it, "" where the writer did not know it.
type Objects struct {
	Documents, Overrides map[string]string
}

// Drift is what Reconcile found the projection behind the bucket on:
// documents listed and not projected or projected at another digest (Read),
// documents projected and no longer listed (Gone), override records that
// differ (Overrides), and listed documents that are no meeting document
// (Unreadable), which are never projected and so are listed every time.
type Drift struct {
	Read       []string `json:"read"`
	Gone       []string `json:"gone"`
	Overrides  bool     `json:"overrides"`
	Unreadable []string `json:"unreadable,omitempty"`
}

// Empty is no drift to repair.
func (d Drift) Empty() bool { return len(d.Read) == 0 && len(d.Gone) == 0 && !d.Overrides }

// Reconcile repairs a projection a writer left behind (one without the
// database, or one whose projection write failed): it compares listed, the
// bucket's keys and digests, with the objects the projection was written
// from, reads only the documents that differ, and writes the difference
// through Apply, the per-document path. held reads the override records the
// bucket holds now, only where there is drift; read answers false for bytes
// that are no meeting document.
func (p Projected) Reconcile(ctx context.Context, listed Objects, held func(context.Context) ([]domain.Override, error), read func(context.Context, string) (domain.StoredMeeting, bool, error)) (Drift, error) {
	projected, err := p.store.Objects(ctx)
	if err != nil {
		return Drift{}, fmt.Errorf("%w: %w", ErrProjectionUnavailable, err)
	}
	var drift Drift
	for _, hash := range sortedKeys(listed.Documents) {
		if digest, ok := projected.Documents[hash]; !ok || digest == "" || digest != listed.Documents[hash] {
			drift.Read = append(drift.Read, hash)
		}
	}
	for _, hash := range sortedKeys(projected.Documents) {
		if _, ok := listed.Documents[hash]; !ok {
			drift.Gone = append(drift.Gone, hash)
		}
	}
	drift.Overrides = len(listed.Overrides) != len(projected.Overrides)
	for hash, digest := range listed.Overrides {
		if known, ok := projected.Overrides[hash]; !ok || known == "" || known != digest {
			drift.Overrides = true
		}
	}
	change := ProjectionChange{Removed: drift.Gone, Digests: map[string]string{}}
	for hash, digest := range listed.Overrides {
		change.Digests[hash] = digest
	}
	var readable []string
	for _, hash := range drift.Read {
		document, ok, err := read(ctx, hash)
		if err != nil {
			return drift, err
		}
		if !ok {
			drift.Unreadable = append(drift.Unreadable, hash)
			continue
		}
		readable = append(readable, hash)
		change.Written = append(change.Written, document)
		change.Digests[hash] = listed.Documents[hash]
	}
	drift.Read = readable
	if drift.Empty() {
		return drift, nil
	}
	if change.Overrides, err = held(ctx); err != nil {
		return drift, err
	}
	return drift, p.Apply(ctx, change)
}

// Drain pushes up to limit of the search outbox's due changes to sink, the
// last change per locator winning, and answers how many it pushed. A
// meeting's upsert whose document is no longer current is its removal, so a
// change that outlived its document never writes it back. A failure keeps
// every change of the batch, in order, for a later attempt.
func (p Projected) Drain(ctx context.Context, sink SearchSink, limit int) (int, error) {
	return p.store.Drain(ctx, limit, func(ctx context.Context, entries []OutboxEntry) error {
		last := map[[2]string]OutboxEntry{}
		for _, entry := range entries {
			last[[2]string{entry.Class, entry.Locator}] = entry
		}
		upserts, removes := map[string][]string{}, map[string][]string{}
		for _, entry := range last {
			if entry.Op == OpUpsert && (entry.Class != ClassMeeting || entry.Current) {
				upserts[entry.Class] = append(upserts[entry.Class], entry.Locator)
			} else {
				removes[entry.Class] = append(removes[entry.Class], entry.Locator)
			}
		}
		for _, class := range sortedKeys(removes) {
			slices.Sort(removes[class])
			if err := sink.Remove(ctx, class, removes[class]); err != nil {
				return err
			}
		}
		for _, class := range sortedKeys(upserts) {
			slices.Sort(upserts[class])
			if err := sink.Upsert(ctx, class, upserts[class]); err != nil {
				return err
			}
		}
		return nil
	})
}

// searchChanges is what the search index is owed by one write: a removed
// document that was current is deleted, and each affected one that became
// current is upserted and that stopped being current is deleted. A
// document current before and after is the same bytes, its hash, and owes
// nothing.
func searchChanges(removed, affected []string, was, now map[string]ProjectedState) []SearchChange {
	var changes []SearchChange
	for _, hash := range removed {
		if was[hash] == StateCurrent {
			changes = append(changes, SearchChange{hash, ClassMeeting, OpDelete})
		}
	}
	for _, hash := range affected {
		switch before, after := was[hash] == StateCurrent, now[hash] == StateCurrent; {
		case after && !before:
			changes = append(changes, SearchChange{hash, ClassMeeting, OpUpsert})
		case before && !after:
			changes = append(changes, SearchChange{hash, ClassMeeting, OpDelete})
		}
	}
	return changes
}

// digestsOf is each of hashes with its digest in known, "" where unknown.
func digestsOf(hashes []string, known map[string]string) map[string]string {
	out := make(map[string]string, len(hashes))
	for _, hash := range hashes {
		out[hash] = known[hash]
	}
	return out
}

func writtenHashes(documents []domain.StoredMeeting) []string {
	out := make([]string, 0, len(documents))
	for _, document := range documents {
		out = append(out, document.Hash)
	}
	return out
}

func overrideHashes(overrides []domain.Override) []string {
	out := make([]string, 0, len(overrides))
	for _, override := range overrides {
		out = append(out, override.Hash)
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}
