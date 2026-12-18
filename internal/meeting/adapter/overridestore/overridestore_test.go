package overridestore_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	"github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

func anchor(label string) string { return "sha256:" + strings.Repeat(label, 64/len(label)) }

func override(kind domain.OverrideKind, first, second string) domain.Override {
	o := domain.Override{
		Kind:       kind,
		Anchors:    []string{first, second},
		Reason:     "the organizer reused the callId for their next standup",
		RecordedAt: time.Date(2026, 8, 20, 8, 0, 0, 0, time.UTC),
		RunID:      "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
	}
	if kind == domain.OverridePrefer {
		o.Anchors = []string{first}
	}
	return o
}

func newStore(t *testing.T) (overridestore.Store, string) {
	t.Helper()
	root := t.TempDir()
	return overridestore.New(localfs.New(root)), root
}

func TestPutNamesARecordForItsOwnHash(t *testing.T) {
	store, root := newStore(t)

	result, err := store.Put(context.Background(), override(domain.OverrideLink, anchor("aa"), anchor("bb")))
	if err != nil {
		t.Fatalf("Put() error = %v, want nil", err)
	}
	if !strings.HasPrefix(result.Hash, "sha256:") {
		t.Errorf("Hash = %q, want an algorithm-prefixed digest", result.Hash)
	}

	// Under <root>/meetings/overrides, one file each.
	want := filepath.Join(root, "meetings", "overrides", strings.TrimPrefix(result.Hash, "sha256:")+".override.json")
	if result.Path != want {
		t.Errorf("Path = %q, want %q", result.Path, want)
	}

	// The record carries no hash of its own. It cannot: the hash is of these
	// bytes, so a field holding it would have to be written before it existed.
	stored, err := os.ReadFile(result.Path)
	if err != nil {
		t.Fatalf("read stored override: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(stored, &fields); err != nil {
		t.Fatalf("stored record is not JSON: %v", err)
	}
	for _, absent := range []string{"hash", "overrideHash"} {
		if _, ok := fields[absent]; ok {
			t.Errorf("record carries %q, which is the name it is stored under", absent)
		}
	}
	if fields["runId"] != "019fda81-83cf-72d1-bd4a-f55b6715f8ae" {
		t.Errorf("runId = %v, want the run that authored it", fields["runId"])
	}
}

func TestPutRefusesARelationAlreadyInForce(t *testing.T) {
	store, _ := newStore(t)
	ctx := context.Background()

	first, err := store.Put(ctx, override(domain.OverrideSeparate, anchor("aa"), anchor("bb")))
	if err != nil {
		t.Fatalf("first Put() error = %v, want nil", err)
	}

	// The same relation named the other way round, with a different reason and
	// a different instant: still one belief, and the store holds it once.
	again := override(domain.OverrideSeparate, anchor("bb"), anchor("aa"))
	again.Reason = "a second thought about the same two artifacts"
	again.RecordedAt = again.RecordedAt.Add(time.Hour)

	result, err := store.Put(ctx, again)
	if !errors.Is(err, overridestore.ErrExists) {
		t.Fatalf("second Put() error = %v, want ErrExists", err)
	}
	// The refusal names the record that stands, because the caller's next
	// question is always which record it is — the sheet's link column, an
	// operator's Revokes. Reading it out of the error string is not an answer.
	if result.Hash != first.Hash {
		t.Errorf("refused Put() hash = %q, want the record in force %q", result.Hash, first.Hash)
	}
}

// A link and a separate over the same two captures are opposite assertions, so
// the second is not a duplicate of the first — it is how an operator changes
// their mind, and it says so with revokes.
func TestPutAcceptsTheOppositeAssertionAsARevocation(t *testing.T) {
	store, _ := newStore(t)
	ctx := context.Background()

	first, err := store.Put(ctx, override(domain.OverrideLink, anchor("aa"), anchor("bb")))
	if err != nil {
		t.Fatalf("first Put() error = %v, want nil", err)
	}

	second := override(domain.OverrideSeparate, anchor("aa"), anchor("bb"))
	second.Revokes = first.Hash
	if _, err := store.Put(ctx, second); err != nil {
		t.Fatalf("second Put() error = %v, want nil", err)
	}

	stored, err := store.List(ctx)
	if err != nil {
		t.Fatalf("List() error = %v, want nil", err)
	}
	// Both records are still there: the store is append-only, and what cappy
	// believed last week is part of what it holds.
	if len(stored) != 2 {
		t.Fatalf("List() returned %d records, want both", len(stored))
	}
	if inForce := domain.InForce(stored); len(inForce) != 1 || inForce[0].Kind != domain.OverrideSeparate {
		t.Fatalf("in force %v, want only the separate", inForce)
	}
}

// The relation check folds revocations, or an operator who revoked a link
// could never assert the same link again.
func TestPutAcceptsARelationWhoseEarlierRecordWasRevoked(t *testing.T) {
	store, _ := newStore(t)
	ctx := context.Background()

	first, err := store.Put(ctx, override(domain.OverrideLink, anchor("aa"), anchor("bb")))
	if err != nil {
		t.Fatalf("first Put() error = %v, want nil", err)
	}
	revocation := override(domain.OverrideSeparate, anchor("aa"), anchor("bb"))
	revocation.Revokes = first.Hash
	revoked, err := store.Put(ctx, revocation)
	if err != nil {
		t.Fatalf("revocation Put() error = %v, want nil", err)
	}

	third := override(domain.OverrideLink, anchor("aa"), anchor("bb"))
	third.Revokes = revoked.Hash
	third.Reason = "the transcript names the same attendees after all"
	if _, err := store.Put(ctx, third); err != nil {
		t.Fatalf("third Put() error = %v, want nil", err)
	}
}

func TestPutRefusesAnInvalidOverrideWithoutWritingAnything(t *testing.T) {
	store, root := newStore(t)

	invalid := override(domain.OverrideLink, anchor("aa"), anchor("bb"))
	invalid.Anchors = invalid.Anchors[:1]

	if _, err := store.Put(context.Background(), invalid); !errors.Is(err, domain.ErrOverrideAnchors) {
		t.Fatalf("Put() error = %v, want ErrOverrideAnchors", err)
	}
	if _, err := os.Stat(filepath.Join(root, "meetings", "overrides")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the overrides directory exists, and nothing valid was ever written")
	}
}

func TestListRoundTripsAnOverrideAndDerivesItsHashFromTheBytes(t *testing.T) {
	store, _ := newStore(t)
	ctx := context.Background()

	written := override(domain.OverridePrefer, anchor("aa"), "")
	result, err := store.Put(ctx, written)
	if err != nil {
		t.Fatalf("Put() error = %v, want nil", err)
	}

	stored, err := store.List(ctx)
	if err != nil {
		t.Fatalf("List() error = %v, want nil", err)
	}
	if len(stored) != 1 {
		t.Fatalf("List() returned %d records, want 1", len(stored))
	}

	got := stored[0]
	if got.Hash != result.Hash {
		t.Errorf("Hash = %q, want %q — the bytes are the identity", got.Hash, result.Hash)
	}
	if got.Kind != written.Kind || got.Reason != written.Reason || got.RunID != written.RunID {
		t.Errorf("read back %+v, want %+v", got, written)
	}
	if len(got.Anchors) != 1 || got.Anchors[0] != anchor("aa") {
		t.Errorf("Anchors = %v, want the one it was written with", got.Anchors)
	}
	if !got.RecordedAt.Equal(written.RecordedAt) {
		t.Errorf("RecordedAt = %v, want %v", got.RecordedAt, written.RecordedAt)
	}
}

// An empty store is an ordinary state — nobody has corrected anything — and
// not an error. Every refresh reads it, and most read nothing.
func TestListOnAStoreNothingHasBeenWrittenTo(t *testing.T) {
	store, _ := newStore(t)

	stored, err := store.List(context.Background())
	if err != nil {
		t.Fatalf("List() error = %v, want nil", err)
	}
	if len(stored) != 0 {
		t.Fatalf("List() returned %d records, want none", len(stored))
	}
}

// A record that fails the rules got there by something other than Put. Reading
// it as valid is how one hand-edited file would come to regroup a quarter of
// the meetings, so the read refuses instead.
func TestListRefusesARecordThatBreaksTheRules(t *testing.T) {
	store, root := newStore(t)
	ctx := context.Background()

	if _, err := store.Put(ctx, override(domain.OverrideLink, anchor("aa"), anchor("bb"))); err != nil {
		t.Fatalf("Put() error = %v, want nil", err)
	}

	dir := filepath.Join(root, "meetings", "overrides")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("read overrides dir: %v (%d entries)", err, len(entries))
	}
	path := filepath.Join(dir, entries[0].Name())
	tampered := `{"schemaVersion":1,"kind":"separate","anchors":["` + anchor("aa") + `","` + anchor("aa") +
		`"],"reason":"x","recordedAt":"2026-08-20T08:00:00Z","runId":"019fda81-83cf-72d1-bd4a-f55b6715f8ae"}`
	if err := os.WriteFile(path, []byte(tampered), 0o600); err != nil {
		t.Fatalf("rewrite record: %v", err)
	}

	if _, err := store.List(ctx); !errors.Is(err, domain.ErrOverrideIdenticalBytes) {
		t.Fatalf("List() error = %v, want ErrOverrideIdenticalBytes", err)
	}
}

func TestListRefusesARecordFromALaterBuild(t *testing.T) {
	store, root := newStore(t)
	ctx := context.Background()

	dir := filepath.Join(root, "meetings", "overrides")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatalf("make overrides dir: %v", err)
	}
	future := `{"schemaVersion":2,"kind":"link","anchors":["` + anchor("aa") + `","` + anchor("bb") +
		`"],"reason":"from a build that is not this one","recordedAt":"2026-08-20T08:00:00Z","runId":"r"}`
	if err := os.WriteFile(filepath.Join(dir, "aa.override.json"), []byte(future), 0o600); err != nil {
		t.Fatalf("write record: %v", err)
	}

	_, err := store.List(ctx)
	if err == nil || !strings.Contains(err.Error(), "schema version") {
		t.Fatalf("List() error = %v, want it to name the version it cannot read", err)
	}
}
