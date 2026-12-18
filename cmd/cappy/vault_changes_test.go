package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/note"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/hostedcustody"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	publishapp "github.com/morris-frank/cappy/internal/publish/app"
)

// sealedNote is a note as extract/app's RenderNote and note.CaptureNote seal
// one: the facts as frontmatter, the words alone inside
// okf's fence, derived provenance over the bytes' hash.
func sealedNote(kind intakedomain.SourceKind, locator, title, date, body string) string {
	return publishapp.Render(publishapp.Note{
		Type:       publishapp.TypeNote,
		Vocabulary: publishapp.CaptureVocabulary,
		Fields: []okf.Field{
			okf.Text("title", title),
			okf.Verbatim("date", date),
			okf.Text("sourceKind", string(kind)),
			okf.Text("locator", locator),
			okf.Text("sourceUrl", "https://doi.org/10.1/x"),
			okf.List("authors", []string{"Ada Lovelace", "Grace Hopper"}),
		},
		Body:       "# " + title + "\n\n" + body + "\n",
		Provenance: provenance.Block{Claim: provenance.Derived, Inputs: []string{contenthash.String(body)}},
	})
}

// vaultFile is one file as vault-changes sends it.
func vaultFile(path, data string, facts ...string) map[string]any {
	file := map[string]any{"path": path, "digest": contenthash.String(data), "data": base64.StdEncoding.EncodeToString([]byte(data))}
	if len(facts) == 2 {
		file["source"], file["date"] = facts[0], facts[1]
	}
	return file
}

// startVaultServe answers vault-changes with pages, by the cursor asked for.
func startVaultServe(t *testing.T, pages map[string]map[string]any) corpusCustody {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, ok := pages[r.URL.Query().Get("cursor")]
		if r.URL.Path != "/v1/vault" || !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		data := map[string]any{"schemaVersion": 1, "since": "", "reset": false, "more": false, "files": []any{}, "removed": []string{}}
		for k, v := range page {
			data[k] = v
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"operation": "vault-changes", "status": "ok", "summary": "s", "data": data})
	}))
	t.Cleanup(server.Close)
	return corpusCustody{base: server.URL, hosted: hostedcustody.New(server.URL, "token")}
}

func syncFixture(t *testing.T, remote corpusCustody, data, vault string) vaultResult {
	t.Helper()
	scope := fetchScope{sources: []string{"zotero", "feed"}}
	result, err := syncVault(context.Background(), remote, data, vault, scope, note.NewRetention(time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC), 30, 90), "n", 0)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func readVault(t *testing.T, vault, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(vault, filepath.FromSlash(path)))
	if err != nil {
		return ""
	}
	return string(data)
}

