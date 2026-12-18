package slack_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/slack"
)

// huddleWorkspace answers the three request shapes a huddle capture makes:
// `conversations.history`, `files.info`, and the file download on Slack's file
// host. It records every one of them, because the decisions worth testing here
// are about which requests are made — a transcript this adapter must never ask
// for is proven absent only by looking at what was asked.
type huddleWorkspace struct {
	*httptest.Server
	t *testing.T

	mu    sync.Mutex
	asked []string

	// history is the top-level messages per channel id, already JSON.
	history map[string][]string
	// files is the `files.info` answer per file id, already JSON, minus the
	// url_private — which is filled in at serve time because it has to name this
	// server's own address.
	files map[string]string
	// bodies is what a download of each file id answers with.
	bodies map[string]string
	// redirects are the file ids that answer 302 to a login page, which is what
	// Slack does with a file the token may not have.
	redirects map[string]bool
}

func newHuddleWorkspace(t *testing.T) *huddleWorkspace {
	t.Helper()

	w := &huddleWorkspace{
		t:         t,
		history:   map[string][]string{},
		files:     map[string]string{},
		bodies:    map[string]string{},
		redirects: map[string]bool{},
	}
	w.Server = httptest.NewServer(http.HandlerFunc(w.handle))
	t.Cleanup(w.Close)
	return w
}

func (w *huddleWorkspace) handle(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	w.asked = append(w.asked, r.URL.Path+"?"+r.URL.RawQuery)
	w.mu.Unlock()

	if got := r.Header.Get("Authorization"); got != "Bearer xoxb-test" {
		w.t.Errorf("Authorization = %q, want the bot token as a bearer", got)
	}

	switch {
	case r.URL.Path == "/api/conversations.history":
		messages := w.history[r.URL.Query().Get("channel")]
		if oldest := r.URL.Query().Get("oldest"); oldest != "" {
			messages = after(messages, oldest)
		}
		rw.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(rw, `{"ok":true,"messages":[`+strings.Join(messages, ",")+`]}`)

	case r.URL.Path == "/api/files.info":
		id := r.URL.Query().Get("file")
		body, ok := w.files[id]
		rw.Header().Set("Content-Type", "application/json")
		if !ok {
			_, _ = io.WriteString(rw, `{"ok":false,"error":"file_not_found"}`)
			return
		}
		// url_private has to point back at this server, so it is spliced in
		// here rather than written into the fixture.
		_, _ = io.WriteString(rw, `{"ok":true,"file":`+
			strings.Replace(body, `"url_private":""`, `"url_private":"`+w.URL+`/files-pri/`+id+`"`, 1)+`}`)

	case strings.HasPrefix(r.URL.Path, "/files-pri/"):
		id := strings.TrimPrefix(r.URL.Path, "/files-pri/")
		if w.redirects[id] {
			// Exactly what Slack answers for a file the token may not read: a
			// redirect to a browser sign-in, never a 4xx and never an error
			// envelope.
			rw.Header().Set("Location", "https://example.slack.com/?redir=%2Ffiles-pri%2F"+id)
			rw.WriteHeader(http.StatusFound)
			_, _ = io.WriteString(rw, `<a href="...">Found</a>.`)
			return
		}
		body, ok := w.bodies[id]
		if !ok {
			rw.WriteHeader(http.StatusNotFound)
			return
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(rw, body)

	default:
		rw.WriteHeader(http.StatusNotFound)
	}
}

func (w *huddleWorkspace) requests() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.asked...)
}

func huddleConnectorFor(w *huddleWorkspace, channels ...string) *slack.Connector {
	return slack.New(slack.NewClient("xoxb-test", slack.WithBaseURL(w.URL)), channels)
}

// endedHuddle is a `huddle_thread` message shaped like the ones Slack actually
// sends — copied from a real payload rather than written from a schema, which is
// the corpus rule: `transcript_file_id` names the notes canvas despite its name,
// and a fixture that tidied that up would test cappy against cappy's
// assumptions.
const endedHuddle = `{"type":"message","subtype":"huddle_thread","ts":"1788367103.940189",` +
	`"thread_ts":"1788367103.940189","user":"U0HOST","text":"",` +
	`"room":{"id":"R0BU25RFVSB","call_family":"huddle","has_ended":true,` +
	`"date_start":1788367103,"date_end":1788368000,` +
	`"transcript_file_id":"F0NOTES","participant_history":["U0HOST","U0GUEST"],` +
	`"participants":[]}}`

// notesFile is the `files.info` answer for that canvas, again shaped like the
// real one: a `quip` file, flagged as a huddle canvas and as AI-modified, naming
// a *separate* transcript file this adapter must never fetch.
const notesFile = `{"id":"F0NOTES","filetype":"quip","mode":"quip",` +
	`"title":"Huddle notes: 02/09/2026","url_private":"",` +
	`"is_huddle_canvas":true,"is_modified_by_ai":true,` +
	`"huddle_date_start":1788367103,"huddle_date_end":1788368000,` +
	`"huddle_transcript_file_id":"F0TRANSCRIPT"}`

