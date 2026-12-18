package pgprojection_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// Listing writes owe the index their searchable rows, never a capture or a
// meeting row (an Apply owes those), and a roster change owes it every
// searchable document once; the same roster again owes nothing.
func TestProjectionSearchOutboxFollowsTheListingAndTheRoster(t *testing.T) {
	stored, held := fixtures(t)
	ctx := context.Background()
	store, pool := fresh(t)
	store.SetOnDocuments(pgprojection.EnqueueSearch)
	projected := meetingapp.NewProjected(store)
	if err := projected.Apply(ctx, meetingapp.ProjectionChange{Written: []domain.StoredMeeting{stored[0]}, Overrides: held}); err != nil {
		t.Fatal(err)
	}
	sink := &index{held: map[string]bool{}}
	drainAll(t, projected, sink)

	if err := store.WriteDocuments(ctx, pgprojection.DocumentChange{Put: []pgprojection.Document{
		listed("slack-1", "conversation", "slack", "2026-11-01"),
		listed("paper-1", "library", "paper", "2026-11-02"),
		listed("custody-1", "capture", "slack", ""),
		listed("m-row", "meeting", "meeting", "2026-11-03"),
	}}); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteDocuments(ctx, pgprojection.DocumentChange{Remove: []string{"paper-1"}}); err != nil {
		t.Fatal(err)
	}
	sink.calls = nil
	drainAll(t, projected, sink)
	if want := []string{"remove library paper-1", "upsert conversation slack-1"}; !slices.Equal(sink.calls, want) {
		t.Fatalf("the listing writes sent %v, want %v", sink.calls, want)
	}

	for i, roster := range []string{"r1", "r1", "r2"} {
		changed, err := store.Regrant(ctx, roster)
		if err != nil {
			t.Fatal(err)
		}
		sink.calls = nil
		drainAll(t, projected, sink)
		owed := i != 1
		if changed != owed || (len(sink.calls) > 0) != owed {
			t.Fatalf("roster %s (#%d): changed %v, sent %v; want owed %v", roster, i, changed, sink.calls, owed)
		}
		if owed && (!slices.Contains(sink.calls, "upsert conversation slack-1") || !slices.Contains(sink.calls, "upsert meeting "+stored[0].Hash)) {
			t.Fatalf("a roster change sent %v; want every searchable document", sink.calls)
		}
	}
	var left int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM search_outbox").Scan(&left); err != nil || left != 0 {
		t.Fatalf("outbox holds %d (%v)", left, err)
	}
}

// The outbox answers how much it holds and since when, and none once drained.
func TestProjectionOutboxAnswersItsBacklog(t *testing.T) {
	ctx := context.Background()
	store, pool := fresh(t)
	store.SetOnDocuments(pgprojection.EnqueueSearch)
	if backlog, err := store.Outbox(ctx); err != nil || backlog.Depth != 0 || !backlog.Oldest.IsZero() {
		t.Fatalf("an empty outbox: %+v (%v), want none", backlog, err)
	}
	if err := store.WriteDocuments(ctx, pgprojection.DocumentChange{Put: []pgprojection.Document{
		listed("slack-1", "conversation", "slack", "2026-11-01"),
		listed("paper-1", "library", "paper", "2026-11-02"),
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE search_outbox SET enqueued_at = '2026-12-01T10:00:00Z' WHERE locator = 'paper-1'"); err != nil {
		t.Fatal(err)
	}
	backlog, err := store.Outbox(ctx)
	if err != nil || backlog.Depth != 2 || !backlog.Oldest.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("outbox = %+v (%v), want 2 since 2026-12-01T10:00Z", backlog, err)
	}
}