// A first sync writes the reader's vault across pages, leaving a file it
// never wrote alone and holding back what scope or retention does not keep;
// the next sync rewrites a note around the operator's own line, removes
// only what it wrote and nobody edited, and keeps the cursor it reached.
func TestCaptureRenderSyncsTheVaultFromHostedChanges(t *testing.T) {
	data, vault := t.TempDir(), t.TempDir()
	meeting := sealedNote(intakedomain.SourceKindZotero, "m", "Weekly", "2026-11-10", "first words")
	paper := sealedNote(intakedomain.SourceKindZotero, "z", "Paper", "2026-11-01", "abstract")
	if err := os.MkdirAll(filepath.Join(vault, "library"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "library", "Mine.md"), []byte("my own note\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	remote := startVaultServe(t, map[string]map[string]any{
		"": {"reset": true, "cursor": "c1", "more": true, "next": "p2", "files": []any{
			vaultFile("meetings/Weekly.md", meeting),
		}},
		"p2": {"reset": true, "cursor": "c1", "files": []any{
			vaultFile("library/Mine.md", paper, "zotero", "2026-11-01"),
			vaultFile("library/Paper.md", paper, "zotero", "2026-11-01"),
			vaultFile("news/Old.md", paper, "feed", "2026-01-01"),
			vaultFile("library/../../escape.md", paper),
		}},
	})
	first := syncFixture(t, remote, data, vault)
	if !slices.Equal(first.Written, []string{"meetings/Weekly.md", "library/Paper.md"}) || first.Cursor != "c1" ||
		!slices.Equal(first.Edited, []string{"library/Mine.md"}) || len(first.Failed) != 1 {
		t.Fatalf("first sync %+v", first)
	}
	if readVault(t, vault, "library/Mine.md") != "my own note\n" || readVault(t, vault, "news/Old.md") != "" {
		t.Fatal("a file the desk never wrote was touched, or an expired one written")
	}

	if err := os.WriteFile(filepath.Join(vault, "meetings", "Weekly.md"), []byte(meeting+"\nMy line.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rewritten := sealedNote(intakedomain.SourceKindZotero, "m", "Weekly", "2026-11-10", "second words")
	remote = startVaultServe(t, map[string]map[string]any{
		"c1": {"since": "c1", "cursor": "c2", "files": []any{vaultFile("meetings/Weekly.md", rewritten)}, "removed": []string{"library/Paper.md", "library/Mine.md"}},
	})
	second := syncFixture(t, remote, data, vault)
	got := readVault(t, vault, "meetings/Weekly.md")
	if !strings.Contains(got, "second words") || !strings.Contains(got, "My line.") ||
		!slices.Equal(second.Removed, []string{"library/Paper.md"}) || readVault(t, vault, "library/Mine.md") == "" {
		t.Fatalf("second sync %+v:\n%s", second, got)
	}
	state, err := readVaultState(filepath.Join(data, vaultStateFile))
	if err != nil || state.Cursor != "c2" {
		t.Fatalf("state %+v %v", state, err)
	}
}

// A serve without the route is exit 4 in words, and the vault and its
// cursor are left as they were.
func TestCaptureRenderAgainstAServeWithoutTheRouteIsExit4(t *testing.T) {
	data, vault := t.TempDir(), t.TempDir()
	remote := startVaultServe(t, map[string]map[string]any{})
	_, err := syncVault(context.Background(), remote, data, vault, fetchScope{}, note.NewRetention(time.Now(), 0, 0), "n", 0)
	var exit *cli.ExitError
	if !errors.As(err, &exit) || exit.Code() != cli.ExitDependencyUnavailable || !strings.Contains(err.Error(), "no vault-changes route") {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, vaultStateFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a cursor was kept from a serve that answered none")
	}
}

// Serve answers 503 while it renders a vault afresh, longer than httpx's own
// retries wait; capture render asks again until it is answered.
func TestCaptureRenderWaitsOutAVaultStillRendering(t *testing.T) {
	data, vault := t.TempDir(), t.TempDir()
	refusals := 4 // beyond httpx's three attempts
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if refusals > 0 {
			refusals--
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"schemaVersion": 1, "since": "", "reset": false, "more": false, "cursor": "c1", "files": []any{vaultFile("links/a.md", "a")}, "removed": []string{}}})
	}))
	t.Cleanup(server.Close)
	remote := corpusCustody{base: server.URL, hosted: hostedcustody.New(server.URL, "token")}
	result, err := syncVault(context.Background(), remote, data, vault, fetchScope{}, note.NewRetention(time.Now(), 0, 0), "n", time.Millisecond)
	if err != nil || result.Cursor != "c1" || readVault(t, vault, "links/a.md") != "a" {
		t.Fatalf("result %+v, err %v", result, err)
	}
}

// A shared account's setup excludes transcripts, and a meeting's note, which
// carries no source, holds one, so it stays hosted.
func TestCaptureRenderLeavesMeetingNotesHostedForASharedAccount(t *testing.T) {
	data, vault := t.TempDir(), t.TempDir()
	meeting := sealedNote(intakedomain.SourceKindZotero, "m", "Weekly", "2026-11-10", "first words")
	paper := sealedNote(intakedomain.SourceKindZotero, "z", "Paper", "2026-11-01", "abstract")
	remote := startVaultServe(t, map[string]map[string]any{
		"": {"reset": true, "cursor": "c1", "files": []any{
			vaultFile("meetings/Weekly.md", meeting),
			vaultFile("library/Paper.md", paper, "zotero", "2026-11-01"),
		}},
	})
	scope := fetchScope{sources: []string{"zotero"}, exclude: privateKinds}
	result, err := syncVault(context.Background(), remote, data, vault, scope, note.NewRetention(time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC), 30, 90), "n", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.Written, []string{"library/Paper.md"}) || readVault(t, vault, "meetings/Weekly.md") != "" {
		t.Fatalf("a shared account received a meeting note: %+v", result)
	}
}

