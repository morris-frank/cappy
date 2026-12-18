package main

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakenote "github.com/morris-frank/cappy/internal/intake/adapter/note"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	publishapp "github.com/morris-frank/cappy/internal/publish/app"
	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

func sealedCaptureNote(kind intakedomain.SourceKind, locator, title, date string) string {
	return publishapp.Render(publishapp.Note{
		Type:       publishapp.TypeNote,
		Vocabulary: publishapp.CaptureVocabulary,
		Fields: []okf.Field{
			okf.Text("title", title),
			okf.Verbatim("date", date),
			okf.Text("sourceKind", string(kind)),
			okf.Text("locator", locator),
		},
		Body:       "# " + title + "\n",
		Provenance: provenance.Block{Claim: provenance.Derived, Inputs: []string{contenthash.String(title)}},
	})
}

// A reader's vault is what render wrote from their copy: the meeting they
// attended under meetings/, a library item from its projection note with its
// facts, a conversation only for its participant — and nothing of a meeting
// they did not attend, unless their corpus-admin grant opens it on the page too.
func TestServeRendersEachReadersOwnVault(t *testing.T) {
	store := clitest.IsolatedStore(t)
	data := localfs.New(store)
	storeMeeting(t, store, meetingCapture("a", func(c *meetingdomain.Capture) {
		c.Participants = []meetingdomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example", Role: "attendee"}}
	}))
	putNoted(t, data, intakedomain.SourceKindZotero, "zotero/users/1/items/ABC", "the paper", sealedCaptureNote(intakedomain.SourceKindZotero, "zotero/users/1/items/ABC", "Soil carbon", "2026-10-01"))
	putNoted(t, data, intakedomain.SourceKindSlack, "slack/C1/1.2", "the thread", sealedCaptureNote(intakedomain.SourceKindSlack, "slack/C1/1.2", "A thread", "2026-10-02"), "ada@acme.example")
	corpus := teamCorpus{sources: []intakedomain.SourceKind{intakedomain.SourceKindZotero}}

	vault := func(who string) map[string]corpusapp.VaultFile {
		files, err := corpus.Files(corpusapp.WithReader(context.Background(), who))
		if err != nil {
			t.Fatal(err)
		}
		byPath := map[string]corpusapp.VaultFile{}
		for _, f := range files {
			byPath[f.Path] = f
		}
		return byPath
	}

	ada := vault("ada@acme.example")
	var meetings []string
	for path := range ada {
		if strings.HasPrefix(path, "meetings/") {
			meetings = append(meetings, path)
		}
	}
	if len(meetings) != 1 || !strings.Contains(string(ada[meetings[0]].Data), "Soil trial interpretation") {
		t.Fatalf("ada's vault %v", slices.Collect(func(yield func(string) bool) {
			for p := range ada {
				yield(p)
			}
		}))
	}
	paper := ada["Zotero/zotero users 1 items ABC.md"]
	if paper.Source != "zotero" || paper.Date != "2026-10-01" || paper.CapturedAt.IsZero() || !strings.Contains(string(paper.Data), "Soil carbon") {
		t.Fatalf("the paper %+v", paper)
	}
	if _, ok := ada["Slack/2026-10-02 A thread.md"]; !ok {
		t.Fatal("ada's own conversation is missing from Slack/, under its date and title")
	}

	eve := vault("eve@acme.example")
	if len(eve) != 1 || eve["Zotero/zotero users 1 items ABC.md"].Data == nil {
		t.Fatalf("eve's vault holds %d files", len(eve))
	}
	corpus.admins = []string{"eve@acme.example"}
	admin := vault("eve@acme.example")
	if len(admin) != len(ada) {
		t.Fatalf("admin eve's vault holds %d files, want %d: the grant syncs everything she can read", len(admin), len(ada))
	}
	for path, file := range ada {
		if string(admin[path].Data) != string(file.Data) {
			t.Errorf("admin eve's vault is missing or changed %s", path)
		}
	}
	if bob := vault("bob@acme.example"); len(bob) != 1 {
		t.Fatalf("non-admin bob's vault holds %d files, want only the public paper", len(bob))
	}
	corpus.admins = nil
	if eve := vault("eve@acme.example"); len(eve) != 1 {
		t.Fatalf("eve's vault holds %d files after revoking her grant, want only the public paper", len(eve))
	}
}

