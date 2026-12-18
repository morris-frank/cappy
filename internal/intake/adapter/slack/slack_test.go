package slack_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/slack"
	"github.com/morris-frank/cappy/internal/intake/domain"
)

// workspace is a fixture-backed stand-in for one Slack workspace. It answers the
// two request shapes cappy makes and records them, so a test can assert what
// cappy asked as well as what it concluded — the sweep's rules are about which
// requests are made and when they stop, and no returned value would reveal a
// breach of them.
type workspace struct {
	*httptest.Server
	t *testing.T

	mu sync.Mutex
	// asked records every request path and query, in order.
	asked []string
	// history is the top-level messages per channel id, already JSON.
	history map[string][]string
	// replies is the reply listing per "channel/parentTS", already JSON. Slack
	// puts the parent first in its own reply listing, and these fixtures do too,
	// because the deduplication that depends on it is a rule worth testing
	// against the real shape.
	replies map[string][]string
}

func newWorkspace(t *testing.T) *workspace {
	t.Helper()

	w := &workspace{
		t:       t,
		history: map[string][]string{},
		replies: map[string][]string{},
	}
	w.Server = httptest.NewServer(http.HandlerFunc(w.handle))
	t.Cleanup(w.Close)
	return w
}

func (w *workspace) handle(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	w.asked = append(w.asked, r.URL.Path+"?"+r.URL.RawQuery)
	w.mu.Unlock()

	if got := r.Header.Get("Authorization"); got != "Bearer xoxb-test" {
		w.t.Errorf("Authorization = %q, want the bot token as a bearer", got)
	}

	query := r.URL.Query()
	channel := query.Get("channel")

	var messages []string
	switch r.URL.Path {
	case "/api/conversations.history":
		messages = w.history[channel]
		// The window Slack applies, applied here too: `oldest` is exclusive, so
		// a fixture that ignored it would let a watermark test pass against a
		// server that never filtered anything.
		if oldest := query.Get("oldest"); oldest != "" {
			messages = after(messages, oldest)
		}
	case "/api/conversations.replies":
		messages = w.replies[channel+"/"+query.Get("ts")]
	default:
		rw.WriteHeader(http.StatusNotFound)
		return
	}

	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(rw, `{"ok":true,"messages":[`+strings.Join(messages, ",")+`]}`)
}

func (w *workspace) requests() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.asked...)
}

// after keeps the messages strictly newer than oldest, the way Slack's
// exclusive `oldest` bound does.
func after(messages []string, oldest string) []string {
	kept := make([]string, 0, len(messages))
	for _, raw := range messages {
		var record struct {
			TS string `json:"ts"`
		}
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			continue
		}
		if record.TS > oldest {
			kept = append(kept, raw)
		}
	}
	return kept
}

func connectorFor(w *workspace, channels ...string) *slack.Connector {
	return slack.New(slack.NewClient("xoxb-test", slack.WithBaseURL(w.URL)), channels)
}

func TestASweepCapturesAnOrdinaryMessageWithWhatSlackSaidAboutIt(t *testing.T) {
	t.Parallel()

	w := newWorkspace(t)
	w.history["C0CUSTEXA"] = []string{
		`{"type":"message","ts":"1756728123.456789","user":"U0TILLY",` +
			`"user_profile":{"display_name":"tilly"},` +
			`"text":"Insect gut samples arrived. 4x4 block, cover crop on arms 3 and 4."}`,
	}

	sweep, err := connectorFor(w, "C0CUSTEXA").Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}

	if sweep.Channels != 1 {
		t.Errorf("Channels = %d, want 1", sweep.Channels)
	}
	if len(sweep.Found) != 1 {
		t.Fatalf("Found %d messages, want 1", len(sweep.Found))
	}

	found := sweep.Found[0]
	if found.Kind != slack.KindMessage {
		t.Errorf("Kind = %q, want %q", found.Kind, slack.KindMessage)
	}
	// (channel, ts), because a ts is unique only within its channel. A locator
	// of the ts alone would collide across channels and make two different
	// messages one artifact.
	if want := "slack/channels/C0CUSTEXA/messages/1756728123.456789"; found.Locator != want {
		t.Errorf("Locator = %q, want %q", found.Locator, want)
	}
	// The channel id is not in the bytes — conversations.history does not echo
	// it — so it is recorded in the association or it is lost.
	if found.Association.SeriesKey != "C0CUSTEXA" {
		t.Errorf("SeriesKey = %q, want the channel id", found.Association.SeriesKey)
	}
	if found.Association.OccurredAtSource != domain.DateSourceProvided {
		t.Errorf("OccurredAtSource = %q, want source-provided", found.Association.OccurredAtSource)
	}
	if found.Association.OccurredAtPrecision != domain.DatePrecisionDateTime {
		t.Errorf("OccurredAtPrecision = %q, want datetime", found.Association.OccurredAtPrecision)
	}
	participants := found.Association.Participants
	if len(participants) != 1 || participants[0].Handle != "U0TILLY" || participants[0].Role != "sender" {
		t.Errorf("Participants = %+v, want one sender identified by user id", participants)
	}
	// A channel message has no recipient list. The channel is who received it,
	// and that is already the SeriesKey; recording every member as a recipient
	// would be cappy inventing a roster Slack never stated.
	for _, p := range participants {
		if p.Role == "recipient" {
			t.Error("a channel message recorded a recipient; Slack states none")
		}
	}
}

