package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/feed"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

// countedStore is custody as the bucket is, no directory, counting every
// object read through it.
type countedStore struct {
	objectstore.Store

	mu    sync.Mutex
	reads map[string]int
}

func (s *countedStore) Get(ctx context.Context, key string) (objectstore.Object, error) {
	s.mu.Lock()
	s.reads[key]++
	s.mu.Unlock()
	return s.Store.Get(ctx, key)
}

// unchanging is every read of what custody never rewrites: a sidecar, an
// agent session's, a meeting document.
func (s *countedStore) unchanging() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	read := map[string]int{}
	for key, n := range s.reads {
		if strings.HasSuffix(key, artifactstore.SidecarKey("")) || strings.HasSuffix(key, artifactstore.AgentSessionKey("")) || docstore.Stored(key) {
			read[key] = n
		}
	}
	return read
}

func (s *countedStore) forget() {
	s.mu.Lock()
	s.reads = map[string]int{}
	s.mu.Unlock()
}

// seedNotedEntry holds a feed entry and a projection note of it, answering the
// entry's key and the note's.
func seedNotedEntry(t *testing.T, store, words string) (string, string) {
	t.Helper()
	entry, err := feed.Entry{GUID: "g1", Title: "Seed news", Summary: "Breeders."}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	held, err := artifactstore.New(localfs.New(store), nil).Put(t.Context(), artifactstore.Request{
		IntakeID:     "019fda81-83cf-72d1-bd4a-f55b6715f8b0",
		RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindFeed, Locator: "feeds/seed/g1"},
		ArtifactKind: feed.KindEntry,
		MediaType:    feed.MediaTypeEntry,
		CapturedAt:   time.Date(2026, 8, 4, 10, 0, 0, 0, time.UTC),
		Association:  intakedomain.Association{Title: "Seed news"},
		Body:         bytes.NewReader(entry),
	})
	if err != nil {
		t.Fatal(err)
	}
	note, err := artifact.ProjectionKey(held.Intake.Artifact.ContentHash)
	if err != nil {
		t.Fatal(err)
	}
	if err := localfs.New(store).Create(t.Context(), note, strings.NewReader(words)); err != nil {
		t.Fatal(err)
	}
	return held.Key, note
}

func indexedLocators(corpus *indexedCorpus) []string {
	var locators []string
	for _, c := range slices.Concat(corpus.Conversations, corpus.Library) {
		locators = append(locators, c.Locator)
	}
	for _, c := range corpus.Captures {
		locators = append(locators, c.Key)
	}
	return locators
}

// On a bucket the hosted pass reads each sidecar and meeting document once,
// projector and custody alike, and the next pass none it already holds; a
// projection note only where the listing's digest moved. A new sidecar and a
// rewritten note are picked up, and a key gone from custody leaves the index.
func TestTheHostedPassReadsWhatCustodyNeverRewritesOnce(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\", \"feed\"]\n")
	store := os.Getenv("CAPPY_DATA_DIR")
	_, note := seedNotedEntry(t, store, "first words of the paper\n")
	data := &countedStore{Store: localfs.New(store), reads: map[string]int{}}

	first, err := gatherPass(t.Context(), data, io.Discard)
	if err != nil {
		t.Fatalf("the first pass: %v", err)
	}
	read := data.unchanging()
	if len(read) == 0 {
		t.Fatal("the first pass read no sidecar or document")
	}
	for key, n := range read {
		if n != 1 {
			t.Errorf("the first pass read %s %d times, want once", key, n)
		}
	}

	data.forget()
	second, err := gatherPass(t.Context(), data, io.Discard)
	if err != nil {
		t.Fatalf("the second pass: %v", err)
	}
	if read := data.unchanging(); len(read) != 0 {
		t.Errorf("a pass over unchanged custody read %v again", read)
	}
	if data.reads[note] != 0 {
		t.Errorf("a pass read the unchanged note %s again", note)
	}
	if !slices.Equal(indexedLocators(second), indexedLocators(first)) {
		t.Errorf("the second pass indexed %v, want the first's %v", indexedLocators(second), indexedLocators(first))
	}

	gone := storeConversation(t, store, intakedomain.SourceKindSlack,
		"slack/channels/C0TRIALS/messages/1754300050.2", `{"text":"held for one pass"}`)
	if _, err := gatherPass(t.Context(), data, io.Discard); err != nil {
		t.Fatalf("the third pass: %v", err)
	}
	for _, key := range []string{gone, artifactstore.SidecarKey(gone)} {
		if err := os.Remove(filepath.Join(store, filepath.FromSlash(key))); err != nil {
			t.Fatal(err)
		}
	}
	added := storeConversation(t, store, intakedomain.SourceKindSlack,
		"slack/channels/C0TRIALS/messages/1754300099.3", `{"text":"held after the pass"}`)
	held, err := data.Store.Get(t.Context(), note)
	if err != nil {
		t.Fatal(err)
	}
	if err := data.Replace(t.Context(), note, []byte("second words of the paper\n"), held.Generation); err != nil {
		t.Fatal(err)
	}

	data.forget()
	last, err := gatherPass(t.Context(), data, io.Discard)
	if err != nil {
		t.Fatalf("the last pass: %v", err)
	}
	if read := data.unchanging(); len(read) != 1 || read[artifactstore.SidecarKey(added)] != 1 {
		t.Errorf("the last pass read %v, want the new sidecar alone, once", read)
	}
	if data.reads[note] != 1 {
		t.Errorf("the rewritten note was read %d times, want once", data.reads[note])
	}
	locators := indexedLocators(last)
	if !slices.Contains(locators, added) || !slices.Contains(locators, "slack/channels/C0TRIALS/messages/1754300099.3") {
		t.Errorf("the last pass indexed %v, want the new capture", locators)
	}
	if slices.Contains(locators, gone) || slices.Contains(locators, "slack/channels/C0TRIALS/messages/1754300050.2") {
		t.Errorf("the last pass indexed %v, still holding the removed capture", locators)
	}
	var markdown string
	for _, doc := range last.Library {
		markdown += doc.Markdown
	}
	if !strings.Contains(markdown, "second words") || strings.Contains(markdown, "first words") {
		t.Errorf("the library reads %q, want the rewritten note's words alone", markdown)
	}
}

// On a directory, serve --operator's custody, nothing is carried between
// passes: Digests there hash every file under a prefix, so each pass gathers
// whole, as projectedCorpus does, and leaves no reads behind.
func TestADirectoryIsGatheredWholeEveryPass(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	store := localfs.New(os.Getenv("CAPPY_DATA_DIR"))
	for range 2 {
		if _, err := gatherPass(t.Context(), store, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Get(t.Context(), corpusReadsKey); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("a directory holds %s (%v), want nothing carried", corpusReadsKey, err)
	}
}