// A conversation's vault folder is its source as the corpus nav names it,
// each its own, so a reader finds Slack/ in the vault where Slack is on the
// page.
func TestVaultConversationFoldersAreTheCorpusSourceNames(t *testing.T) {
	seen := map[string]bool{}
	for _, kind := range []intakedomain.SourceKind{intakedomain.SourceKindSlack, intakedomain.SourceKindHubSpot} {
		folder, ok := intakenote.Folder(kind)
		if want := (corpusapp.Entry{Source: string(kind)}).SourceLabel(); !ok || folder != want {
			t.Errorf("a %s note lands in %q, the corpus names the source %q", kind, folder, want)
		}
		if seen[folder] {
			t.Errorf("%s/ holds two sources", folder)
		}
		seen[folder] = true
	}
}

// A snapshot is the reader's own: kept under a cursor Keep mints, read back
// by them alone, and a cursor nobody minted is none.
func TestServeKeepsEachReadersVaultSnapshots(t *testing.T) {
	clitest.IsolatedStore(t)
	corpus := teamCorpus{}
	ada := corpusapp.WithReader(context.Background(), "ada@acme.example")
	cursor, err := corpus.Keep(ada, map[string]string{"meetings/a.md": "sha256:x"})
	if err != nil {
		t.Fatal(err)
	}
	if manifest, ok, err := corpus.Snapshot(ada, cursor); err != nil || !ok || manifest["meetings/a.md"] != "sha256:x" {
		t.Fatalf("ada's snapshot %v %v %v", manifest, ok, err)
	}
	if _, ok, _ := corpus.Snapshot(corpusapp.WithReader(context.Background(), "eve@acme.example"), cursor); ok {
		t.Fatal("eve read ada's snapshot")
	}
	if _, ok, _ := corpus.Snapshot(ada, "../"+cursor); ok {
		t.Fatal("a cursor nobody minted was read")
	}
}

// The cursor and version a vault-changes answer kept are the reader's own,
// read back after a restart, and a later one replaces them (P3).
func TestServeKeepsEachReadersVaultVersion(t *testing.T) {
	clitest.IsolatedStore(t)
	corpus := teamCorpus{}
	ada, eve := corpusapp.WithReader(context.Background(), "ada@acme.example"), corpusapp.WithReader(context.Background(), "eve@acme.example")
	for _, version := range []string{"v1", "v2"} {
		if err := corpus.KeepVersion(ada, "c-"+version, version); err != nil {
			t.Fatal(err)
		}
		if cursor, got, err := corpus.KeptVersion(ada); err != nil || cursor != "c-"+version || got != version {
			t.Fatalf("ada's kept version %q %q %v, want c-%s %s", cursor, got, err, version, version)
		}
	}
	if cursor, version, err := corpus.KeptVersion(eve); err != nil || cursor != "" || version != "" {
		t.Fatalf("eve read %q %q %v, want nothing", cursor, version, err)
	}
}

// rendersCounted is a vault that counts its renders.
type rendersCounted struct {
	teamCorpus
	renders *atomic.Int64
}

func (r rendersCounted) Files(ctx context.Context) ([]corpusapp.VaultFile, error) {
	r.renders.Add(1)
	return r.teamCorpus.Files(ctx)
}

