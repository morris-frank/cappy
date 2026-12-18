package main

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// settle sets every directory under root's projected prefixes to at, as a
// data root nothing has written to since.
func settle(t *testing.T, root string, at time.Time) {
	t.Helper()
	for _, prefix := range projectedPrefixes {
		err := filepath.WalkDir(filepath.Join(root, prefix), func(path string, entry fs.DirEntry, err error) error {
			switch {
			case os.IsNotExist(err):
				return filepath.SkipDir
			case err != nil:
				return err
			case entry.IsDir():
				return os.Chtimes(path, at, at)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func listedTitles(t *testing.T, corpus teamCorpus, reader string) []string {
	t.Helper()
	entries, err := corpus.List(corpusapp.WithReader(t.Context(), reader))
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, entry := range entries {
		titles = append(titles, entry.Title)
	}
	slices.Sort(titles)
	return titles
}

func slackMessage(t *testing.T, store, ts string) {
	t.Helper()
	storeConversation(t, store, intakedomain.SourceKindSlack,
		"slack/channels/C0TRIALS/messages/"+ts, `{"text":"nitrogen at `+ts+`"}`)
}

// A request projects the data root again only when a directory under what it
// projects says it was written to since the last projection: the second of
// two requests with nothing written between them is answered from the first's
// projection, and one after a write sees it.
func TestServeProjectsTheCorpusAgainOnlyAfterAWrite(t *testing.T) {
	store := clitest.IsolatedStore(t)
	slackMessage(t, store, "1754300000.1")
	before := time.Now().Add(-time.Hour).Truncate(time.Second)
	settle(t, store, before)
	corpus := teamCorpus{operator: true, stderr: io.Discard, projected: newProjectedCorpus(store)}

	if got := listedTitles(t, corpus, "ada@acme.example"); len(got) != 1 {
		t.Fatalf("the first listing = %v, want the one message", got)
	}
	// Bytes no directory's time records: the projection held is answered.
	slackMessage(t, store, "1754300000.2")
	settle(t, store, before)
	if got := listedTitles(t, corpus, "ada@acme.example"); len(got) != 1 {
		t.Fatalf("with nothing written that the store records, the listing = %v, want the held projection's one message", got)
	}

	slackMessage(t, store, "1754300000.3")
	if got := listedTitles(t, corpus, "ada@acme.example"); len(got) != 3 {
		t.Errorf("after a write, the listing = %v, want all three messages", got)
	}
}

// A projection taken while a directory's time is too recent to tell a second
// write in the same tick from none is answered once and never again.
func TestServeProjectsAgainAfterAProjectionTooCloseToAWrite(t *testing.T) {
	store := clitest.IsolatedStore(t)
	slackMessage(t, store, "1754300000.1")
	corpus := teamCorpus{operator: true, stderr: io.Discard, projected: newProjectedCorpus(store)}

	if got := listedTitles(t, corpus, "ada@acme.example"); len(got) != 1 {
		t.Fatalf("the first listing = %v, want the one message", got)
	}
	dir := filepath.Join(store, "intake", string(intakedomain.SourceKindSlack))
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	slackMessage(t, store, "1754300000.2")
	if err := os.Chtimes(dir, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got := listedTitles(t, corpus, "ada@acme.example"); len(got) != 2 {
		t.Errorf("a write in the same tick as the projection, the listing = %v, want both messages", got)
	}
}

// The held projection is everybody's, and what each reader is answered from
// it is still their own: the attendee rule is applied per request.
func TestServeAnswersEachReaderTheirOwnFromOneProjection(t *testing.T) {
	seedTeam(t, "")
	store := os.Getenv("CAPPY_DATA_DIR")
	settle(t, store, time.Now().Add(-time.Hour))
	corpus := teamCorpus{sources: []intakedomain.SourceKind{intakedomain.SourceKindSlack}, stderr: io.Discard, projected: newProjectedCorpus(store)}

	ada, bob := listedTitles(t, corpus, "ada@acme.example"), listedTitles(t, corpus, "bob@acme.example")
	if got := strings.Join(ada, " | "); len(ada) != 3 || !strings.Contains(got, "nitrogen with ada") || strings.Contains(got, "bob") {
		t.Errorf("ada's listing = %v, want her meeting and the two messages, never bob's meeting", ada)
	}
	if got := strings.Join(bob, " | "); len(bob) != 2 || !strings.Contains(got, "nitrogen with bob") || strings.Contains(got, "ada") || strings.Contains(got, "hubspot") {
		t.Errorf("bob's listing = %v, want his meeting and the public message, nothing of ada's", bob)
	}
}
