package pgprojection_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
)

func listed(locator, class, kind, date string, keys ...string) pgprojection.Document {
	return pgprojection.Document{
		Locator: locator, Class: class, Kind: kind, Date: date, Title: locator,
		HandleKeys: keys, Inputs: []string{"sha256:" + locator}, Item: []byte(`{"locator":"` + locator + `"}`), Body: "words of " + locator,
	}
}

func locators(documents []pgprojection.Document) []string {
	out := make([]string, 0, len(documents))
	for _, d := range documents {
		out = append(out, d.Locator)
	}
	return out
}

// S2.1: the listing is SELECT … ORDER BY date LIMIT with a cursor, newest
// first and undated last, prefiltered by kind or handle key, and fails
// closed until a replay loaded it.
func TestDocumentProjectionPagesNewestFirstAndPrefilters(t *testing.T) {
	store, _ := fresh(t)
	ctx := context.Background()

	if _, err := store.List(ctx, pgprojection.ListingQuery{Classes: []string{pgprojection.ClassMeeting}, All: true}); !errors.Is(err, pgprojection.ErrListingUnavailable) {
		t.Fatalf("a listing never replayed = %v; want ErrListingUnavailable", err)
	}
	rows := []pgprojection.Document{
		listed("m-ada", pgprojection.ClassMeeting, "meeting", "2026-11-02", "ada@acme.example"),
		listed("m-eve", pgprojection.ClassMeeting, "meeting", "2026-11-03", "eve@acme.example"),
		listed("s-pub", pgprojection.ClassConversation, "slack", "2026-11-01"),
		listed("z-undated", pgprojection.ClassLibrary, "zotero", ""),
		listed("c-held", pgprojection.ClassCapture, "teams", "", "ada@acme.example"),
	}
	if err := store.ReplayDocuments(ctx, []string{"meeting", "conversation", "library", "capture"}, rows); err != nil {
		t.Fatal(err)
	}
	classes := []string{pgprojection.ClassMeeting, pgprojection.ClassConversation, pgprojection.ClassLibrary}

	var all []string
	query := pgprojection.ListingQuery{Classes: classes, All: true, Limit: 2}
	for {
		page, err := store.List(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, locators(page.Documents)...)
		if query.Cursor = page.Next; query.Cursor == "" {
			break
		}
	}
	if want := []string{"m-eve", "m-ada", "s-pub", "z-undated"}; !slices.Equal(all, want) {
		t.Errorf("paged listing = %v; want %v", all, want)
	}

	page, err := store.List(ctx, pgprojection.ListingQuery{Classes: classes, Kinds: []string{"slack"}, Keys: []string{"ada@acme.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"m-ada", "s-pub"}; !slices.Equal(locators(page.Documents), want) {
		t.Errorf("ada's prefiltered listing = %v; want %v", locators(page.Documents), want)
	}

	touched, err := store.Holding(ctx, []string{"sha256:c-held"})
	if err != nil || !slices.Equal(locators(touched), []string{"c-held"}) || touched[0].Body != "words of c-held" {
		t.Errorf("rows holding c-held = %+v, %v; want that row alone, with its body", touched, err)
	}
}

// The hook sees every write's rows, upserted and removed, inside it; a
// replay removes what custody no longer holds.
func TestDocumentProjectionHookAndReplayRemoval(t *testing.T) {
	store, _ := fresh(t)
	ctx := context.Background()
	var upserted, removed []string
	store.SetOnDocuments(func(_ context.Context, _ pgx.Tx, up, gone []pgprojection.DocumentKey) error {
		for _, k := range up {
			upserted = append(upserted, k.Locator)
		}
		for _, k := range gone {
			removed = append(removed, k.Class+":"+k.Locator)
		}
		return nil
	})
	if err := store.ReplayDocuments(ctx, []string{"meeting"}, []pgprojection.Document{listed("a", "meeting", "meeting", "2026-01-01"), listed("b", "meeting", "meeting", "2026-01-02")}); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplayDocuments(ctx, []string{"meeting"}, []pgprojection.Document{listed("b", "meeting", "meeting", "2026-01-02")}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"a", "b", "b"}; !slices.Equal(upserted, want) || !slices.Equal(removed, []string{"meeting:a"}) {
		t.Errorf("hook saw upserted %v, removed %v; want %v and [meeting:a]", upserted, removed, want)
	}
	if got, err := store.Get(ctx, []string{"a", "b"}); err != nil || !slices.Equal(locators(got), []string{"b"}) {
		t.Errorf("after the second replay = %v, %v; want b alone", locators(got), err)
	}

	// A hook that fails fails the write: the outbox and the listing commit together.
	store.SetOnDocuments(func(context.Context, pgx.Tx, []pgprojection.DocumentKey, []pgprojection.DocumentKey) error {
		return errors.New("outbox down")
	})
	if err := store.WriteDocuments(ctx, pgprojection.DocumentChange{Remove: []string{"b"}}); err == nil {
		t.Fatal("a write whose hook failed succeeded")
	}
	if got, _ := store.Get(ctx, []string{"b"}); len(got) != 1 {
		t.Errorf("the failed write removed b anyway")
	}
}

func TestProjectionHeldBySelectsTheTouchedDocumentsAlone(t *testing.T) {
	store, _ := fresh(t)
	ctx := context.Background()
	if _, err := store.HeldBy(ctx, []string{"sha256:e1"}, nil); !errors.Is(err, pgprojection.ErrListingUnavailable) {
		t.Fatalf("before a replay: %v, want ErrListingUnavailable", err)
	}
	stored, held := fixtures(t)
	if err := meetingapp.NewProjected(store).Replay(ctx, stored, held, nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ hashes, captures, want []string }{
		{nil, []string{"y1"}, []string{"sha256:v2"}}, // v1 is displaced
		{nil, []string{"q1"}, []string{"sha256:e1"}}, // excluded counts
		{[]string{"sha256:e1"}, []string{"x2"}, []string{"sha256:e1", "sha256:r2"}},
		{nil, []string{"nothing"}, nil},
	} {
		got, err := store.HeldBy(ctx, c.hashes, c.captures)
		if err != nil {
			t.Fatal(err)
		}
		var hashes []string
		for _, document := range got {
			hashes = append(hashes, document.Hash)
		}
		if !slices.Equal(hashes, c.want) {
			t.Errorf("HeldBy(%v, %v) = %v, want %v", c.hashes, c.captures, hashes, c.want)
		}
	}
	got, err := store.HeldBy(ctx, []string{"sha256:e1"}, nil)
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Parts, []string{"q1"}) || !slices.Equal(got[0].Participants, []string{"ada@example.com"}) {
		t.Fatalf("e1 = %+v, %v; want its part and participant", got, err)
	}
}

// A purge's lineage is every document reached through shared captures,
// displaced and excluded ones included, as domain.Lineage reaches it.
func TestProjectionLineageReachesEveryAssemblyThroughSharedCaptures(t *testing.T) {
	store, _ := fresh(t)
	ctx := context.Background()
	if _, err := store.Lineage(ctx, []string{"sha256:e1"}); !errors.Is(err, pgprojection.ErrListingUnavailable) {
		t.Fatalf("before a replay: %v, want ErrListingUnavailable", err)
	}
	stored, held := fixtures(t)
	if err := meetingapp.NewProjected(store).Replay(ctx, stored, held, nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ seeds, want []string }{
		{[]string{"x2"}, []string{"sha256:r1", "sha256:r2"}},        // r2 holds x2, r1 shares x1
		{[]string{"sha256:v2"}, []string{"sha256:v1", "sha256:v2"}}, // v1 is displaced, still an assembly
		{[]string{"q1"}, []string{"sha256:e1"}},                     // excluded counts
		{[]string{"nothing"}, nil},
	} {
		got, err := store.Lineage(ctx, c.seeds)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("Lineage(%v) = %v, want %v", c.seeds, got, c.want)
		}
	}
}