// A desk's poll with nothing changed is answered from what serve holds: no
// render and no read of the bucket, the index and its listings included (P3).
func TestServeAnswersAnUnchangedVaultPollFromWhatItHolds(t *testing.T) {
	store := clitest.IsolatedStore(t)
	data := localfs.New(store)
	putNoted(t, data, intakedomain.SourceKindZotero, "zotero/users/1/items/ABC", "the paper", sealedCaptureNote(intakedomain.SourceKindZotero, "zotero/users/1/items/ABC", "Soil carbon", "2026-10-01"))
	corpus, err := gatherPass(t.Context(), data, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	counting := &countingStore{Store: data}
	vault := rendersCounted{teamCorpus{sources: []intakedomain.SourceKind{intakedomain.SourceKindZotero}, index: &corpusIndex{data: counting, fixed: corpus, digest: "v1"}}, new(atomic.Int64)}
	answers := corpusapp.NewAnswers(vault.teamCorpus, nil).WithVault(vault)
	ada := corpusapp.WithReader(t.Context(), "ada@acme.example")

	poll := func(since string) corpusapp.VaultChangesResult {
		t.Helper()
		for range 100 {
			result, err := answers.VaultChanges(ada, since)
			if errors.Is(err, corpusapp.ErrVaultRendering) {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			return result.Data.(corpusapp.VaultChangesResult)
		}
		t.Fatal("the vault never rendered")
		return corpusapp.VaultChangesResult{}
	}
	first := poll("")
	if !first.Reset || len(first.Files) == 0 || vault.renders.Load() != 1 {
		t.Fatalf("the first poll %+v after %d renders, want the whole vault from one", first, vault.renders.Load())
	}
	reads := counting.reads()
	if again := poll(first.Cursor); again.Cursor != first.Cursor || len(again.Files) != 0 || len(again.Removed) != 0 {
		t.Fatalf("an unchanged poll answered %+v", again)
	}
	if vault.renders.Load() != 1 || counting.reads() != reads {
		t.Fatalf("an unchanged poll rendered %d times and read the bucket %d times, want neither", vault.renders.Load()-1, counting.reads()-reads)
	}
}

// A vault's version holds while nothing its render reads changes, and moves
// with the listing, an override record and access granted by corpus-admin;
// on the live projection, with no listing, it is unknown.
func TestServeVaultVersionMovesWithWhatTheRenderReads(t *testing.T) {
	store := clitest.IsolatedStore(t)
	data := localfs.New(store)
	ada := corpusapp.WithReader(context.Background(), "ada@acme.example")
	var held *indexedCorpus
	index := func(markdown string) {
		t.Helper()
		held = &indexedCorpus{
			Library: []indexedConversation{{Document: searchdomain.Document{Locator: "zotero/users/1/items/ABC", Markdown: markdown}}},
			Documents: []heldDocument{{
				HeldDocument: corpusapp.HeldDocument{Hash: contenthash.String("bob's meeting")},
				Participants: []meetingdomain.Participant{{Handle: "bob@acme.example", Role: "attendee"}},
			}},
		}
	}
	version := func(corpus teamCorpus) string {
		t.Helper()
		v, err := corpus.Version(ada)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	indexed := func() teamCorpus {
		if held == nil {
			return teamCorpus{index: &corpusIndex{data: data}}
		}
		return teamCorpus{index: &corpusIndex{data: data, fixed: held, digest: contenthash.String(held.Library[0].Markdown)}}
	}

	if v := version(indexed()); v != "" {
		t.Fatalf("no index held: version %q, want unknown", v)
	}
	index("# Soil carbon")
	first := version(indexed())
	if first == "" || version(indexed()) != first {
		t.Fatalf("an unchanged corpus moved its version from %q", first)
	}
	index("# Soil carbon, revised")
	second := version(indexed())
	if second == first {
		t.Fatal("a new index kept the version")
	}
	if err := data.Create(t.Context(), "meetings/overrides/aa.override.json", strings.NewReader("{}")); err != nil {
		t.Fatal(err)
	}
	third := version(indexed())
	if third == second {
		t.Fatal("an override record kept the version")
	}
	admin := indexed()
	admin.admins = []string{"ada@acme.example"}
	granted := version(admin)
	if granted == third || version(admin) != granted {
		t.Fatal("granting corpus-admin must change the version, then hold it while access is unchanged")
	}
	admin.admins = nil
	if version(admin) != third {
		t.Fatal("revoking corpus-admin did not restore the attendee-scoped version")
	}
	if v := version(teamCorpus{}); v != "" {
		t.Fatalf("the live projection's version %q, want unknown", v)
	}
}

// A paper with its full text held is one research/ note, the paper's, in the
// full text's words: its /fulltext child, which shares its title and
// sourceUrl, is never a second note under a hash-suffixed name (seen on
// 3.109.0 for every open paper).
func TestServeRendersOneResearchNotePerPaper(t *testing.T) {
	store := clitest.IsolatedStore(t)
	data := localfs.New(store)
	const paper, fulltext = "literature/doi/10.1101/soil", "literature/doi/10.1101/soil/fulltext"
	for _, held := range []struct{ locator, body, note string }{
		{paper, "the record", sealedCaptureNote(intakedomain.SourceKindLiterature, paper, "Soil carbon", "2026-10-01")},
		{fulltext, "the jats", publishapp.Render(publishapp.Note{
			Type:       publishapp.TypeNote,
			Vocabulary: publishapp.CaptureVocabulary,
			Fields: []okf.Field{
				okf.Text("title", "Soil carbon"),
				okf.Verbatim("date", "2026-10-01"),
				okf.Text("sourceKind", string(intakedomain.SourceKindLiterature)),
				okf.Text("locator", fulltext),
			},
			Body:       "# Soil carbon\n\nThe full words.\n",
			Provenance: provenance.Block{Claim: provenance.Derived, Inputs: []string{contenthash.String("the jats")}},
		})},
	} {
		putTitled(t, data, held.locator, "Soil carbon", held.body, held.note)
	}
	corpus := teamCorpus{sources: []intakedomain.SourceKind{intakedomain.SourceKindLiterature}}
	files, err := corpus.Files(corpusapp.WithReader(context.Background(), "ada@acme.example"))
	if err != nil {
		t.Fatal(err)
	}
	var research []corpusapp.VaultFile
	for _, f := range files {
		if strings.HasPrefix(f.Path, "research/") {
			research = append(research, f)
		}
	}
	if len(research) != 1 || research[0].Path != "research/Soil carbon.md" {
		t.Fatalf("research/ holds %v, want the paper's note alone", slices.Collect(func(yield func(string) bool) {
			for _, f := range research {
				yield(f.Path)
			}
		}))
	}
	if !strings.Contains(string(research[0].Data), "The full words.") {
		t.Fatalf("the paper's note does not carry its full text's words:\n%s", research[0].Data)
	}
}

// putTitled holds a literature capture titled title, with note as its
// projection note.
func putTitled(t *testing.T, data objectstore.Store, locator, title, body, note string) {
	t.Helper()
	_, err := artifactstore.New(data, nil).Put(context.Background(), artifactstore.Request{
		IntakeID:     intakedomain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715" + contenthash.String(locator)[7:11]),
		RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindLiterature, Locator: locator},
		ArtifactKind: intakedomain.KindDocument,
		MediaType:    "application/xml",
		CapturedAt:   time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC),
		Body:         strings.NewReader(body),
		Association:  intakedomain.Association{Title: title, SourceURL: "https://doi.org/10.1101/soil"},
	})
	if err != nil {
		t.Fatal(err)
	}
	key, err := artifact.ProjectionKey(contenthash.String(body))
	if err != nil {
		t.Fatal(err)
	}
	if err := data.Create(context.Background(), key, strings.NewReader(note)); err != nil {
		t.Fatal(err)
	}
}

// putHeldSession holds body as an agent session of owner's, as putSession
// does, captured at.
func putHeldSession(t *testing.T, data objectstore.Store, owner, locator, title, body string, at time.Time) {
	t.Helper()
	_, err := artifactstore.New(data, nil).Put(context.Background(), artifactstore.Request{
		IntakeID:     intakedomain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715" + contenthash.String(locator + body)[7:11]),
		RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindSessions, Locator: locator},
		ArtifactKind: "claude-code",
		MediaType:    sessionMediaType,
		CapturedAt:   at,
		OnChanged:    artifactstore.OnChangedCapture,
		Body:         strings.NewReader(body),
		Association: intakedomain.Association{
			OccurredAt:          time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC),
			OccurredAtSource:    intakedomain.DateSourceProvided,
			OccurredAtPrecision: intakedomain.DatePrecisionDateTime,
			Title:               title,
			Participants:        []intakedomain.Participant{{Handle: owner, Role: "sender"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A reader's vault holds every session they may read under sessions/, as
// the JSONL custody holds — its newest capture, a resumed session's earlier
// one never beside it — named by day, title and short id, its bytes read
// only for the page that sends them; another's session is not theirs.
func TestServeRendersTheReadersSessionsAsTheirJSONL(t *testing.T) {
	data := localfs.New(clitest.IsolatedStore(t))
	first := `{"type":"user","message":"nitrogen"}` + "\n"
	resumed := first + `{"type":"user","message":"and phosphorus"}` + "\n"
	putHeldSession(t, data, "ada@acme.example", "claude-code/0f9e8d7c-6b5a-4321", "Soil nitrogen", first, time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC))
	putHeldSession(t, data, "ada@acme.example", "claude-code/0f9e8d7c-6b5a-4321", "Soil nitrogen", resumed, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	putHeldSession(t, data, "bob@acme.example", "claude-code/11112222-3333", "Bob's own", first, time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC))

	files, err := teamCorpus{}.Files(corpusapp.WithReader(context.Background(), "ada@acme.example"))
	if err != nil {
		t.Fatal(err)
	}
	var sessions []corpusapp.VaultFile
	for _, f := range files {
		if strings.HasPrefix(f.Path, "sessions/") {
			sessions = append(sessions, f)
		}
	}
	if len(sessions) != 1 {
		t.Fatalf("ada's sessions %+v", sessions)
	}
	got := sessions[0]
	if got.Path != "sessions/2026-11-30 Soil nitrogen 0f9e8d7c.jsonl" || got.Source != "sessions" || got.Kind != "claude-code" ||
		got.Date != "2026-11-30" || got.Data != nil || got.Read == nil || got.Digest != contenthash.String(resumed) {
		t.Fatalf("ada's session %+v", got)
	}
	read, err := got.Read(context.Background())
	if err != nil || string(read) != resumed {
		t.Fatalf("the session read %q, %v; want its newest held bytes", read, err)
	}
}