// The bytes are the artifact. What cappy stores is what Slack sent, byte for
// byte — not a re-encoding, which would be cappy's rendering of the record
// rather than the record.
func TestTheCapturedBytesAreTheOnesSlackSent(t *testing.T) {
	t.Parallel()

	const raw = `{"type":"message","ts":"1756728123.456789","user":"U0HUGO","text":"cover crop trial","x_unknown_field":42}`

	w := newWorkspace(t)
	w.history["C0V1"] = []string{raw}

	connector := connectorFor(w, "C0V1")
	sweep, err := connector.Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}

	body, err := connector.Fetch(context.Background(), sweep.Found[0])
	if err != nil {
		t.Fatalf("Fetch() error = %v, want nil", err)
	}
	defer func() { _ = body.Close() }()

	stored, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(stored) != raw {
		t.Errorf("stored bytes = %s, want the bytes Slack sent unchanged", stored)
	}
}

// A Discovered that did not come from a sweep holds no bytes. Handing back an
// empty body would store zero bytes under a real locator and record the hash of
// nothing as that message's identity.
func TestFetchRefusesAMessageThatCameFromNowhere(t *testing.T) {
	t.Parallel()

	w := newWorkspace(t)
	connector := connectorFor(w, "C0V1")

	_, err := connector.Fetch(context.Background(), slack.Discovered{Locator: "invented"})
	if err == nil {
		t.Fatal("Fetch() error = nil, want a refusal to store bytes nobody fetched")
	}
}

// Thread replies do not appear in a channel's history — only the parent does —
// so a capture that read history alone would take the question and leave every
// answer behind. The parent arrives once, not twice, although Slack returns it
// at the head of its own reply listing.
func TestAThreadsRepliesAreCapturedAndTheParentIsNotDoubled(t *testing.T) {
	t.Parallel()

	parent := `{"type":"message","ts":"1756728000.000100","user":"U0NILS",` +
		`"thread_ts":"1756728000.000100","reply_count":2,"text":"Val del Pino sampling design"}`

	w := newWorkspace(t)
	w.history["C0SLM"] = []string{parent}
	w.replies["C0SLM/1756728000.000100"] = []string{
		parent,
		`{"type":"message","ts":"1756728100.000200","user":"U0TILLY","thread_ts":"1756728000.000100","text":"coordinates attached"}`,
		`{"type":"message","ts":"1756728200.000300","user":"U0NILS","thread_ts":"1756728000.000100","text":"cover crop on block B"}`,
	}

	sweep, err := connectorFor(w, "C0SLM").Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}

	if len(sweep.Found) != 3 {
		t.Fatalf("Found %d messages, want the parent and its two replies", len(sweep.Found))
	}
	seen := map[string]int{}
	for _, found := range sweep.Found {
		seen[found.TS]++
	}
	if seen["1756728000.000100"] != 1 {
		t.Errorf("the parent was captured %d times, want exactly 1", seen["1756728000.000100"])
	}
}

// A thread with no replies costs no second call. Slack's per-minute tier is the
// binding constraint on a sweep of a dozen channels, so a call per top-level
// message would be the difference between a capture that finishes and one that
// spends the run rate-limited.
func TestAMessageThatIsNotAThreadParentCostsNoRepliesCall(t *testing.T) {
	t.Parallel()

	w := newWorkspace(t)
	w.history["C0V1"] = []string{
		`{"type":"message","ts":"1756728000.000100","user":"U0HUGO","text":"no thread here"}`,
	}

	if _, err := connectorFor(w, "C0V1").Collect(context.Background(), time.Time{}); err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}

	for _, asked := range w.requests() {
		if strings.HasPrefix(asked, "/api/conversations.replies") {
			t.Errorf("asked for replies to a message with none: %s", asked)
		}
	}
}