// The hash-suffixed duplicate a paper's full text was rendered as before one
// note per paper goes on the next sync where the desk wrote it and nobody
// edited it, and an edited one is kept and counted; the paper's own note takes
// its full text's words.
func TestCaptureRenderRemovesAFullTextsDuplicateNoteUnlessEdited(t *testing.T) {
	data, vault := t.TempDir(), t.TempDir()
	record := func(title string) string {
		return sealedNote(intakedomain.SourceKindLiterature, "literature/doi/10.1/"+title, title, "2026-11-01", "abstract")
	}
	fulltext := func(title string) string {
		return sealedNote(intakedomain.SourceKindLiterature, "literature/doi/10.1/"+title+"/fulltext", title, "2026-11-01", "the full words")
	}
	remote := startVaultServe(t, map[string]map[string]any{
		"": {"reset": true, "cursor": "c1", "files": []any{
			vaultFile("research/Soil.md", record("Soil"), "literature", "2026-11-01"),
			vaultFile("research/Soil 1a2b3c4d.md", fulltext("Soil"), "literature", "2026-11-01"),
			vaultFile("research/Roots.md", record("Roots"), "literature", "2026-11-01"),
			vaultFile("research/Roots 5e6f7a8b.md", fulltext("Roots"), "literature", "2026-11-01"),
		}},
	})
	scope := fetchScope{sources: []string{"literature"}}
	retention := note.NewRetention(time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC), 30, 90)
	if _, err := syncVault(context.Background(), remote, data, vault, scope, retention, "n", 0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "research", "Roots 5e6f7a8b.md"), []byte(fulltext("Roots")+"\nMy reading.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	remote = startVaultServe(t, map[string]map[string]any{
		"c1": {"since": "c1", "cursor": "c2", "files": []any{
			vaultFile("research/Soil.md", fulltext("Soil"), "literature", "2026-11-01"),
			vaultFile("research/Roots.md", fulltext("Roots"), "literature", "2026-11-01"),
		}, "removed": []string{"research/Soil 1a2b3c4d.md", "research/Roots 5e6f7a8b.md"}},
	})
	second, err := syncVault(context.Background(), remote, data, vault, scope, retention, "n", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(second.Removed, []string{"research/Soil 1a2b3c4d.md"}) || !slices.Equal(second.Edited, []string{"research/Roots 5e6f7a8b.md"}) {
		t.Fatalf("second sync %+v", second)
	}
	if !strings.Contains(readVault(t, vault, "research/Roots 5e6f7a8b.md"), "My reading.") {
		t.Fatal("an edited duplicate was not kept as the operator left it")
	}
	if !strings.Contains(readVault(t, vault, "research/Soil.md"), "the full words") {
		t.Fatal("the paper's note did not take its full text's words")
	}
}

