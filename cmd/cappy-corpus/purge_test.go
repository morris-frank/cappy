package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

func runPurge(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	defer handDuring(t)()
	var stdout, stderr bytes.Buffer
	cmd := newRootCmd()
	cmd.SetArgs(append([]string{"corpus", "purge"}, args...))
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	err := cmd.Execute()
	return stdout.String(), err
}

func heldFiles(t *testing.T, root string) string {
	t.Helper()
	var names []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, _ error) error {
		if d != nil && !d.IsDir() {
			body, _ := os.ReadFile(p)
			names = append(names, p+"\n"+string(body))
		}
		return nil
	})
	return strings.Join(names, "\n")
}

// A purge from a note removes the meeting's captures, documents and note,
// blocks its source so the next pull fetches it no more, and leaves the
// other meetings; without --delete it removes nothing.
func TestPurgingAMeetingNoteRemovesItsLineageAndBlocksItsSource(t *testing.T) {
	a := newJamieAccount(t)
	hostedCustodyOver(t, a.data)
	t.Setenv(envBlocklistPepper, "pepper")
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "jamie"}, &stdout, &stderr); code != 0 {
		t.Fatalf("pull = %d; %s", code, stderr.String())
	}
	var note string
	_ = filepath.WalkDir(filepath.Join(a.vault, "meetings"), func(p string, d os.DirEntry, _ error) error {
		body, _ := os.ReadFile(p)
		if strings.Contains(string(body), "The third had a protocol deviation.") {
			note = p
		}
		return nil
	})
	if note == "" {
		t.Fatal("no note to purge")
	}
	before := heldFiles(t, a.data)

	listed, err := runPurge(t, note+"\n")
	if err != nil || !strings.Contains(listed, "capture jamie") || !strings.Contains(listed, "document ") {
		t.Fatalf("dry run = %q, %v", listed, err)
	}
	if heldFiles(t, a.data) != before {
		t.Fatal("a dry run changed custody")
	}

	if _, err := runPurge(t, note+"\n", "--delete"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(note); !os.IsNotExist(err) {
		t.Errorf("note still there: %v", err)
	}
	if held := heldFiles(t, a.data); strings.Contains(held, "protocol deviation") {
		t.Error("custody still holds the meeting's words")
	}
	if matches, _ := filepath.Glob(filepath.Join(a.data, "intake", "jamie", "*.intake.json")); len(matches) != 2 {
		t.Errorf("%d Jamie captures left, want the other two", len(matches))
	}

	a.fetched = nil
	if err := os.Remove(filepath.Join(a.data, jamieWatermarkKey)); err != nil {
		t.Fatal(err)
	}
	if code := execute([]string{"capture", "pull", "jamie"}, &stdout, &stderr); code != 0 {
		t.Fatalf("second pull = %d; %s", code, stderr.String())
	}
	if len(a.fetched) != 0 {
		t.Errorf("fetched %v after the purge, want the purged one blocked and the rest held", a.fetched)
	}
}

// A meeting's hash as the corpus page copies it purges the same lineage its
// note would.
func TestPurgingAMeetingHashRemovesItsNote(t *testing.T) {
	a := newJamieAccount(t)
	hostedCustodyOver(t, a.data)
	t.Setenv(envBlocklistPepper, "pepper")
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "jamie"}, &stdout, &stderr); code != 0 {
		t.Fatalf("pull = %d; %s", code, stderr.String())
	}
	var note, render string
	_ = filepath.WalkDir(filepath.Join(a.vault, "meetings"), func(p string, d os.DirEntry, _ error) error {
		body, _ := os.ReadFile(p)
		if strings.Contains(string(body), "The third had a protocol deviation.") {
			note = p
			render, _ = noteLineage(string(body))
		}
		return nil
	})
	if render == "" {
		t.Fatal("no note to purge")
	}
	if _, err := runPurge(t, render+"\n", "--delete"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(note); !os.IsNotExist(err) {
		t.Errorf("note still there: %v", err)
	}
	if strings.Contains(heldFiles(t, a.data), "protocol deviation") {
		t.Error("custody still holds the meeting's words")
	}
}

