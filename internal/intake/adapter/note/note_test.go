package note_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/note"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	publish "github.com/morris-frank/cappy/internal/publish/app"
)

func capture(kind domain.SourceKind, locator, title, mediaType string) domain.StoredCapture {
	return domain.StoredCapture{Key: "intake/" + string(kind) + "/x", Intake: domain.Intake{
		Source:      domain.Source{Kind: kind, Locator: locator},
		Artifact:    domain.CapturedArtifact{Ref: artifact.Ref{MediaType: mediaType}},
		Association: domain.Association{Title: title},
	}}
}

// derived is a note as extract/app's RenderNote seals one: publish-typed, the
// facts as frontmatter, the words alone inside the fence.
func derived(kind domain.SourceKind, locator, title, date string) string {
	return publish.Render(publish.Note{
		Type:       publish.TypeNote,
		Vocabulary: publish.CaptureVocabulary,
		Fields: []okf.Field{
			okf.Text("title", title),
			okf.Verbatim("date", date),
			okf.Text("sourceKind", string(kind)),
			okf.Text("locator", locator),
			okf.List("authors", []string{"Ada Lovelace"}),
		},
		Body:       "# " + title + "\n\nThe words.\n",
		Provenance: provenance.Block{Claim: provenance.Derived, Inputs: []string{"sha256:abc"}},
	})
}

// notes is the note store as far as this package leans on it, publish's
// vault reduced: the first name that is free, or holds a note of one of the
// publication's identities, is the note's; there a free name is written, a
// note whose territory is intact under the publication's vocabulary is
// updated or left unchanged, and anything else is stale. The real store is
// the composition root's, and cmd's tests write through it.
type notes struct{ files objectstore.Store }

func (n notes) Publish(ctx context.Context, publication publish.Publication) (publish.Result, error) {
	for _, key := range publication.Names {
		held, err := n.files.Get(ctx, key)
		if errors.Is(err, objectstore.ErrNotFound) {
			err = n.files.Create(ctx, key, strings.NewReader(publish.Render(publication.Note)))
			return publish.Result{Outcome: publish.OutcomePublished, Path: key}, err
		}
		if err != nil {
			return publish.Result{}, err
		}
		existing := string(held.Data)
		if !slices.Contains(publication.Identities, okf.Value(existing, publication.IdentityKey)) {
			continue
		}
		if !publish.Intact(existing, publication.Note.Vocabulary) {
			return publish.Result{Outcome: publish.OutcomeStale, Path: key}, nil
		}
		updated, err := publish.Update(existing, publication.Note)
		if err != nil || updated == existing {
			return publish.Result{Outcome: publish.OutcomeUnchanged, Path: key}, err
		}
		return publish.Result{Outcome: publish.OutcomeUpdated, Path: key}, n.files.Replace(ctx, key, []byte(updated), held.Generation)
	}
	return publish.Result{}, errors.New("every name holds another note")
}

