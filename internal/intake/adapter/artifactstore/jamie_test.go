package artifactstore_test

import (
	"context"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

// A refetched Jamie meeting's earlier capture is found by its name alone and
// removed once Jamie's later answer is kept; never the kept one, another
// meeting's, or another source's. HeldLatest then answers the kept one, so a
// pass does not fetch the meeting as though nothing were held.
func TestASupersededJamieCaptureIsRemovedBesideJamiesLaterAnswer(t *testing.T) {
	ctx := context.Background()
	objects := objectstoretest.NewMemory()
	store := artifactstore.New(objects, nil)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	put := func(body, locator string, kind domain.SourceKind, captured time.Time) string {
		t.Helper()
		result, err := store.Put(ctx, request(body, func(r *artifactstore.Request) {
			r.Source = domain.Source{Kind: kind, Locator: locator}
			r.MediaType, r.OnChanged, r.CapturedAt = "application/json", artifactstore.OnChangedCapture, captured
		}))
		if err != nil {
			t.Fatalf("Put(%s) error = %v", locator, err)
		}
		return result.Key
	}
	first := put(`{"transcript":""}`, "jamie/meetings/mtg_a", domain.SourceKindJamie, at)
	latest := put(`{"transcript":"words"}`, "jamie/meetings/mtg_a", domain.SourceKindJamie, at.Add(time.Hour))
	other := put(`{"transcript":""}`, "jamie/meetings/mtg_b", domain.SourceKindJamie, at)
	teams := put(`{"transcript":""}`, "jamie/meetings/mtg_a", domain.SourceKindTeams, at)

	superseded, err := store.SupersededJamie(ctx, latest)
	if err != nil || len(superseded) != 1 || superseded[0] != first {
		t.Fatalf("SupersededJamie(latest) = %v, %v; want [%s]", superseded, err, first)
	}
	if _, err := store.SupersededJamie(ctx, teams); err == nil {
		t.Error("SupersededJamie(a Teams capture) = nil, want a refusal")
	}
	for _, refused := range []struct{ key, keep string }{{latest, latest}, {other, latest}, {teams, latest}, {first, teams}} {
		if err := store.RemoveSupersededJamie(ctx, refused.key, refused.keep); err == nil {
			t.Errorf("RemoveSupersededJamie(%s, keep %s) = nil, want a refusal", refused.key, refused.keep)
		}
	}
	if err := store.RemoveSupersededJamie(ctx, first, latest); err != nil {
		t.Fatalf("RemoveSupersededJamie(first) = %v", err)
	}
	for _, gone := range []string{first, first + ".intake.json"} {
		if _, err := objects.Get(ctx, gone); err == nil {
			t.Errorf("the superseded capture left %s", gone)
		}
	}
	held, ok, err := store.HeldLatest(ctx, request("", func(r *artifactstore.Request) {
		r.Source = domain.Source{Kind: domain.SourceKindJamie, Locator: "jamie/meetings/mtg_a"}
		r.MediaType = "application/json"
	}))
	if err != nil || !ok || held.Key != latest {
		t.Errorf("HeldLatest = %s, %v, %v; want %s held", held.Key, ok, err, latest)
	}
}