// The render that moved Slack and HubSpot out of conversations/ moves
// each note this desk wrote and nobody changed into Slack/ and HubSpot/ under
// its date-first name, conversations/ going once empty; a note somebody
// edited, and a file cappy never wrote, stay where they are, the edit
// counted.
func TestCaptureRenderMovesConversationsIntoTheirSourceFolders(t *testing.T) {
	data, vault := t.TempDir(), t.TempDir()
	corpus := filepath.Join(data, corpusDir)
	thread := sealedNote(intakedomain.SourceKindSlack, "slack/channels/C1/messages/1", "slack/channels/C1/messages/1", "2026-11-02", "hello")
	offer := sealedNote(intakedomain.SourceKindHubSpot, "conversations/threads/1/messages/2", "Offer", "2026-11-03", "the offer")
	edited := sealedNote(intakedomain.SourceKindHubSpot, "conversations/threads/3/messages/4", "Trial", "2026-11-04", "the trial")
	scope := fetchScope{sources: []string{"slack", "hubspot"}}
	retention := note.NewRetention(time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC), 30, 90)
	sync := func(remote corpusCustody) vaultResult {
		t.Helper()
		result, err := syncVault(context.Background(), remote, data, vault, scope, retention, "n", 0)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	sync(startVaultServe(t, map[string]map[string]any{
		"": {"reset": true, "cursor": "c1", "files": []any{
			vaultFile("conversations/Offer.md", offer, "hubspot", "2026-11-03"),
			vaultFile("conversations/Trial.md", edited, "hubspot", "2026-11-04"),
			vaultFile("conversations/slack channels C1 messages 1.md", thread, "slack", "2026-11-02"),
		}},
	}))
	if err := os.WriteFile(filepath.Join(corpus, "conversations", "Trial.md"), []byte(strings.Replace(edited, "the trial", "the trial, as I read it", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(corpus, "conversations", "Mine.md"), []byte("my own\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	moved := sync(startVaultServe(t, map[string]map[string]any{
		"c1": {"since": "c1", "cursor": "c2", "files": []any{
			vaultFile("HubSpot/2026-11-03 Offer.md", offer, "hubspot", "2026-11-03"),
			vaultFile("HubSpot/2026-11-04 Trial.md", edited, "hubspot", "2026-11-04"),
			vaultFile("Slack/2026-11-02 general.md", thread, "slack", "2026-11-02"),
		}, "removed": []string{"conversations/Offer.md", "conversations/Trial.md", "conversations/slack channels C1 messages 1.md"}},
	}))
	if !slices.Equal(moved.Removed, []string{"conversations/Offer.md", "conversations/slack channels C1 messages 1.md"}) ||
		!slices.Equal(moved.Edited, []string{"conversations/Trial.md"}) || len(moved.Written) != 3 {
		t.Fatalf("the move %+v", moved)
	}
	if readVault(t, corpus, "HubSpot/2026-11-03 Offer.md") != offer || readVault(t, corpus, "Slack/2026-11-02 general.md") != thread {
		t.Fatal("a moved note is not the note hosted rendered")
	}
	if !strings.Contains(readVault(t, corpus, "conversations/Trial.md"), "as I read it") || readVault(t, corpus, "conversations/Mine.md") != "my own\n" {
		t.Fatal("an edited note or a file cappy never wrote was touched")
	}

	if err := os.Remove(filepath.Join(corpus, "conversations", "Trial.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(corpus, "conversations", "Mine.md")); err != nil {
		t.Fatal(err)
	}
	sync(startVaultServe(t, map[string]map[string]any{
		"c2": {"since": "c2", "cursor": "c3", "removed": []string{"HubSpot/2026-11-03 Offer.md"}},
	}))
	if _, err := os.Stat(filepath.Join(corpus, "HubSpot")); err != nil {
		t.Fatalf("a folder still holding a note went: %v", err)
	}
	if _, err := os.Stat(corpus); err != nil {
		t.Fatal("the corpus root went")
	}
}

// Once conversations/ holds nothing the move leaves it gone, and a removal
// never takes the vault root or a folder still holding a file.
func TestCaptureRenderRetiresAnEmptiedConversationsFolder(t *testing.T) {
	data, vault := t.TempDir(), t.TempDir()
	corpus := filepath.Join(data, corpusDir)
	offer := sealedNote(intakedomain.SourceKindHubSpot, "conversations/threads/1/messages/2", "Offer", "2026-11-03", "the offer")
	scope := fetchScope{sources: []string{"hubspot"}}
	retention := note.NewRetention(time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC), 30, 90)
	for _, page := range []map[string]map[string]any{
		{"": {"reset": true, "cursor": "c1", "files": []any{vaultFile("conversations/Offer.md", offer, "hubspot", "2026-11-03")}}},
		{"c1": {"since": "c1", "cursor": "c2", "files": []any{vaultFile("HubSpot/2026-11-03 Offer.md", offer, "hubspot", "2026-11-03")}, "removed": []string{"conversations/Offer.md"}}},
	} {
		if _, err := syncVault(context.Background(), startVaultServe(t, page), data, vault, scope, retention, "n", 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(corpus, "conversations")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an emptied conversations/ was left: %v", err)
	}
	if readVault(t, corpus, "HubSpot/2026-11-03 Offer.md") != offer {
		t.Fatal("the moved note is missing")
	}
}

// A note merged around the operator's own words keeps them through every
// later sync: rewritten around them again, and on its removal — a move out
// of conversations/ among them — left and counted as edited, never deleted
// as though the desk had written their words.
func TestCaptureRenderKeepsTheOperatorsWordsPastTheFirstMerge(t *testing.T) {
	data, vault := t.TempDir(), t.TempDir()
	corpus := filepath.Join(data, corpusDir)
	first := sealedNote(intakedomain.SourceKindHubSpot, "h", "Offer", "2026-11-03", "first words")
	scope := fetchScope{sources: []string{"hubspot"}}
	retention := note.NewRetention(time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC), 30, 90)
	sync := func(page map[string]map[string]any) vaultResult {
		t.Helper()
		result, err := syncVault(context.Background(), startVaultServe(t, page), data, vault, scope, retention, "n", 0)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	sync(map[string]map[string]any{"": {"reset": true, "cursor": "c1", "files": []any{vaultFile("conversations/Offer.md", first, "hubspot", "2026-11-03")}}})
	if err := os.WriteFile(filepath.Join(corpus, "conversations", "Offer.md"), []byte(first+"\nMy line.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := sealedNote(intakedomain.SourceKindHubSpot, "h", "Offer", "2026-11-03", "second words")
	third := sealedNote(intakedomain.SourceKindHubSpot, "h", "Offer", "2026-11-03", "third words")
	sync(map[string]map[string]any{"c1": {"since": "c1", "cursor": "c2", "files": []any{vaultFile("conversations/Offer.md", second, "hubspot", "2026-11-03")}}})
	sync(map[string]map[string]any{"c2": {"since": "c2", "cursor": "c3", "files": []any{vaultFile("conversations/Offer.md", third, "hubspot", "2026-11-03")}}})
	if got := readVault(t, corpus, "conversations/Offer.md"); !strings.Contains(got, "third words") || !strings.Contains(got, "My line.") {
		t.Fatalf("the second rewrite lost the operator's line:\n%s", got)
	}
	moved := sync(map[string]map[string]any{"c3": {"since": "c3", "cursor": "c4", "removed": []string{"conversations/Offer.md"}}})
	if !slices.Equal(moved.Edited, []string{"conversations/Offer.md"}) || !strings.Contains(readVault(t, corpus, "conversations/Offer.md"), "My line.") {
		t.Fatalf("a note holding the operator's words was removed: %+v", moved)
	}
}

// A session arrives in the corpus's sessions/ as its JSONL, named as the
// note the park skill wrote of it in the vault's, which is never touched; a file already at its path that the desk never wrote is left and
// reported, and one the operator edited is kept when hosted stops sending it.
func TestCaptureRenderBringsSessionsBesideTheirParkNotes(t *testing.T) {
	data, vault := t.TempDir(), t.TempDir()
	corpus := filepath.Join(data, corpusDir)
	scope := fetchScope{sources: []string{"sessions"}}
	retention := note.NewRetention(time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), 30, 90)
	sync := func(remote corpusCustody) vaultResult {
		t.Helper()
		result, err := syncVault(context.Background(), remote, data, vault, scope, retention, "n", 0)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	park := "---\ntitle: Soil nitrogen\nsessionId: 0f9e8d7c-6b5a-4321\n---\nWhat we decided.\n"
	for root, name := range map[string]string{vault: "2026-11-30 Soil nitrogen 0f9e8d7c.md", corpus: "2026-11-29 Mine 11112222.jsonl"} {
		body := map[string]string{vault: park, corpus: "my own\n"}[root]
		if err := os.MkdirAll(filepath.Join(root, "sessions"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "sessions", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	session := `{"type":"user","message":"nitrogen"}` + "\n"
	first := sync(startVaultServe(t, map[string]map[string]any{
		"": {"reset": true, "cursor": "c1", "files": []any{
			vaultFile("sessions/2026-11-30 Soil nitrogen 0f9e8d7c.jsonl", session, "sessions", "2026-11-30"),
			vaultFile("sessions/2026-11-29 Mine 11112222.jsonl", session, "sessions", "2026-11-29"),
			vaultFile("sessions/2026-11-28 Edited 33334444.jsonl", session, "sessions", "2026-11-28"),
		}},
	}))
	if !slices.Equal(first.Written, []string{"sessions/2026-11-30 Soil nitrogen 0f9e8d7c.jsonl", "sessions/2026-11-28 Edited 33334444.jsonl"}) ||
		!slices.Equal(first.Edited, []string{"sessions/2026-11-29 Mine 11112222.jsonl"}) {
		t.Fatalf("first sync %+v", first)
	}
	if readVault(t, corpus, "sessions/2026-11-30 Soil nitrogen 0f9e8d7c.jsonl") != session ||
		readVault(t, vault, "sessions/2026-11-30 Soil nitrogen 0f9e8d7c.md") != park ||
		readVault(t, corpus, "sessions/2026-11-29 Mine 11112222.jsonl") != "my own\n" {
		t.Fatal("the session is not its JSONL, or the park note or a foreign file was touched")
	}

	if err := os.WriteFile(filepath.Join(corpus, "sessions", "2026-11-28 Edited 33334444.jsonl"), []byte(session+"{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gone := sync(startVaultServe(t, map[string]map[string]any{
		"c1": {"since": "c1", "cursor": "c2", "removed": []string{
			"sessions/2026-11-30 Soil nitrogen 0f9e8d7c.jsonl", "sessions/2026-11-28 Edited 33334444.jsonl", "sessions/2026-11-29 Mine 11112222.jsonl",
		}},
	}))
	if !slices.Equal(gone.Removed, []string{"sessions/2026-11-30 Soil nitrogen 0f9e8d7c.jsonl"}) ||
		!slices.Equal(gone.Edited, []string{"sessions/2026-11-28 Edited 33334444.jsonl"}) {
		t.Fatalf("removal %+v", gone)
	}
	if readVault(t, vault, "sessions/2026-11-30 Soil nitrogen 0f9e8d7c.md") != park || readVault(t, corpus, "sessions/2026-11-29 Mine 11112222.jsonl") != "my own\n" {
		t.Fatal("a removal took the park note or a file the desk never wrote")
	}
}

// Slack, HubSpot and agent sessions are collections, not notes to
// browse: they land under the data root's corpus/, never in the vault, and
// one this desk wrote into the vault before, unedited since, moves there. A
// parked note beside them in the vault's sessions/ is not cappy's to touch.
func TestCaptureRenderKeepsCollectionsOutOfTheVault(t *testing.T) {
	data, vault := t.TempDir(), t.TempDir()
	corpus := filepath.Join(data, "corpus")
	thread := sealedNote(intakedomain.SourceKindSlack, "slack/channels/C1/messages/1", "general", "2026-11-02", "hello")
	session := "{\"type\":\"user\"}\n"
	paper := sealedNote(intakedomain.SourceKindLiterature, "pubmed/1", "Soil", "2026-11-03", "the abstract")
	if err := os.MkdirAll(filepath.Join(vault, "Slack"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "Slack", "2026-11-02 general.md"), []byte(thread), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(vault, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vault, "sessions", "2026-11-03 Soil 0f9e8d7c.md"), []byte("parked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	held := vaultState{Cursor: "c1", Scope: "n", Files: map[string]vaultRecord{
		"Slack/2026-11-02 general.md": {Digest: contenthash.String(thread), Source: "slack", Date: "2026-11-02"},
	}}
	if err := writeVaultState(filepath.Join(data, vaultStateFile), held); err != nil {
		t.Fatal(err)
	}
	scope := fetchScope{sources: []string{"slack", "sessions", "literature"}}
	retention := note.NewRetention(time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC), 30, 90)

	result, err := syncVault(context.Background(), startVaultServe(t, map[string]map[string]any{
		"c1": {"since": "c1", "cursor": "c2", "files": []any{
			vaultFile("sessions/2026-11-03 Soil 0f9e8d7c.jsonl", session, "sessions", "2026-11-03"),
			vaultFile("research/2026-11-03 Soil.md", paper, "literature", "2026-11-03"),
		}},
	}), data, vault, scope, retention, "n", 0)
	if err != nil || len(result.Failed) != 0 {
		t.Fatalf("sync %+v: %v", result, err)
	}
	if readVault(t, corpus, "Slack/2026-11-02 general.md") != thread || readVault(t, corpus, "sessions/2026-11-03 Soil 0f9e8d7c.jsonl") != session {
		t.Fatal("a collection did not land under the data root's corpus/")
	}
	if _, err := os.Stat(filepath.Join(vault, "Slack")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the vault still holds Slack/: %v", err)
	}
	if readVault(t, vault, "sessions/2026-11-03 Soil 0f9e8d7c.jsonl") != "" || readVault(t, vault, "sessions/2026-11-03 Soil 0f9e8d7c.md") != "parked\n" {
		t.Fatal("a session's JSONL reached the vault, or its parked note was touched")
	}
	if readVault(t, vault, "research/2026-11-03 Soil.md") != paper {
		t.Fatal("a note left the vault")
	}
}

// Unset, [fetch] sources leaves Slack and agent sessions hosted: they are
// opted into by naming them. HubSpot comes by default.
func TestAccountScopeLeavesSlackAndSessionsOptIn(t *testing.T) {
	scope, err := accountScope(config.Fetch{})
	if err != nil || slices.Contains(scope.sources, "slack") || slices.Contains(scope.sources, "sessions") || !slices.Contains(scope.sources, "hubspot") {
		t.Fatalf("default scope %+v: %v", scope, err)
	}
	scope, err = accountScope(config.Fetch{Sources: []string{"slack", "sessions"}})
	if err != nil || !slices.Equal(scope.sources, []string{"slack", "sessions"}) {
		t.Fatalf("named scope %+v: %v", scope, err)
	}
}
