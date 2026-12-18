package main

import (
	"context"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	publishapp "github.com/morris-frank/cappy/internal/publish/app"
)

// seedNotes stores one public Slack message and one public link whose
// extraction is held as the note extract writes, answering the link's locator
// and that note.
func seedNotes(t *testing.T) (string, string) {
	t.Helper()
	store := clitest.IsolatedStore(t)
	storeConversation(t, store, intakedomain.SourceKindSlack,
		"slack/channels/C0TRIALS/messages/1754300000.1", `{"text":"nitrogen on plot 4"}`)
	const locator = "https://example.org/soil"
	put, err := artifactstore.New(localfs.New(store), nil).Put(context.Background(), artifactstore.Request{
		IntakeID:     "019fda81-83cf-72d1-bd4a-f55b6715f8b1",
		RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindLink, Locator: locator},
		ArtifactKind: "page",
		MediaType:    "text/html",
		CapturedAt:   time.Date(2026, 8, 4, 10, 0, 0, 0, time.UTC),
		Association:  intakedomain.Association{Title: "Soil", SourceURL: locator},
		Body:         strings.NewReader("<html><body><p>Roots and microbes.</p></body></html>"),
	})
	if err != nil {
		t.Fatal(err)
	}
	note := extractapp.RenderNote(extractapp.Note{
		Facts:      extractapp.Facts{Title: "Soil", SourceKind: "link", Locator: locator, URL: locator},
		Body:       "Roots and microbes.\n",
		Provenance: provenance.Block{Claim: provenance.Derived, Tool: "readability", Inputs: []string{put.Intake.Artifact.ContentHash}},
	})
	key, err := artifact.ProjectionKey(put.Intake.Artifact.ContentHash)
	if err != nil {
		t.Fatal(err)
	}
	if err := localfs.New(store).Create(context.Background(), key, strings.NewReader(note)); err != nil {
		t.Fatal(err)
	}
	writeSearchConfig(t, store, "[search]\npublic = [\"slack\", \"link\"]\n")
	return locator, note
}

func getBody(t *testing.T, addr, target string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+target, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d:\n%s", target, resp.StatusCode, body)
	}
	return string(body)
}

var copyMarkdown = regexp.MustCompile(`class="action copy-md" href="[^"]*" data-copy="([^"]*)"`)

// Every way serve hands over a document's markdown hands over its one publish
// note unchanged: a conversation's own, a library document's the extraction
// note extract holds, byte for byte — the copy button, /download and fetch
// alike, from the live projection and from the hosted pass's index.
func TestServeHandsOverEveryDocumentAsItsOnePublishNote(t *testing.T) {
	link, held := seedNotes(t)
	slack := "slack/channels/C0TRIALS/messages/1754300000.1"

	check := func(t *testing.T, addr string) {
		t.Helper()
		notes := map[string]string{}
		for _, locator := range []string{slack, link} {
			_, body := restGet(t, addr, "/v1/fetch?locator="+locator)
			doc, _ := body["data"].(map[string]any)["document"].(map[string]any)
			fetched, _ := doc["markdown"].(string)
			downloaded := getBody(t, addr, "/download?locator="+locator)
			match := copyMarkdown.FindStringSubmatch(getBody(t, addr, "/show?locator="+locator))
			if match == nil {
				t.Fatalf("%s's page has no copy-as-markdown button", locator)
			}
			copied := html.UnescapeString(match[1])
			if downloaded != fetched || copied != fetched {
				t.Errorf("%s: fetch, download and the copy button disagree:\nfetch:\n%s\ndownload:\n%s\ncopy:\n%s", locator, fetched, downloaded, copied)
			}
			notes[locator] = fetched
		}
		if notes[link] != held {
			t.Errorf("the link is served as\n%s\nwant the extraction note held for it\n%s", notes[link], held)
		}
		note := notes[slack]
		if !strings.HasPrefix(note, "---\ntype: note\n") || okf.Value(note, publishapp.IntegrityKey) == "" ||
			okf.Value(note, "marioClaim") != "derived" || !strings.Contains(note, okf.BeginFence) {
			t.Errorf("the conversation is not a sealed, typed, fenced publish note:\n%s", note)
		}
		for key, want := range map[string]string{"sourceKind": "slack", "locator": slack, "date": "2026-08-04", "channel": "C0TRIALS"} {
			if got := okf.Value(note, key); got != want {
				t.Errorf("the conversation's %s = %q, want %q:\n%s", key, got, want, note)
			}
		}
		region, _ := okf.Region(note)
		if strings.Contains(region, "- **") || strings.Contains(region, "\n---\n") || !strings.Contains(region, "nitrogen on plot 4") {
			t.Errorf("the conversation's body is not its messages alone:\n%s", region)
		}
	}

	t.Run("live", func(t *testing.T) { check(t, startServe(t)) })
	if err := hostedPass(t.Context(), &cobra.Command{}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("the hosted pass: %v", err)
	}
	t.Run("indexed", func(t *testing.T) { check(t, startServe(t)) })
}
