package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	notificationapp "github.com/morris-frank/cappy/internal/surface/notification/app"
)

// posted records every card a drop ends in.
type posted []notificationapp.Card

func (p *posted) Post(_ context.Context, c notificationapp.Card) error {
	*p = append(*p, c)
	return nil
}

// outcomes records how a drop stood each time it told the popover.
type outcomes []menubar.Dropped

func (o *outcomes) report(d menubar.Dropped) { *o = append(*o, d) }

func dropped(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestADroppedTextFileIsNarratedBesideItAndSaysSo(t *testing.T) {
	for _, name := range []string{"notes.md", "notes.txt", "notes.markdown", "NOTES"} {
		t.Run(name, func(t *testing.T) {
			clitest.IsolatedStore(t)
			w := newFakeWorker(t)
			w.speaks("speech-narrate", "The plots were sampled twice.")
			opened := withPlayer(t)
			log := capturedLog(t)
			var cards posted
			var told outcomes
			path := dropped(t, name, "Plots were sampled in spring and autumn.")

			if err := (deskExplain{w: w.worker, cards: &cards}).File(context.Background(), path, told.report); err != nil {
				t.Fatal(err)
			}

			if got := w.calls("speech-narrate"); len(got) != 1 || string(got[0].body) != `{"text":"Plots were sampled in spring and autumn."}`+"\n" {
				t.Errorf("the worker heard %+v, want the file's text", got)
			}
			mp3 := strings.TrimSuffix(path, filepath.Ext(path)) + ".mp3"
			if b, err := os.ReadFile(mp3); err != nil || string(b) != "mp3 bytes" {
				t.Errorf("beside the file: %q, %v; want the worker's audio at %s", b, err, mp3)
			}
			if len(cards) != 1 || cards[0].Reveal != mp3 || !strings.Contains(cards[0].Title, "Explained") || !strings.Contains(cards[0].Body, "notes.mp3") && !strings.Contains(cards[0].Body, "NOTES.mp3") {
				t.Errorf("cards = %+v, want one saying it is done, revealing %s", cards, mp3)
			}
			if want := (outcomes{{Name: name, State: menubar.DropNarrating}, {Name: name, State: menubar.DropDone, Path: mp3}}); !slices.Equal(told, want) {
				t.Errorf("the popover was told %+v, want %+v", told, want)
			}
			if len(*opened) != 0 {
				t.Errorf("the player was handed %v; nothing plays", *opened)
			}
			noWordsIn(t, log.String(), "sampled", "spring", "autumn")
		})
	}
}

// A file that is not text is refused before the worker is asked anything.
func TestADroppedFileThatIsNotTextIsRefusedAndNothingIsSent(t *testing.T) {
	for name, body := range map[string]string{
		"report.pdf": "%PDF-1.7 text-looking",
		"plot.png":   "\x89PNG\r\n\x1a\n\x00\x00",
		"notes.md":   "\x00\x01\x02 binary in disguise",
	} {
		t.Run(name, func(t *testing.T) {
			clitest.IsolatedStore(t)
			w := newFakeWorker(t)
			w.speaks("speech-narrate", "unused")
			var cards posted
			var told outcomes
			path := dropped(t, name, body)

			if err := (deskExplain{w: w.worker, cards: &cards}).File(context.Background(), path, told.report); err == nil {
				t.Fatal("a file that is not text was explained")
			}
			if got := w.calls("speech-narrate"); len(got) != 0 {
				t.Errorf("the worker was sent %d requests for a refused file", len(got))
			}
			if len(cards) != 1 || !strings.Contains(cards[0].Title, "not explained") || cards[0].Reveal != "" {
				t.Errorf("cards = %+v, want one refusal", cards)
			}
			if want := (outcomes{{Name: name, State: menubar.DropRefused, Reason: errNotText.Error()}}); !slices.Equal(told, want) {
				t.Errorf("the popover was told %+v, want only the refusal %+v, never narrating", told, want)
			}
		})
	}
}

// A worker that fails is a card saying so, no file beside the input, and one
// log line naming no words.
func TestAFailedExplanationIsACardAndNoFile(t *testing.T) {
	clitest.IsolatedStore(t)
	w := newFakeWorker(t)
	w.refuse("speech-narrate", http.StatusServiceUnavailable, "no OpenRouter key")
	log := capturedLog(t)
	var cards posted
	var told outcomes
	path := dropped(t, "secret.md", "the confidential benchmark numbers")

	if err := (deskExplain{w: w.worker, cards: &cards}).File(context.Background(), path, told.report); err == nil {
		t.Fatal("a failed explanation reported success")
	}
	if _, err := os.Stat(strings.TrimSuffix(path, ".md") + ".mp3"); !os.IsNotExist(err) {
		t.Errorf("an mp3 was written for a failed explanation: %v", err)
	}
	if len(cards) != 1 || !strings.Contains(cards[0].Title, "not explained") {
		t.Errorf("cards = %+v, want one failure", cards)
	}
	if len(told) != 2 || told[0].State != menubar.DropNarrating || told[1].State != menubar.DropFailed || told[1].Reason == "" || strings.Contains(told[1].Reason, "OpenRouter") {
		t.Errorf("the popover was told %+v, want narrating then failed with a reason naming no worker detail", told)
	}
	if n := strings.Count(log.String(), "board: the explanation failed"); n != 1 {
		t.Errorf("logged the failure %d times, want once:\n%s", n, log)
	}
	noWordsIn(t, log.String(), "confidential", "benchmark")
}

// A web drop, which has no path, is fetched into downloads under its own name
// and then explained as a file there; a path is itself.
func TestAWebDropIsDownloadedUnderItsNameThenExplained(t *testing.T) {
	clitest.IsolatedStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		_, _ = rw.Write([]byte("Plots were sampled in spring."))
	}))
	t.Cleanup(srv.Close)
	w := newFakeWorker(t)
	w.speaks("speech-narrate", "The plots were sampled.")
	withPlayer(t)
	var cards posted
	downloads := t.TempDir()
	d := deskExplain{w: w.worker, cards: &cards, downloads: downloads, client: srv.Client()}

	var told outcomes
	d.with(func() menubar.Desk { return menubar.Desk{} })().Drop(t.Context(), srv.URL+"/field/notes.md", told.report)

	if b, err := os.ReadFile(filepath.Join(downloads, "notes.md")); err != nil || string(b) != "Plots were sampled in spring." {
		t.Errorf("downloads/notes.md = %q, %v; want the page's body", b, err)
	}
	if _, err := os.Stat(filepath.Join(downloads, "notes.mp3")); err != nil {
		t.Errorf("no audio beside the download: %v", err)
	}
	if len(told) == 0 || told[len(told)-1].State != menubar.DropDone {
		t.Errorf("the popover was told %+v, want it to end done", told)
	}
	if got, err := d.local(t.Context(), "/tmp/x.md"); err != nil || got != "/tmp/x.md" {
		t.Errorf("a path = %q, %v; want itself", got, err)
	}
}

// noWordsIn fails if the log carries any of words.
func noWordsIn(t *testing.T, log string, words ...string) {
	t.Helper()
	for _, w := range words {
		if strings.Contains(log, w) {
			t.Errorf("the log carries the words %q:\n%s", w, log)
		}
	}
}