// The allow-list. Channel furniture is skipped, and it is skipped by *not being
// named* rather than by being listed — so a subtype Slack invents next year is
// not captured until somebody decides it is worth capturing.
func TestChannelFurnitureIsNotCaptured(t *testing.T) {
	t.Parallel()

	w := newWorkspace(t)
	w.history["C0V1"] = []string{
		`{"type":"message","subtype":"channel_join","ts":"1756728000.000100","user":"U0NEW","text":"has joined"}`,
		`{"type":"message","subtype":"channel_topic","ts":"1756728001.000100","user":"U0NEW","text":"set the topic"}`,
		`{"type":"message","subtype":"a_subtype_slack_has_not_invented_yet","ts":"1756728002.000100","user":"U0NEW"}`,
		`{"type":"message","subtype":"file_share","ts":"1756728003.000100","user":"U0HUGO","text":"metadata sheet"}`,
		`{"type":"message","ts":"1756728004.000100","user":"U0HUGO","text":"and the coordinates"}`,
	}

	sweep, err := connectorFor(w, "C0V1").Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}

	if len(sweep.Found) != 2 {
		t.Fatalf("Found %d messages, want the file share and the plain message", len(sweep.Found))
	}
	for _, found := range sweep.Found {
		if found.TS < "1756728003" {
			t.Errorf("captured %s, which is channel furniture", found.TS)
		}
	}
}

// The watermark is the newest timestamp the sweep *saw*, including messages it
// skipped. A channel whose newest traffic is all joins and leaves would
// otherwise be re-read from the same position forever.
func TestASkippedMessageStillMovesTheWatermark(t *testing.T) {
	t.Parallel()

	w := newWorkspace(t)
	w.history["C0V1"] = []string{
		`{"type":"message","ts":"1756728000.000100","user":"U0HUGO","text":"real"}`,
		`{"type":"message","subtype":"channel_join","ts":"1756729999.000100","user":"U0NEW"}`,
	}

	sweep, err := connectorFor(w, "C0V1").Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}

	if got := sweep.Watermark.UTC().Format(time.RFC3339Nano); got != "2025-09-01T12:33:19.0001Z" {
		t.Errorf("Watermark = %s, want the join notice's timestamp", got)
	}
}

// The window is applied by Slack, from the watermark, exclusively — so a run
// that already captured a message does not ask for it again.
func TestTheStoredWatermarkBecomesAnExclusiveWindow(t *testing.T) {
	t.Parallel()

	w := newWorkspace(t)
	w.history["C0V1"] = []string{
		`{"type":"message","ts":"1756728000.000100","user":"U0HUGO","text":"already captured"}`,
		`{"type":"message","ts":"1756728500.000200","user":"U0HUGO","text":"new"}`,
	}

	first, err := connectorFor(w, "C0V1").Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}

	second, err := connectorFor(w, "C0V1").Collect(context.Background(), slack.CutoffFrom(first.Watermark, false))
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	if len(second.Found) != 0 {
		t.Errorf("a second sweep found %d messages, want none: the window is exclusive", len(second.Found))
	}

	// And --full is the only way back past it, which is also the only way to
	// reach a reply posted into a thread older than the watermark.
	full, err := connectorFor(w, "C0V1").Collect(context.Background(), slack.CutoffFrom(first.Watermark, true))
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	if len(full.Found) != 2 {
		t.Errorf("a full sweep found %d messages, want all 2", len(full.Found))
	}
}

// A sweep with nothing to read is an error, not an empty success. A capture
// whose channel list went missing would otherwise report "0 messages" and look
// exactly like a quiet week, forever.
func TestASweepWithNoChannelsRefusesRatherThanReportingSuccess(t *testing.T) {
	t.Parallel()

	w := newWorkspace(t)

	for _, channels := range [][]string{nil, {}, {"", "  "}} {
		_, err := connectorFor(w, channels...).Collect(context.Background(), time.Time{})
		if err == nil {
			t.Errorf("Collect() with channels %q: error = nil, want a refusal", channels)
		}
	}
}

// A channel listed twice is read once. The alternative reports double the
// messages the workspace holds and spends double the rate-limit budget doing it.
func TestAChannelListedTwiceIsReadOnce(t *testing.T) {
	t.Parallel()

	w := newWorkspace(t)
	w.history["C0V1"] = []string{
		`{"type":"message","ts":"1756728000.000100","user":"U0HUGO","text":"once"}`,
	}

	sweep, err := connectorFor(w, "C0V1", "C0V1").Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	if sweep.Channels != 1 || len(sweep.Found) != 1 {
		t.Errorf("Channels = %d, Found = %d; want 1 and 1", sweep.Channels, len(sweep.Found))
	}
}