// A Jamie id purges a meeting never held: it is blocked, never fetched.
func TestPurgingAJamieIdBlocksAMeetingNotYetHeld(t *testing.T) {
	a := newJamieAccount(t)
	hostedCustodyOver(t, a.data)
	t.Setenv(envBlocklistPepper, "pepper")
	if _, err := runPurge(t, "mtg_01JBVA2M4C\n", "--delete"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(heldFiles(t, filepath.Join(a.data, "blocklist")), "mtg_01JBVA2M4C") {
		t.Error("the blocklist names the id")
	}
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "jamie"}, &stdout, &stderr); code != 0 {
		t.Fatalf("pull = %d; %s", code, stderr.String())
	}
	for _, id := range a.fetched {
		if id == "mtg_01JBVA2M4C" {
			t.Fatal("a blocked meeting was fetched")
		}
	}
	if len(a.fetched) != 2 {
		t.Errorf("fetched %v, want the two unblocked", a.fetched)
	}
}

// Text that is neither a note nor an id — another command's usage piped in by
// mistake — is refused before anything is blocked.
func TestPurgingTextThatIsNoIdBlocksNothing(t *testing.T) {
	a := newJamieAccount(t)
	hostedCustodyOver(t, a.data)
	t.Setenv(envBlocklistPepper, "pepper")
	if _, err := runPurge(t, "Take custody from a source, a file or a link\n", "--delete"); err == nil {
		t.Fatal("a line of prose was taken as a Jamie id")
	}
	if held := heldFiles(t, filepath.Join(a.data, "blocklist")); held != "" {
		t.Errorf("blocked %s", held)
	}
}

// A store holding entries refuses every capture where no pepper is set,
// exit 4, rather than store what it cannot rule out; a purge refuses too.
func TestWithoutAPepperABlockedStoreRefusesAndAPurgeRefuses(t *testing.T) {
	a := newJamieAccount(t)
	hostedCustodyOver(t, a.data)
	if _, err := runPurge(t, "x\n", "--delete"); err == nil {
		t.Fatal("a purge with no pepper ran")
	}
	if err := os.MkdirAll(filepath.Join(a.data, "blocklist"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.data, "blocklist", strings.Repeat("0", 64)), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "jamie"}, &stdout, &stderr); code == 0 || len(a.fetched) != 0 {
		t.Fatalf("pull = %d, fetched %v; want a refusal before any fetch", code, a.fetched)
	}
}

// purgeIndex is the Meilisearch corpus index as a purge speaks to it: each
// write enqueues a task that succeeds, the task log is empty, and refuse
// names a "METHOD path" it answers 500.
type purgeIndex struct {
	mu     sync.Mutex
	calls  []string
	refuse string
}

func (p *purgeIndex) serve(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.calls = append(p.calls, r.Method+" "+r.URL.Path+" "+string(body))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method+" "+r.URL.Path == p.refuse:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"message":"down","code":"internal","type":"internal"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/tasks":
			_, _ = io.WriteString(w, `{"results":[],"next":null}`)
		case r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"uid":1,"status":"succeeded"}`)
		default:
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"taskUid":1,"status":"enqueued"}`)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func (p *purgeIndex) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.calls)
}

// pulledNote pulls the Jamie account and answers the note of the meeting
// with the protocol deviation, and that meeting's document hash.
func pulledNote(t *testing.T, a *jamieAccount) (note, render string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "jamie"}, &stdout, &stderr); code != 0 {
		t.Fatalf("pull = %d; %s", code, stderr.String())
	}
	_ = filepath.WalkDir(filepath.Join(a.vault, "meetings"), func(p string, d os.DirEntry, _ error) error {
		body, _ := os.ReadFile(p)
		if strings.Contains(string(body), "The third had a protocol deviation.") {
			note = p
			render, _ = noteLineage(string(body))
		}
		return nil
	})
	if note == "" || render == "" {
		t.Fatal("no note to purge")
	}
	return note, render
}

