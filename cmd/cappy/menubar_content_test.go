package main

import (
	"context"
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

	"github.com/morris-frank/cappy/internal/meeting/adapter/hostedcustody"
	"github.com/morris-frank/cappy/internal/meeting/contract"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

func TestTheMenuListsTodaysAndThisWeeksMeetingsAndWhatEachHolds(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "meetings")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for name, note := range map[string]string{
		"2026-10-14 Standup.md": "---\ntype: note\ndate: 2026-10-14\noccurredAt: 2026-10-14T09:30:00Z\ntitle: \"Standup\"\nparticipants:\n  - \"Mara Fraser\"\n  - \"Tess Vos\"\nmarioRender: \"sha256:aa\"\n---\n",
		"2026-10-13 Pending.md": "---\ntype: note\ndate: 2026-10-13\noccurredAt: 2026-10-13T15:00:00Z\ntitle: \"Pending\"\nmarioRender: \"sha256:bb\"\n---\n",
		"2026-10-12 Review.md":  "---\ntype: note\ndate: 2026-10-12\ntitle: \"Review\"\n---\n",
		"2026-10-09 Old.md":     "---\ntype: note\ndate: 2026-10-09\ntitle: \"Old\"\n---\n",
		"notes.txt":             "",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(note), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	transcribed := meetingdomain.Meeting{Parts: []meetingdomain.Part{{Kind: meetingdomain.KindTranscript, Canonical: true, ContentHash: "sha256:tt"}}}
	var opened []string
	c := deskContent{
		root:   func() string { return root },
		now:    func() time.Time { return time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC) },
		open:   func(_ context.Context, p string) error { opened = append(opened, p); return nil },
		corpus: "https://corpus.example",
		meeting: func(_ context.Context, hash string) (meetingdomain.Meeting, bool) {
			if hash == "" {
				t.Error("a note naming no document asked serve for one")
			}
			m, ok := map[string]meetingdomain.Meeting{"sha256:aa": transcribed, "sha256:bb": {}}[hash]
			return m, ok
		},
		transcript: func(_ context.Context, h string) (string, error) { return "/custody/" + h + ".vtt", nil },
	}
	got := c.with(func() menubar.Desk { return menubar.Desk{} })().Content

	rows := func(ms []menubar.Meeting) (out []string) {
		for _, m := range ms {
			out = append(out, m.When+" "+m.Title+" "+strings.Join(m.Attendees, ",")+" "+strings.Join(m.Held, ","))
		}
		return out
	}
	if want := []string{"09:30 Standup Mara Fraser,Tess Vos note,transcript"}; !slices.Equal(rows(got.Today), want) {
		t.Errorf("today %q, want %q", rows(got.Today), want)
	}
	if want := []string{"15:00 Pending  note,transcript pending", " Review  note"}; !slices.Equal(rows(got.Week), want) {
		t.Errorf("this week %q, want %q", rows(got.Week), want)
	}
	for i, want := range []time.Time{time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)} {
		if !got.Week[i].Day.Equal(want) {
			t.Errorf("week[%d].Day = %v, want %v", i, got.Week[i].Day, want)
		}
	}
	if got.Week[0].Transcript != nil || got.Week[1].Page != nil {
		t.Error("a pending transcript or a note naming no document drew a press it cannot keep")
	}
	m := got.Today[0]
	for _, press := range []func(context.Context){m.Note, m.Transcript, m.Page, got.Search} {
		press(context.Background())
	}
	link := "https://corpus.example/show?locator=sha256%3Aaa"
	if want := []string{filepath.Join(dir, "2026-10-14 Standup.md"), "/custody/sha256:tt.vtt", link, "https://corpus.example/"}; !slices.Equal(opened, want) {
		t.Errorf("opened %q, want %q", opened, want)
	}
}

