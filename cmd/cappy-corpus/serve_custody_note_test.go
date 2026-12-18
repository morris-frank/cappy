package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// putNoted holds a capture of kind with participants and, where note is set,
// its projection note under its content hash, as extract writes one.
func putNoted(t *testing.T, data objectstore.Store, kind intakedomain.SourceKind, locator, body, note string, participants ...string) (string, string) {
	t.Helper()
	var named []intakedomain.Participant
	for _, address := range participants {
		named = append(named, intakedomain.Participant{Handle: address, Role: "sender"})
	}
	result, err := artifactstore.New(data, nil).Put(context.Background(), artifactstore.Request{
		IntakeID:     intakedomain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715" + contenthash.String(locator)[7:11]),
		RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Source:       intakedomain.Source{Kind: kind, Locator: locator},
		ArtifactKind: intakedomain.KindDocument,
		MediaType:    "text/html",
		CapturedAt:   time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC),
		Body:         strings.NewReader(body),
		Association:  intakedomain.Association{Participants: named},
	})
	if err != nil {
		t.Fatal(err)
	}
	key, err := artifact.ProjectionKey(contenthash.String(body))
	if err != nil {
		t.Fatal(err)
	}
	if note != "" {
		for _, at := range []string{key, strings.TrimSuffix(key, ".md") + ".raw.md"} {
			if err := data.Create(context.Background(), at, strings.NewReader(note)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return result.Key, key
}

// The custody listing names each readable capture's projection note, and the
// object route answers that note under the capture's own MayRead: a public
// source's to anybody, a conversation's to its participants alone, and never
// the converter's raw markdown beside it nor a note no capture is held for.
func TestCustodyListsAndServesACapturesNoteUnderItsMayRead(t *testing.T) {
	store := clitest.IsolatedStore(t)
	data := localfs.New(store)
	paper, paperNote := putNoted(t, data, intakedomain.SourceKindZotero, "zotero/users/1/items/ABC", "the paper", "the paper's note")
	thread, threadNote := putNoted(t, data, intakedomain.SourceKindSlack, "slack/C1/1.2", "the thread", "the thread's note", "ada@acme.example")
	_, bare := putNoted(t, data, intakedomain.SourceKindLink, "https://example.com/bare", "a bare page", "")
	orphan, err := artifact.ProjectionKey(contenthash.String("nothing held"))
	if err != nil {
		t.Fatal(err)
	}
	if err := data.Create(context.Background(), orphan, strings.NewReader("an orphan")); err != nil {
		t.Fatal(err)
	}
	corpus := teamCorpus{sources: []intakedomain.SourceKind{intakedomain.SourceKindZotero, intakedomain.SourceKindLink}}

	for who, want := range map[string][]string{
		"ada@acme.example": {paperNote, threadNote},
		"eve@acme.example": {paperNote},
	} {
		ctx := corpusapp.WithReader(context.Background(), who)
		held, err := corpus.Holdings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		notes := map[string]string{}
		for _, c := range held.Captures {
			notes[c.Key] = c.Note
		}
		if notes[paper] != paperNote || notes[thread] != map[bool]string{true: threadNote}[slices.Contains(want, threadNote)] {
			t.Errorf("%s's listing names notes %v", who, notes)
		}
		for _, c := range held.Captures {
			if c.Source == string(intakedomain.SourceKindLink) && c.Note != "" {
				t.Errorf("%s's listing names a note %s for a capture none is held for", who, c.Note)
			}
		}
		for _, key := range []string{paperNote, threadNote, strings.TrimSuffix(paperNote, ".md") + ".raw.md", orphan, bare} {
			data, ok, err := corpus.Object(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			if ok != slices.Contains(want, key) {
				t.Errorf("%s reading %s = %t, want %t", who, key, ok, !ok)
			}
			if ok && !strings.HasSuffix(string(data), "note") {
				t.Errorf("%s reading %s got %q", who, key, data)
			}
		}
	}
}

// A shown meeting's held captures are looked up in the index, not listed out
// of custody: Kept answers each reader exactly Holdings' captures with those
// hashes, less their notes, while a bucket that fails every request stands in
// for custody.
func TestKeptAnswersHoldingsCapturesFromTheIndexAloneReadingNoCustody(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	store := os.Getenv("CAPPY_DATA_DIR")
	if err := hostedPass(t.Context(), &cobra.Command{}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("the hosted pass: %v", err)
	}
	corpus := teamCorpus{sources: []intakedomain.SourceKind{intakedomain.SourceKindSlack}, stderr: io.Discard, index: passIndex(t, store)}
	readers := []context.Context{context.Background(), corpusapp.WithReader(context.Background(), "ada@acme.example"), corpusapp.WithReader(context.Background(), "bob@acme.example")}
	want := make([][]corpusapp.HeldCapture, len(readers))
	hashes := []string{"sha256:nothing-held"}
	for i, ctx := range readers {
		held, err := corpus.Holdings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range held.Captures {
			c.Note, c.NoteDigest = "", ""
			want[i] = append(want[i], c)
			hashes = append(hashes, c.ContentHash)
		}
	}
	if len(want[1]) <= len(want[0]) {
		t.Fatalf("ada holds %d captures and nobody verified %d; the fixture does not tell readers apart", len(want[1]), len(want[0]))
	}

	custody := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("custody was read: %s %s", r.Method, r.URL)
	}))
	t.Cleanup(custody.Close)
	t.Setenv(envBucket, "custody")
	t.Setenv(envGCSBaseURL, custody.URL)
	t.Setenv(envGCSToken, "fixture-access-token")
	for i, ctx := range readers {
		kept, err := corpus.Kept(ctx, hashes)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(kept, want[i]) {
			t.Errorf("reader %d kept %+v, want Holdings' %+v", i, kept, want[i])
		}
	}
}
