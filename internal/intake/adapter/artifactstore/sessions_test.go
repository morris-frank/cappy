package artifactstore_test

import (
	"context"
	"slices"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

// A session's earlier captures are found by its name alone and removed once
// a later one is kept; never the kept one, another session's, or a capture
// of another source, whatever the caller believed.
func TestASupersededSessionIsRemovedBesideItsLatestCapture(t *testing.T) {
	ctx := context.Background()
	objects := objectstoretest.NewMemory()
	store := artifactstore.New(objects, nil)
	put := func(body, locator string, kind domain.SourceKind) string {
		t.Helper()
		result, err := store.Put(ctx, request(body, func(r *artifactstore.Request) {
			r.Source = domain.Source{Kind: kind, Locator: locator}
			r.MediaType, r.OnChanged = "application/jsonl", artifactstore.OnChangedCapture
			r.AgentSession = []byte("{}\n")
		}))
		if err != nil {
			t.Fatalf("Put(%s) error = %v", locator, err)
		}
		return result.Key
	}
	first := put("one\n", "claude-code/a", domain.SourceKindSessions)
	second := put("one\ntwo\n", "claude-code/a", domain.SourceKindSessions)
	latest := put("one\ntwo\nthree\n", "claude-code/a", domain.SourceKindSessions)
	other := put("one\n", "claude-code/b", domain.SourceKindSessions)
	teams := put("one\n", "claude-code/a", domain.SourceKindTeams)

	superseded, err := store.SupersededSessions(ctx, latest)
	slices.Sort(superseded)
	if want := []string{first, second}; err != nil || !slices.Equal(superseded, want) {
		t.Fatalf("SupersededSessions(latest) = %v, %v; want %v", superseded, err, want)
	}
	for _, refused := range []struct{ key, keep string }{{latest, latest}, {other, latest}, {teams, latest}, {first, teams}} {
		if err := store.RemoveSupersededSession(ctx, refused.key, refused.keep); err == nil {
			t.Errorf("RemoveSupersededSession(%s, keep %s) = nil, want a refusal", refused.key, refused.keep)
		}
	}
	for _, key := range superseded {
		if err := store.RemoveSupersededSession(ctx, key, latest); err != nil {
			t.Fatalf("RemoveSupersededSession(%s) = %v", key, err)
		}
	}
	held, _ := store.List(ctx, domain.SourceKindSessions)
	slices.Sort(held)
	want := []string{latest, other}
	slices.Sort(want)
	if !slices.Equal(held, want) {
		t.Errorf("sessions held after = %v, want %v", held, want)
	}
	for _, gone := range []string{first, first + ".intake.json", first + ".session.json"} {
		if _, err := objects.Get(ctx, gone); err == nil {
			t.Errorf("the superseded capture left %s", gone)
		}
	}
}