func publisher(root string) note.Publisher {
	return note.New(notes{localfs.New(root)}, localfs.New(root))
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The vault note is the derived note, byte for byte, in its source's folder
// under the capture's title; published again it is unchanged.
func TestPublishWritesTheDerivedNoteUnchanged(t *testing.T) {
	root := t.TempDir()
	item := note.Item{
		Capture: capture(domain.SourceKindLink, "https://example.com/a", "A page: read", "text/html"),
		Note:    derived(domain.SourceKindLink, "https://example.com/a", "A page: read", "2026-10-01"),
	}
	result, err := publisher(root).Publish(t.Context(), item)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != publish.OutcomePublished || result.Attachment != "" {
		t.Fatalf("result = %+v, want one note published and nothing beside it", result)
	}
	if got := read(t, filepath.Join(root, "links", "A page read.md")); got != item.Note {
		t.Errorf("the vault note is not the derived note:\n%s\nwant:\n%s", got, item.Note)
	}
	if again, err := publisher(root).Publish(t.Context(), item); err != nil || again.Outcome != publish.OutcomeUnchanged {
		t.Errorf("published again: %+v, %v, want unchanged", again, err)
	}
	if !publisher(root).Held(t.Context(), item) {
		t.Error("Held() = false for the note just written")
	}
}

// A PDF lands beside its note, under the note's name, and the note links it in
// its frontmatter, its words untouched.
func TestPublishLaysAPDFBesideItsNoteAndLinksIt(t *testing.T) {
	root := t.TempDir()
	pdf := []byte("%PDF-1.7 the paper")
	item := note.Item{
		Capture: capture(domain.SourceKindZotero, "zotero/users/1/items/ABC", "Soil microbiome", "application/pdf"),
		Note:    derived(domain.SourceKindZotero, "zotero/users/1/items/ABC", "Soil microbiome", "2026-03-04"),
		File:    pdf,
	}
	if !note.Attached(item.Capture.Intake) {
		t.Fatal("Attached() = false for a PDF")
	}
	result, err := publisher(root).Publish(t.Context(), item)
	if err != nil {
		t.Fatal(err)
	}
	if result.Attachment != "Zotero/Soil microbiome.pdf" {
		t.Fatalf("attachment = %q, want the PDF beside the note", result.Attachment)
	}
	if got := read(t, filepath.Join(root, "Zotero", "Soil microbiome.pdf")); got != string(pdf) {
		t.Errorf("the PDF beside the note holds %q", got)
	}
	written := read(t, filepath.Join(root, "Zotero", "Soil microbiome.md"))
	if okf.Value(written, "attachment") != "[[Zotero/Soil microbiome.pdf]]" {
		t.Errorf("the note does not link its PDF:\n%s", written)
	}
	body, _ := okf.Region(written)
	want, _ := okf.Region(item.Note)
	if body != want {
		t.Errorf("the note's words changed beside its link:\n%s", written)
	}
	if again, err := publisher(root).Publish(t.Context(), item); err != nil || again.Outcome != publish.OutcomeUnchanged {
		t.Errorf("published again: %+v, %v, want unchanged", again, err)
	}
}

// A note cappy did not seal is refused rather than drawn again here, and a
// note somebody edited in the vault is reported stale and kept.
func TestPublishRefusesAnUnsealedNoteAndKeepsAnEdit(t *testing.T) {
	root := t.TempDir()
	item := note.Item{
		Capture: capture(domain.SourceKindFeed, "feed/item-1", "Ag news", "application/json"),
		Note:    "# Ag news\n\n- **when:** 2026-10-01\n",
	}
	if _, err := publisher(root).Publish(t.Context(), item); err == nil {
		t.Error("Publish() accepted a bullet-header markdown")
	}
	item.Note = derived(domain.SourceKindFeed, "feed/item-1", "Ag news", "2026-10-01")
	if _, err := publisher(root).Publish(t.Context(), item); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "news", "Ag news.md")
	edited := strings.Replace(read(t, path), "The words.", "The words, and mine.", 1)
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := publisher(root).Publish(t.Context(), item)
	if err != nil || result.Outcome != publish.OutcomeStale || read(t, path) != edited {
		t.Errorf("an edited note was not kept and reported stale: %+v, %v", result, err)
	}
}

// A note the desk wrote before notes were derived once — source, link and a
// body of its own — is rewritten as the derived note, not read as edited.
func TestPublishRewritesAnOlderDeskNote(t *testing.T) {
	root := t.TempDir()
	older := publish.Render(publish.Note{
		Vocabulary: []string{"source", "locator", "title", "date", "link"},
		Fields: []okf.Field{
			okf.Text("source", "zotero"), okf.Text("locator", "zotero/users/1/items/ABC"),
			okf.Text("title", "Soil microbiome"), okf.Text("date", "2026-03-04"), okf.Text("link", "https://doi.org/x"),
		},
		Body:       "The abstract.\n",
		Provenance: provenance.Block{Claim: provenance.Derived},
	})
	path := filepath.Join(root, "Zotero", "Soil microbiome.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	item := note.Item{
		Capture: capture(domain.SourceKindZotero, "zotero/users/1/items/ABC", "Soil microbiome", "application/json"),
		Note:    derived(domain.SourceKindZotero, "zotero/users/1/items/ABC", "Soil microbiome", "2026-03-04"),
	}
	result, err := publisher(root).Publish(t.Context(), item)
	if err != nil || result.Outcome != publish.OutcomeUpdated {
		t.Fatalf("an older desk note was not rewritten: %+v, %v", result, err)
	}
	if got := read(t, path); got != item.Note {
		t.Errorf("the rewritten note is not the derived note:\n%s", got)
	}
}