func TestASweepCapturesTheNotesCanvasOfAnEndedHuddle(t *testing.T) {
	t.Parallel()

	w := newHuddleWorkspace(t)
	w.history["C0CUSTEXA"] = []string{endedHuddle}
	w.files["F0NOTES"] = notesFile
	w.bodies["F0NOTES"] = `<div class="quip-canvas-content"><h1>Huddle notes</h1></div>`

	sweep, err := huddleConnectorFor(w, "C0CUSTEXA").CollectHuddleNotes(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("CollectHuddleNotes() error = %v, want nil", err)
	}

	if sweep.Channels != 1 || sweep.Huddles != 1 || sweep.WithoutNotes != 0 {
		t.Errorf("Channels/Huddles/WithoutNotes = %d/%d/%d, want 1/1/0",
			sweep.Channels, sweep.Huddles, sweep.WithoutNotes)
	}
	if len(sweep.Found) != 1 {
		t.Fatalf("Found %d notes, want 1", len(sweep.Found))
	}

	found := sweep.Found[0]
	if found.Kind != slack.KindHuddleNotes {
		t.Errorf("Kind = %q, want %q", found.Kind, slack.KindHuddleNotes)
	}
	// Keyed by the huddle's thread ts and not by the file id, so regenerated
	// notes reach the store as a revision of this huddle rather than as a second
	// artifact beside it.
	if want := "slack/channels/C0CUSTEXA/huddles/1788367103.940189/notes"; found.Locator != want {
		t.Errorf("Locator = %q, want %q", found.Locator, want)
	}
	if found.MediaType != "text/html" {
		t.Errorf("MediaType = %q, want text/html", found.MediaType)
	}

	// The bytes the source sent, verbatim.
	body, err := huddleConnectorFor(w).Fetch(context.Background(), found)
	if err != nil {
		t.Fatalf("Fetch() error = %v, want nil", err)
	}
	defer func() { _ = body.Close() }()
	raw, _ := io.ReadAll(body)
	if got, want := string(raw), w.bodies["F0NOTES"]; got != want {
		t.Errorf("stored bytes = %q, want %q", got, want)
	}

	assoc := found.Association
	if assoc.SeriesKey != "C0CUSTEXA" {
		t.Errorf("SeriesKey = %q, want the channel id", assoc.SeriesKey)
	}
	if assoc.Title != "Huddle notes: 02/09/2026" {
		t.Errorf("Title = %q, want the title Slack gave the canvas", assoc.Title)
	}
	if want := time.Unix(1788367103, 0).UTC(); !assoc.OccurredAt.Equal(want) {
		t.Errorf("OccurredAt = %v, want the huddle's own start %v", assoc.OccurredAt, want)
	}
	// Everyone who was in the huddle, from participant_history — the roster a
	// channel message does not have. `participants` is empty on an ended huddle,
	// so reading that instead would silently record nobody.
	if len(assoc.Participants) != 2 {
		t.Fatalf("Participants = %d, want 2", len(assoc.Participants))
	}
	for _, p := range assoc.Participants {
		if p.Role != "attendee" {
			t.Errorf("Participant %q role = %q, want attendee", p.Handle, p.Role)
		}
	}
}

// The transcript is the deliberate absence, and this is what asserts it: a bot
// token cannot download one, so the adapter must not spend a round trip
// discovering that on every huddle of every run.
func TestASweepNeverAsksForTheRawHuddleTranscript(t *testing.T) {
	t.Parallel()

	w := newHuddleWorkspace(t)
	w.history["C0CUSTEXA"] = []string{endedHuddle}
	w.files["F0NOTES"] = notesFile
	w.bodies["F0NOTES"] = `<div class="quip-canvas-content"></div>`
	// Present and readable, so the test fails on the adapter asking rather than
	// on the fixture refusing.
	w.files["F0TRANSCRIPT"] = `{"id":"F0TRANSCRIPT","filetype":"huddle_transcript","url_private":""}`
	w.bodies["F0TRANSCRIPT"] = `word for word`

	if _, err := huddleConnectorFor(w, "C0CUSTEXA").CollectHuddleNotes(context.Background(), time.Time{}); err != nil {
		t.Fatalf("CollectHuddleNotes() error = %v, want nil", err)
	}

	for _, asked := range w.requests() {
		if strings.Contains(asked, "F0TRANSCRIPT") {
			t.Errorf("the sweep asked for the raw transcript: %s", asked)
		}
	}
}