// A copy catches up by the rows a write touched: Changes after a version
// is what was put and removed since, and no older row; a version before
// the last replay is answered Whole, its removals no longer held.
func TestDocumentProjectionChangesAreTheRowsWrittenSince(t *testing.T) {
	store, _ := fresh(t)
	ctx := context.Background()
	if _, err := store.Changes(ctx, 0); !errors.Is(err, pgprojection.ErrListingUnavailable) {
		t.Fatalf("changes of a listing never replayed = %v; want ErrListingUnavailable", err)
	}
	all := []string{"meeting", "conversation", "library", "capture"}
	if err := store.ReplayDocuments(ctx, all, []pgprojection.Document{
		listed("a", "meeting", "meeting", "2026-01-01"), listed("b", "meeting", "meeting", "2026-01-02"), listed("c", "conversation", "slack", "2026-01-03"),
	}); err != nil {
		t.Fatal(err)
	}
	held, err := store.Version(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.Changes(ctx, held); err != nil || got.Whole || len(got.Put)+len(got.Removed) > 0 || got.Version != held {
		t.Fatalf("changes since the version held = %+v, %v; want none", got, err)
	}
	changed := listed("a", "meeting", "meeting", "2026-01-05")
	if err := store.WriteDocuments(ctx, pgprojection.DocumentChange{Put: []pgprojection.Document{changed, listed("d", "library", "zotero", "")}, Remove: []string{"b"}}); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteDocuments(ctx, pgprojection.DocumentChange{Remove: []string{"d"}}); err != nil {
		t.Fatal(err)
	}
	got, err := store.Changes(ctx, held)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(locators(got.Put), []string{"a"}) || got.Put[0].Date != "2026-01-05" || got.Put[0].Body != "" {
		t.Errorf("put since = %+v; want a alone, as rewritten, without its body", got.Put)
	}
	if !slices.Equal(got.Removed, []string{"b", "d"}) || got.Whole || got.Version != held+2 {
		t.Errorf("changes since = removed %v, whole %t, version %d; want [b d], false, %d", got.Removed, got.Whole, got.Version, held+2)
	}

	if err := store.ReplayDocuments(ctx, all, []pgprojection.Document{changed}); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Changes(ctx, held+2); err != nil || !got.Whole {
		t.Errorf("changes since a version before the replay = %+v, %v; want Whole", got, err)
	}
	replayed, _ := store.Version(ctx)
	if got, err := store.Changes(ctx, replayed); err != nil || got.Whole || len(got.Put)+len(got.Removed) > 0 {
		t.Errorf("changes since the replay = %+v, %v; want none", got, err)
	}
}

// A session's words can hold a NUL, which neither a Postgres text column nor
// jsonb holds: the row is listed without it rather than not listed at all
// (2026-12-02, "invalid byte sequence for encoding UTF8: 0x00").
func TestDocumentProjectionListsARowWithNUL(t *testing.T) {
	store, _ := fresh(t)
	ctx := context.Background()
	row := listed("s-nul", pgprojection.ClassCapture, "sessions", "2026-12-02")
	row.Title, row.Body = "a\x00b", "words\x00 of s-nul"
	row.Item = []byte(`{"locator":"s-nul","excerpt":"a\u0000b","kept":"\\u0000"}`)
	if err := store.ReplayDocuments(ctx, []string{"capture"}, []pgprojection.Document{row}); err != nil {
		t.Fatal(err)
	}
	page, err := store.List(ctx, pgprojection.ListingQuery{Classes: []string{pgprojection.ClassCapture}, All: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Documents) != 1 || page.Documents[0].Title != "ab" {
		t.Fatalf("listed %+v; want s-nul titled ab", page.Documents)
	}
	if got := string(page.Documents[0].Item); !strings.Contains(got, `"ab"`) || !strings.Contains(got, `"\\u0000"`) {
		t.Fatalf("item %s; want the NUL gone and the escaped backslash kept", got)
	}
}