func TestMeetingsWithNoRootDrawNothingAndNoneRenderedSaysSo(t *testing.T) {
	read := func(root string) menubar.Content {
		c := deskContent{root: func() string { return root }, now: time.Now}
		return c.with(func() menubar.Desk { return menubar.Desk{} })().Content
	}
	if got := read(""); got.Today != nil || got.Unread != "" {
		t.Errorf("no vault root: %+v, want no section", got)
	}
	if got := read(t.TempDir()); got.Unread != "No meetings rendered" {
		t.Errorf("no meetings/: %+v", got)
	}
}

// The menu reads a meeting and finds its transcript through hosted serve, as
// the dev: the document by its hash, and the capture by its bytes' hash among
// what the dev may read, opened on the corpus page. This machine holds neither.
func TestTheMenuReadsMeetingsAndTranscriptsThroughServe(t *testing.T) {
	meetings := meetingdomain.Assemble([]meetingdomain.Capture{{
		IntakeID: "019fda81-83cf-72d1-bd4a-f55b6715f8ae", SourceKind: "teams", Kind: meetingdomain.KindTranscript,
		ContentHash: "sha256:" + strings.Repeat("aa", 32), MediaType: "text/vtt", Title: "Standup",
		OccurredAt: time.Date(2026, 10, 14, 9, 30, 0, 0, time.UTC), OccurredAtSource: meetingdomain.DateSourceProvided,
		OccurredAtPrecision: meetingdomain.DatePrecisionDateTime,
	}}, nil, time.UTC)
	document, err := json.Marshal(contract.ToDocument(meetings[0]))
	if err != nil {
		t.Fatal(err)
	}
	hash := contenthash.String(string(document))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data any
		switch {
		case r.URL.Path == "/v1/object" && r.URL.Query().Get("key") == hash:
			data = map[string]any{"schemaVersion": 1, "key": hash, "data": document}
		case r.URL.Path == "/v1/custody":
			data = map[string]any{"captures": []map[string]any{
				{"key": "intake/teams/standup.vtt", "contentHash": "sha256:" + strings.Repeat("aa", 32)},
			}}
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"operation": "o", "status": "ok", "summary": "s", "data": data})
	}))
	t.Cleanup(server.Close)
	remote := corpusCustody{base: server.URL, hosted: hostedcustody.New(server.URL, "token")}

	got, ok := documentReader(time.Now, remote.document)(t.Context(), hash)
	if !ok || got.Title != "Standup" {
		t.Errorf("meeting = %+v, %v; want the document serve holds", got, ok)
	}
	if _, ok := documentReader(time.Now, remote.document)(t.Context(), "sha256:"+strings.Repeat("bb", 32)); ok {
		t.Error("a document serve does not answer read as held")
	}
	link, err := transcriptPage(t.Context(), remote, "https://corpus.example", "sha256:"+strings.Repeat("aa", 32))
	if want := "https://corpus.example/view?key=intake%2Fteams%2Fstandup.vtt"; err != nil || link != want {
		t.Errorf("transcript = %q, %v; want %q", link, err, want)
	}
	if link, err := transcriptPage(t.Context(), remote, "https://corpus.example", "sha256:"+strings.Repeat("cc", 32)); err != nil || link != "" {
		t.Errorf("an unheld transcript = %q, %v; want none", link, err)
	}
}

// A document serve does not answer is asked for again only after
// documentRetry, not at every draw of the menu (a missing render was asked
// for every 2.5 s).
func TestTheMenuAsksForAMissingDocumentOnlyAfterAWhile(t *testing.T) {
	at := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	asked := 0
	read := documentReader(func() time.Time { return at }, func(context.Context, string) ([]byte, error) {
		asked++
		return nil, errors.New("not found")
	})
	for range 3 {
		if _, ok := read(t.Context(), "sha256:"+strings.Repeat("cc", 32)); ok {
			t.Fatal("a missing document read as held")
		}
	}
	if asked != 1 {
		t.Errorf("asked serve %d times within the retry; want 1", asked)
	}
	at = at.Add(documentRetry)
	read(t.Context(), "sha256:"+strings.Repeat("cc", 32))
	if asked != 2 {
		t.Errorf("asked serve %d times after the retry; want 2", asked)
	}
}