// The regression test for the one failure that would store plausible bytes under
// a real locator. Slack refuses an unauthorised download with 302 to a sign-in
// page, so a client following redirects reads a login form as HTTP 200 and the
// store hashes it as this huddle's notes — permanently, because the first bytes
// are the artifact's identity.
func TestARedirectedDownloadIsARefusalAndNotNotes(t *testing.T) {
	t.Parallel()

	w := newHuddleWorkspace(t)
	w.history["C0CUSTEXA"] = []string{endedHuddle}
	w.files["F0NOTES"] = notesFile
	w.redirects["F0NOTES"] = true

	_, err := huddleConnectorFor(w, "C0CUSTEXA").CollectHuddleNotes(context.Background(), time.Time{})
	if err == nil {
		t.Fatal("CollectHuddleNotes() error = nil, want a refusal")
	}
	if code, ok := slack.Code(err); !ok || code != "not_authed_for_file" {
		t.Errorf("Code(err) = %q/%v, want not_authed_for_file", code, ok)
	}
}

// A huddle nobody turned notes on for, and every huddle held before the feature
// existed, states no file. That is ordinary and counted, not an error — and the
// watermark still moves, or the channel is re-read from the same position
// forever.
func TestAHuddleWithNoNotesIsCountedAndNotAFailure(t *testing.T) {
	t.Parallel()

	w := newHuddleWorkspace(t)
	w.history["C0CUSTEXA"] = []string{
		`{"type":"message","subtype":"huddle_thread","ts":"1782224064.747219",` +
			`"room":{"id":"R0OLD","call_family":"huddle","has_ended":true,` +
			`"transcript_file_id":null,"participant_history":["U0HOST"]}}`,
		`{"type":"message","ts":"1782224999.000100","user":"U0TILLY","text":"after the huddle"}`,
	}

	sweep, err := huddleConnectorFor(w, "C0CUSTEXA").CollectHuddleNotes(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("CollectHuddleNotes() error = %v, want nil", err)
	}
	if sweep.Huddles != 1 || sweep.WithoutNotes != 1 || len(sweep.Found) != 0 {
		t.Errorf("Huddles/WithoutNotes/Found = %d/%d/%d, want 1/1/0",
			sweep.Huddles, sweep.WithoutNotes, len(sweep.Found))
	}
	// Moved by the ordinary message too, which this sweep captures nothing from.
	if want := time.Unix(1782224999, 100*int64(time.Microsecond)).UTC(); !sweep.Watermark.Equal(want) {
		t.Errorf("Watermark = %v, want %v — every row read moves it", sweep.Watermark, want)
	}
}

// The huddle watermark is this capture's own, so an incremental run asks Slack
// for the window after it and nothing earlier.
func TestAnIncrementalHuddleSweepAsksOnlyForWhatIsNew(t *testing.T) {
	t.Parallel()

	w := newHuddleWorkspace(t)
	w.history["C0CUSTEXA"] = []string{endedHuddle}
	w.files["F0NOTES"] = notesFile
	w.bodies["F0NOTES"] = `<div class="quip-canvas-content"></div>`

	since := time.Unix(1788367104, 0).UTC()
	sweep, err := huddleConnectorFor(w, "C0CUSTEXA").CollectHuddleNotes(context.Background(), since)
	if err != nil {
		t.Fatalf("CollectHuddleNotes() error = %v, want nil", err)
	}
	if len(sweep.Found) != 0 {
		t.Errorf("Found %d notes, want 0 — the huddle is behind the watermark", len(sweep.Found))
	}
	if sweep.Channels != 1 {
		t.Errorf("Channels = %d, want 1 — a channel read and found empty was still read", sweep.Channels)
	}
}

// A capture configured with no channels is an error, not an empty success —
// the same rule the message sweep keeps, and for the same reason.
func TestAHuddleSweepWithNoChannelsRefuses(t *testing.T) {
	t.Parallel()

	w := newHuddleWorkspace(t)
	if _, err := huddleConnectorFor(w).CollectHuddleNotes(context.Background(), time.Time{}); err == nil {
		t.Fatal("CollectHuddleNotes() error = nil, want ErrNoChannels")
	}
}

func TestAHuddleSweepPassesOverAChannelTheBotCannotReach(t *testing.T) {
	t.Parallel()

	for _, code := range []string{"not_in_channel", "channel_not_found", "is_archived"} {
		server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			rw.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("channel") == "C0FORBIDDEN" {
				_, _ = io.WriteString(rw, `{"ok":false,"error":"`+code+`"}`)
				return
			}
			_, _ = io.WriteString(rw, `{"ok":true,"messages":[{"ts":"1756728000.000100","user":"U0HUGO"}]}`)
		}))
		connector := slack.New(
			slack.NewClient("xoxb-test", slack.WithBaseURL(server.URL)),
			[]string{"C0FINE", "C0FORBIDDEN", "C0ALSOFINE"},
		)
		sweep, err := connector.CollectHuddleNotes(context.Background(), time.Time{})
		server.Close()
		if err != nil {
			t.Fatalf("%s: CollectHuddleNotes() error = %v, want nil", code, err)
		}
		if len(sweep.Unreachable) != 1 || sweep.Unreachable[0] != "C0FORBIDDEN" {
			t.Errorf("%s: Unreachable = %v, want [C0FORBIDDEN]", code, sweep.Unreachable)
		}
	}
}