// One channel failing stops the sweep. Every channel is read against a single
// shared watermark, so a channel quietly skipped is a hole the watermark moves
// past and nothing ever looks behind again — the same rule, and the same
// reasoning, as the HubSpot sweep's.
func TestOneUnreadableChannelStopsTheWholeSweep(t *testing.T) {
	t.Parallel()

	sweep, err := sweepWithRefusal(t, "missing_scope")
	if err == nil {
		t.Fatal("Collect() error = nil, want the sweep to stop on the unreadable channel")
	}
	if code, ok := slack.Code(err); !ok || code != "missing_scope" {
		t.Errorf("Code(err) = %q, %v; want missing_scope, true", code, ok)
	}
	// Nothing partial escapes. The caller keeps the watermark it already had.
	if len(sweep.Found) != 0 || sweep.Watermark != (time.Time{}) {
		t.Errorf("a failed sweep returned %d messages and watermark %v, want neither", len(sweep.Found), sweep.Watermark)
	}
}

// A channel deleted, archived or left is configuration gone stale, not a read
// that failed: it is listed and passed over, and the rest is captured.
func TestAChannelTheBotCannotReachIsListedAndPassedOver(t *testing.T) {
	t.Parallel()

	for _, code := range []string{"not_in_channel", "channel_not_found", "is_archived"} {
		sweep, err := sweepWithRefusal(t, code)
		if err != nil {
			t.Fatalf("%s: Collect() error = %v, want nil", code, err)
		}
		if sweep.Channels != 2 || len(sweep.Found) != 2 {
			t.Errorf("%s: Channels = %d, Found = %d; want 2 and 2", code, sweep.Channels, len(sweep.Found))
		}
		if len(sweep.Unreachable) != 1 || sweep.Unreachable[0] != "C0FORBIDDEN" {
			t.Errorf("%s: Unreachable = %v, want [C0FORBIDDEN]", code, sweep.Unreachable)
		}
	}
}

// sweepWithRefusal reads three channels, the middle one refused with code.
func sweepWithRefusal(t *testing.T, code string) (slack.Sweep, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusOK)
		if r.URL.Query().Get("channel") == "C0FORBIDDEN" {
			// HTTP 200 with ok:false — the shape that would read as an empty
			// channel to anything checking the status alone.
			_, _ = io.WriteString(rw, `{"ok":false,"error":"`+code+`"}`)
			return
		}
		_, _ = io.WriteString(rw, `{"ok":true,"messages":[{"ts":"1756728000.000100","user":"U0HUGO"}]}`)
	}))
	t.Cleanup(server.Close)

	connector := slack.New(
		slack.NewClient("xoxb-test", slack.WithBaseURL(server.URL)),
		[]string{"C0FINE", "C0FORBIDDEN", "C0ALSOFINE"},
	)
	return connector.Collect(context.Background(), time.Time{})
}

// A bot's post is identified by its bot id, because it has no user. Recorded
// rather than dropped so the author slot is never empty on a message that has
// one — and captured only when its subtype is one cappy captures, which
// bot_message is not.
func TestAMessageWithNoUserFallsBackToTheBotID(t *testing.T) {
	t.Parallel()

	w := newWorkspace(t)
	w.history["C0V1"] = []string{
		`{"type":"message","ts":"1756728000.000100","bot_id":"B0INTEGRATION","text":"posted by an app with no subtype"}`,
	}

	sweep, err := connectorFor(w, "C0V1").Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	if len(sweep.Found) != 1 {
		t.Fatalf("Found %d messages, want 1", len(sweep.Found))
	}
	participants := sweep.Found[0].Association.Participants
	if len(participants) != 1 || participants[0].Handle != "B0INTEGRATION" {
		t.Errorf("Participants = %+v, want the bot id as the handle", participants)
	}
}

// A message with no ts cannot be named, so nothing could recognise a re-fetch of
// it. Storing it under a locator that does not resolve is worse than not
// storing it.
func TestAMessageWithNoTimestampIsNotCaptured(t *testing.T) {
	t.Parallel()

	w := newWorkspace(t)
	w.history["C0V1"] = []string{
		`{"type":"message","user":"U0HUGO","text":"no ts"}`,
		`{"type":"message","ts":"1756728000.000100","user":"U0HUGO","text":"has one"}`,
	}

	sweep, err := connectorFor(w, "C0V1").Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	if len(sweep.Found) != 1 {
		t.Errorf("Found %d messages, want only the one that can be named", len(sweep.Found))
	}
}