// news/ keeps a window by each note's own date: an aged-out note cappy wrote
// goes, a hand-made file and a note in library/ stay.
func TestPruneDeletesOnlyAgedOutNotesCappyWrote(t *testing.T) {
	root := t.TempDir()
	day := func(s string) time.Time {
		at, err := time.Parse(time.DateOnly, s)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	for _, item := range []note.Item{
		{Capture: capture(domain.SourceKindFeed, "feed/old", "Old news", "application/json"), Note: derived(domain.SourceKindFeed, "feed/old", "Old news", "2026-08-01")},
		{Capture: capture(domain.SourceKindFeed, "feed/fresh", "Fresh news", "application/json"), Note: derived(domain.SourceKindFeed, "feed/fresh", "Fresh news", "2026-10-10")},
		{Capture: capture(domain.SourceKindZotero, "zotero/old", "Old book", "application/json"), Note: derived(domain.SourceKindZotero, "zotero/old", "Old book", "2020-01-01")},
	} {
		if _, err := publisher(root).Publish(t.Context(), item); err != nil {
			t.Fatal(err)
		}
	}
	mine := filepath.Join(root, "news", "mine.md")
	if err := os.WriteFile(mine, []byte("---\nsourceKind: \"feed\"\ndate: 2020-01-01\n---\n\nMine.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	retention := note.NewRetention(day("2026-10-16"), 0, 0)
	if !retention.Expired(domain.SourceKindFeed, "2026-08-01") || retention.Expired(domain.SourceKindZotero, "2020-01-01") {
		t.Error("Expired() disagrees with news/' 30 days and library/'s none")
	}
	pruned, err := publisher(root).Prune(t.Context(), retention)
	if err != nil || len(pruned.Failed) != 0 {
		t.Fatal(err, pruned.Failed)
	}
	if len(pruned.Removed) != 1 || pruned.Removed[0] != "news/Old news.md" {
		t.Errorf("pruned %v, want only the aged-out news note", pruned.Removed)
	}
	for _, kept := range []string{"news/Fresh news.md", "news/mine.md", "Zotero/Old book.md"} {
		if _, err := os.Stat(filepath.Join(root, kept)); err != nil {
			t.Errorf("%s was not kept: %v", kept, err)
		}
	}
}

// library/ keeps a Zotero item's note while custody holds the item: a note
// cappy wrote of one it no longer holds goes, and an edited note, a
// hand-made file and another source's note stay.
func TestPruneUnheldDeletesOnlyZoteroNotesCappyWroteOfItemsNoLongerHeld(t *testing.T) {
	root := t.TempDir()
	for _, item := range []note.Item{
		{Capture: capture(domain.SourceKindZotero, "zotero/held", "Held", "application/json"), Note: derived(domain.SourceKindZotero, "zotero/held", "Held", "2026-01-01")},
		{Capture: capture(domain.SourceKindZotero, "zotero/gone", "Gone", "application/json"), Note: derived(domain.SourceKindZotero, "zotero/gone", "Gone", "2026-01-01")},
		{Capture: capture(domain.SourceKindZotero, "zotero/edited", "Edited", "application/json"), Note: derived(domain.SourceKindZotero, "zotero/edited", "Edited", "2026-01-01")},
		{Capture: capture(domain.SourceKindLink, "https://example.org", "A page", "text/html"), Note: derived(domain.SourceKindLink, "https://example.org", "A page", "2026-01-01")},
	} {
		if _, err := publisher(root).Publish(t.Context(), item); err != nil {
			t.Fatal(err)
		}
	}
	edited := filepath.Join(root, "Zotero", "Edited.md")
	if err := os.WriteFile(edited, []byte(strings.Replace(read(t, edited), "The words.", "Mine.", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(root, "Zotero", "mine.md")
	if err := os.WriteFile(mine, []byte("---\nsourceKind: \"zotero\"\nlocator: \"zotero/mine\"\n---\n\nMine.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pruned, err := publisher(root).PruneUnheld(t.Context(), map[string]bool{"zotero/held": true})
	if err != nil || len(pruned.Failed) != 0 {
		t.Fatal(err, pruned.Failed)
	}
	if len(pruned.Removed) != 1 || pruned.Removed[0] != "Zotero/Gone.md" {
		t.Errorf("pruned %v, want only the unheld item's note", pruned.Removed)
	}
	for _, kept := range []string{"Zotero/Held.md", "Zotero/Edited.md", "Zotero/mine.md", "links/A page.md"} {
		if _, err := os.Stat(filepath.Join(root, kept)); err != nil {
			t.Errorf("%s was not kept: %v", kept, err)
		}
	}
}

// A local file gets a note only where its words were converted; every other
// rendered kind always does, and a kind with no folder never.
func TestDrawnWantsALocalFilesWords(t *testing.T) {
	for _, c := range []struct {
		kind      domain.SourceKind
		projected bool
		want      bool
	}{
		{domain.SourceKindLocalFile, false, false},
		{domain.SourceKindLocalFile, true, true},
		{domain.SourceKindFeed, false, true},
		{domain.SourceKindTeams, true, false},
	} {
		if got := note.Drawn(c.kind, c.projected); got != c.want {
			t.Errorf("Drawn(%s, %t) = %t, want %t", c.kind, c.projected, got, c.want)
		}
	}
}

// A paper's full text folds into the paper's item, which keeps its own
// capture and takes the full text's note; a full text whose paper is not
// among the items, and anything that is not literature, stands as it is.
func TestOnePerPaperFoldsAFullTextIntoItsPaper(t *testing.T) {
	item := func(kind domain.SourceKind, locator string) note.Item {
		return note.Item{Capture: capture(kind, locator, "Soil", "application/xml"), Note: derived(kind, locator, "Soil", "2026-11-01")}
	}
	paper := item(domain.SourceKindLiterature, "literature/doi/10.1/a")
	full := item(domain.SourceKindLiterature, "literature/doi/10.1/a/fulltext")
	lone := item(domain.SourceKindLiterature, "literature/doi/10.1/b/fulltext")
	link := item(domain.SourceKindLink, "literature/doi/10.1/a/fulltext")

	got := note.OnePerPaper([]note.Item{full, paper, lone, link})
	if len(got) != 3 {
		t.Fatalf("%d items, want the paper, the lone full text and the link", len(got))
	}
	if got[0].Capture.Intake.Source.Locator != paper.Capture.Intake.Source.Locator || got[0].Note != full.Note {
		t.Fatalf("the paper's item %+v, want its own capture with its full text's note", got[0])
	}
	if got[1].Note != lone.Note || got[2].Note != link.Note {
		t.Fatal("a full text without its paper, or a non-literature item, was changed")
	}
}

// conversation is a conversation's capture at occurred and the note
// CaptureNote draws for it, its Slack channel named where names name it.
func conversation(kind domain.SourceKind, locator, title, sender string, occurred time.Time, names domain.SlackNames) note.Item {
	row := domain.CaptureRow{Key: "intake/" + locator, Intake: domain.Intake{
		Source:     domain.Source{Kind: kind, Locator: locator},
		CapturedAt: occurred.Add(time.Hour),
		Artifact:   domain.CapturedArtifact{Ref: artifact.Ref{Kind: "message", MediaType: "application/json"}},
		Association: domain.Association{
			Title: title, OccurredAt: occurred,
			OccurredAtSource: domain.DateSourceProvided, OccurredAtPrecision: domain.DatePrecisionDateTime,
			Participants: []domain.Participant{{DisplayName: sender, Role: "sender"}},
		},
	}}
	if channel, ok := strings.CutPrefix(locator, "slack/channels/"); ok {
		row.Intake.Association.SeriesKey, _, _ = strings.Cut(channel, "/")
	}
	return note.Item{Capture: domain.StoredCapture{Key: row.Key, Intake: row.Intake}, Note: note.CaptureNote(row, names)}
}

// A conversation lands in its source's own folder, named as the corpus names
// the source, under its day then its subject — a Slack message's channel, a
// subjectless message's sender — so a folder sorts by date; a second on the
// same day under the same title takes its time of day, a third in the same
// minute a short hash, and none is ever named by an identifier alone.
func TestAConversationLandsInItsSourcesFolderUnderItsDateAndTitle(t *testing.T) {
	root := t.TempDir()
	at := func(day, hour, minute int) time.Time { return time.Date(2026, 10, day, hour, minute, 0, 0, time.UTC) }
	names := domain.SlackNames{Channels: map[string]string{"C0TRIALS": "trials"}}
	items := []note.Item{
		conversation(domain.SourceKindHubSpot, "conversations/threads/1/messages/2", "Trial design", "Peter", at(2, 9, 0), names),
		conversation(domain.SourceKindHubSpot, "conversations/threads/3/messages/4", "", "Jonas Weber", at(2, 9, 5), names),
		conversation(domain.SourceKindSlack, "slack/channels/C0TRIALS/messages/1", "", "Ada", at(6, 9, 30), names),
		conversation(domain.SourceKindSlack, "slack/channels/C0TRIALS/messages/2", "", "Ada", at(6, 10, 15), names),
		conversation(domain.SourceKindSlack, "slack/channels/C0TRIALS/messages/3", "", "Ada", at(6, 10, 15), names),
		conversation(domain.SourceKindSlack, "slack/channels/C0OTHER/messages/4", "", "Grace", at(7, 11, 0), domain.SlackNames{}),
	}
	short := func(locator string) string {
		return strings.TrimPrefix(contenthash.String(locator), "sha256:")[:8]
	}
	want := []string{
		"HubSpot/2026-10-02 Trial design.md",
		"HubSpot/2026-10-02 Jonas Weber.md",
		"Slack/2026-10-06 trials.md",
		"Slack/2026-10-06 trials 10.15.md",
		"Slack/2026-10-06 trials " + short("slack/channels/C0TRIALS/messages/3") + ".md",
		"Slack/2026-10-07 Grace.md",
	}
	for i, item := range items {
		result, err := publisher(root).Publish(t.Context(), item)
		if err != nil {
			t.Fatal(err)
		}
		if got := filepath.ToSlash(strings.TrimPrefix(result.Path, root+string(filepath.Separator))); got != want[i] {
			t.Errorf("%s landed at %q, want %q", item.Capture.Intake.Source.Locator, got, want[i])
		}
		if !publisher(root).Held(t.Context(), item) {
			t.Errorf("Held() = false for %s, just written", want[i])
		}
	}
	if _, err := os.Stat(filepath.Join(root, "conversations")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a conversation was rendered into conversations/: %v", err)
	}
}

// A session lands in sessions/ as its raw JSONL, named by the day it began,
// its title and the first eight characters of its id, as the park skill
// names its note of one, so the two sit side by side; a session with no
// title is named by its harness, never by day and id alone.
func TestASessionLandsInSessionsUnderItsDayTitleAndShortID(t *testing.T) {
	session := func(locator, title string, started time.Time) domain.Intake {
		c := capture(domain.SourceKindSessions, locator, title, "application/jsonl").Intake
		c.Artifact.Kind = "claude-code"
		c.Association.OccurredAt = started
		c.CapturedAt = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		return c
	}
	started := time.Date(2026, 11, 30, 23, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		capture domain.Intake
		want    string
	}{
		{session("claude-code/0f9e8d7c-6b5a-4321-8000-aaaaaaaaaaaa", "Vault: sessions [render]", started), "sessions/2026-11-30 Vault sessions render 0f9e8d7c.jsonl"},
		{session("claude-code/0f9e8d7c-6b5a-4321-8000-aaaaaaaaaaaa", "  ", started), "sessions/2026-11-30 claude-code session 0f9e8d7c.jsonl"},
		{session("codex/abc", "Short id", time.Time{}), "sessions/2026-12-01 Short id abc.jsonl"},
	} {
		if got := note.SessionFiles(tc.capture); len(got) == 0 || got[0] != tc.want {
			t.Errorf("SessionFiles = %q; want %q first", got, tc.want)
		}
	}
	clash := note.SessionFiles(session("claude-code/0f9e8d7c-6b5a-4321-8000-bbbbbbbbbbbb", "Vault", started))
	if !slices.Equal(clash, []string{"sessions/2026-11-30 Vault 0f9e8d7c.jsonl", "sessions/2026-11-30 Vault 0f9e8d7c-6b5a-4321-8000-bbbbbbbbbbbb.jsonl"}) {
		t.Errorf("two sessions alike in their first eight are told apart by %q", clash)
	}
	if got := note.SessionFiles(capture(domain.SourceKindSlack, "slack/C1/1.2", "A thread", "text/plain").Intake); got != nil {
		t.Error("a Slack message is no session file")
	}
	if _, ok := note.Folder(domain.SourceKindSessions); ok {
		t.Error("a session gets a note through Publish; its file is SessionFiles' alone")
	}
}