// Switched on, a purge removes the meeting's passages from the Meilisearch
// corpus index by its document's locator, compacts it and forgets the
// deletion; a dry run calls nothing.
func TestPurgingWithTheMeiliSwitchOnRemovesTheMeetingFromTheIndex(t *testing.T) {
	a := newJamieAccount(t)
	hostedCustodyOver(t, a.data)
	t.Setenv(envBlocklistPepper, "pepper")
	index := &purgeIndex{}
	t.Setenv(envCorpusIndex, corpusIndexMeilisearch)
	t.Setenv(envMeiliURL, index.serve(t))
	t.Setenv(envMeiliKey, "the-key")
	note, render := pulledNote(t, a)

	if _, err := runPurge(t, note+"\n"); err != nil {
		t.Fatal(err)
	}
	if calls := index.seen(); len(calls) != 0 {
		t.Fatalf("a dry run called the index: %v", calls)
	}
	if _, err := runPurge(t, note+"\n", "--delete"); err != nil {
		t.Fatal(err)
	}
	calls := index.seen()
	if len(calls) == 0 || !strings.HasPrefix(calls[0], "POST /indexes/corpus/documents/delete ") || !strings.Contains(calls[0], `locator = \"`+render+`\"`) {
		t.Fatalf("the purge's first call = %v, want a delete naming %s", calls, render)
	}
	if !slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "POST /indexes/corpus/compact ") }) ||
		!slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "DELETE /tasks ") }) {
		t.Errorf("the purge neither compacted nor forgot its deletion: %v", calls)
	}
}

// Switched on, an index that fails a step fails the purge, exit 1, with
// custody untouched but for the blocks, and a rerun completes it.
func TestAFailedIndexStepFailsThePurgeAndARerunCompletesIt(t *testing.T) {
	a := newJamieAccount(t)
	hostedCustodyOver(t, a.data)
	t.Setenv(envBlocklistPepper, "pepper")
	index := &purgeIndex{refuse: "POST /indexes/corpus/compact"}
	t.Setenv(envCorpusIndex, corpusIndexMeilisearch)
	t.Setenv(envMeiliURL, index.serve(t))
	t.Setenv(envMeiliKey, "the-key")
	note, _ := pulledNote(t, a)

	_, err := runPurge(t, note+"\n", "--delete")
	if err == nil {
		t.Fatal("the purge succeeded with the index failing")
	}
	if code := cli.ExitCode(t.Context(), err); code != 1 {
		t.Fatalf("purge = %d (%v), want 1", code, err)
	}
	if held := heldFiles(t, a.data); !strings.Contains(held, "protocol deviation") {
		t.Fatal("a failed purge removed custody before the index was purged")
	}
	if _, err := os.Stat(note); err != nil {
		t.Fatalf("a failed purge removed the note a rerun starts from: %v", err)
	}

	index.mu.Lock()
	index.refuse = ""
	index.mu.Unlock()
	if _, err := runPurge(t, note+"\n", "--delete"); err != nil {
		t.Fatalf("rerun: %v", err)
	}
	if held := heldFiles(t, a.data); strings.Contains(held, "protocol deviation") {
		t.Error("the rerun left the meeting's words")
	}
}

// Switched on without a URL and key, a purge refuses before it blocks or
// removes anything: exit 4, the index unreachable.
func TestPurgingWithTheMeiliSwitchOnButUnconfiguredRefuses(t *testing.T) {
	a := newJamieAccount(t)
	hostedCustodyOver(t, a.data)
	t.Setenv(envBlocklistPepper, "pepper")
	t.Setenv(envCorpusIndex, corpusIndexMeilisearch)
	t.Setenv(envMeiliURL, "")
	t.Setenv(envMeiliKey, "")
	note, _ := pulledNote(t, a)
	before := heldFiles(t, a.data)

	_, err := runPurge(t, note+"\n", "--delete")
	if err == nil {
		t.Fatal("the purge ran with the index unconfigured")
	}
	if code := cli.ExitCode(t.Context(), err); code != exitDependencyUnavailable {
		t.Fatalf("purge = %d (%v), want %d", code, err, exitDependencyUnavailable)
	}
	if heldFiles(t, a.data) != before {
		t.Error("a refused purge changed custody")
	}
}
