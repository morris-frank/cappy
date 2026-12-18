package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/morris-frank/cappy/internal/gen/contract/consoleresult"
)

// The channels the fixture workspace holds, in the order the command is
// configured with them. `C0TRIALS` holds nothing capturable on purpose: a
// channel read and found empty is a fact the result has to be able to state.

// The acceptance test for `cappy-corpus messages`: a whole capture against a fixture
// workspace, with no credential of consequence and no network.
//
// It asserts what cappy ended up holding rather than the shape of the plumbing.
// Every unit test in internal/intake/adapter/slack can pass while the wiring
// between them is wrong; this is the one that cannot.
func TestMessagesEndToEndAgainstAFixtureWorkspace(t *testing.T) {
	env := newFixtureWorkspace(t)

	result := env.capture(t, exitOK, "--json")

	// Both channels are read, including the one that held nothing cappy
	// captures. A channel read and found empty and a channel never read are
	// different facts, and only the first is behind the watermark.
	if result.Channels != 2 {
		t.Errorf("Channels = %d, want 2", result.Channels)
	}
	// Five messages out of nine rows: three top-level in C0INTAKE across two
	// pages (one of which is a file share), plus the two thread replies. A
	// channel_join, a channel_topic and a bot_message are not messages a person
	// wrote, and one row carries no ts, so nothing could recognise a re-fetch of
	// it.
	if result.Messages != 5 {
		t.Errorf("Messages = %d, want 5", result.Messages)
	}
	if created := result.created(); created != 5 {
		t.Errorf("created = %d, want 5; outcomes = %v", created, result.Outcomes)
	}
	// The newest timestamp *seen*, which is the channel_topic notice in
	// C0TRIALS — a row cappy declined to capture. A watermark derived from the
	// captured messages instead would sit at 1756728400 and re-read C0TRIALS'
	// furniture on every run, forever.
	if result.Watermark != "2025-09-01T12:33:19Z" {
		t.Errorf("Watermark = %q, want the newest timestamp seen, captured or not", result.Watermark)
	}

	// One artifact and one sidecar per captured message, plus the one huddle
	// notes canvas this verb also captures — asserted on its own in
	// TestTheSlackVerbCapturesHuddleNotesToo.
	if stored := env.stored(t); len(stored) != 6 {
		t.Fatalf("stored %d artifacts, want the 5 messages and the notes canvas: %v", len(stored), stored)
	}
}

// The sweep keeps Slack's directory beside the captures as derived custody,
// and no name reaches a capture or its sidecar: they keep ids (slack.go).
func TestTheSweepKeepsTheDirectoryBesideTheCapturesAndOutOfThem(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.capture(t, exitOK, "--json")

	raw, err := os.ReadFile(filepath.Join(env.data, filepath.FromSlash(slackDirectoryKey)))
	if err != nil {
		t.Fatalf("read the directory snapshot: %v", err)
	}
	var snapshot slackDirectory
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatalf("decode the directory snapshot: %v", err)
	}
	if snapshot.Provenance.Claim != "derived" || snapshot.ReadAt.IsZero() {
		t.Errorf("provenance = %+v, readAt = %v; want derived, read at a time", snapshot.Provenance, snapshot.ReadAt)
	}
	if got := snapshot.Channel("C0INTAKE"); got != "#customer-intake (C0INTAKE)" {
		t.Errorf("Channel(C0INTAKE) = %q, want the second page's name", got)
	}
	if got, _ := snapshot.User("U0OTTO"); got != "Otto Example (U0OTTO)" {
		t.Errorf("User(U0OTTO) = %q, want the second page's name", got)
	}

	entries, err := os.ReadDir(filepath.Join(env.data, "intake", "slack"))
	if err != nil {
		t.Fatalf("read the store: %v", err)
	}
	for _, entry := range entries {
		body, err := os.ReadFile(filepath.Join(env.data, "intake", "slack", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"customer-intake", "Otto Example", "Tilly Example"} {
			if bytes.Contains(body, []byte(name)) {
				t.Errorf("%s carries the directory's %q; captures keep ids", entry.Name(), name)
			}
		}
	}
}

// What custody means here is the record as Slack answered with it, including the
// fields this adapter never reads. A capture exists so the corpus survives; a
// field dropped at capture is a field gone.
func TestTheCapturedBytesAreSlacksOwnJSON(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.capture(t, exitOK, "--json")

	stored := env.readStored(t, "1756728000.000100")

	var got map[string]any
	if err := json.Unmarshal(stored, &got); err != nil {
		t.Fatalf("stored bytes are not JSON: %v", err)
	}

	// Four things nothing in cappy reads. Each survives because the artifact is
	// the message object rather than a projection of the parts the sweep needed.
	for _, field := range []string{"blocks", "reactions", "team", "latest_reply"} {
		if _, ok := got[field]; !ok {
			t.Errorf("stored bytes carry no %s, so Slack's own record was reshaped", field)
		}
	}
}

// The two facts the custody path adds to what the sweep already knew: the source
// kind, whose producer this command is, and the locator that lets a later run
// recognise a re-fetch.
func TestTheSidecarRecordsWhichChannelAMessageCameFrom(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.capture(t, exitOK, "--json")

	sidecar := env.readSidecar(t, "1756728000.000100")

	if got := sidecar.Source.Kind; got != "slack" {
		t.Errorf("source.kind = %q, want slack", got)
	}
	// (channel, ts): a Slack ts is unique only within its channel, so a locator
	// of the ts alone would make two messages in two channels one artifact.
	if want := "slack/channels/C0INTAKE/messages/1756728000.000100"; sidecar.Source.Locator != want {
		t.Errorf("source.locator = %q, want %q", sidecar.Source.Locator, want)
	}
	if sidecar.RunID == "" {
		t.Error("runId is empty, so these bytes have no edge back to the run that fetched them")
	}
	// The channel id is the one thing about a Slack message that is *not* in its
	// bytes — conversations.history does not echo it — so the association is the
	// only place it can survive.
	if sidecar.Association.SeriesKey != "C0INTAKE" {
		t.Errorf("association.seriesKey = %q, want the channel id", sidecar.Association.SeriesKey)
	}
}

// A thread's replies are captured, and each is its own artifact keyed by its own
// ts. Replies do not appear in a channel's history, so a capture that read
// history alone would take the question and leave every answer behind — and the
// answers are where the metadata is.
func TestAThreadsRepliesReachCustodyToo(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.capture(t, exitOK, "--json")

	for _, ts := range []string{"1756728100.000200", "1756728200.000300"} {
		sidecar := env.readSidecar(t, ts)
		if want := "slack/channels/C0INTAKE/messages/" + ts; sidecar.Source.Locator != want {
			t.Errorf("reply %s stored under %q, want %q", ts, sidecar.Source.Locator, want)
		}
	}
}

// The immutability rule seen from the command: identical bytes are the same
// object, so a re-run over channels that have not changed is entirely
// "unchanged" and writes no second copy.
func TestASecondMessagesCaptureStoresNothingTwice(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.capture(t, exitOK, "--json")
	first := env.stored(t)

	// --full, so the second run reads the same window rather than the empty one
	// the watermark would give it. Re-reading is the only way this asserts
	// anything about what the store does with bytes it already holds.
	second := env.capture(t, exitOK, "--json", "--full")

	if got := second.Outcomes["unchanged"]; got != 5 {
		t.Errorf("unchanged = %d, want 5; outcomes = %v", got, second.Outcomes)
	}
	if got := second.created(); got != 0 {
		t.Errorf("created = %d on a re-run, want 0", got)
	}
	if after := env.stored(t); len(after) != len(first) {
		t.Errorf("store holds %d artifacts after a re-run, want the original %d", len(after), len(first))
	}
}

// An edited Slack message is captured beside the one held rather than failing
// the sweep, as a revised HubSpot message is.
func TestAnEditedSlackMessageIsCapturedBesideTheOneHeld(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.capture(t, exitOK, "--json")
	first := env.stored(t)

	env.fixtures = revisedFixtures(t, env.fixtures, "history.C0INTAKE.json", "24 bags", "25 bags")
	second := env.capture(t, exitOK, "--json", "--full")

	if got := second.Outcomes["captured-new"]; got != 1 {
		t.Errorf("captured-new = %d, want 1; outcomes = %v", got, second.Outcomes)
	}
	if after := env.stored(t); len(after) != len(first)+1 {
		t.Errorf("store holds %d artifacts, want the original %d and the edit beside them", len(after), len(first))
	}
}

// The zero-leeway rule where an operator meets it: the position written by one
// run is exactly what the next one asks from, as Slack's own exclusive `oldest`.
func TestTheNextMessagesCaptureReadsFromTheStoredWatermark(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.capture(t, exitOK, "--json")

	env.forget()
	env.capture(t, exitOK, "--json")

	asked := env.historyWindows()
	if len(asked) == 0 {
		t.Fatal("the second run made no history request")
	}
	// The stored watermark, written as RFC3339 and therefore read back
	// truncated to the second. Truncation moves the cutoff *earlier*, which
	// costs a re-fetch the store recognises rather than losing a message — the
	// only direction the error may be in.
	if got := asked[0]; got != "1756729999.000000" {
		t.Errorf("second run read from %q, want the stored watermark with no leeway", got)
	}
}

// Why --full exists: with no leeway, an incremental sweep can never reach a
// message older than the position it starts from. It is also the only way to
// pick up a reply posted into a thread older than the watermark, which
// conversations.history cannot surface at all.
func TestFullReachesBackPastTheMessagesWatermark(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.capture(t, exitOK, "--json")

	env.forget()
	env.capture(t, exitOK, "--json", "--full")

	asked := env.historyWindows()
	if len(asked) == 0 {
		t.Fatal("the second run made no history request")
	}
	// No bound at all, unlike HubSpot's, which refuses the epoch and needs one
	// second past it. Slack accepts an absent `oldest` as "from the beginning"
	// and its cursor walks the whole channel either way, so there is nothing to
	// substitute.
	if got := asked[0]; got != "" {
		t.Errorf("--full read from %q, want no window at all", got)
	}
}

// The abort rule at the level an operator sees it. Every channel is read against
// one shared watermark, so a watermark past a channel nobody could read is a
// permanent hole — and the capture that could not finish must leave the next one
// asking the same question.
func TestAFailedMessagesSweepLeavesTheWatermarkWhereItWas(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.refuse("C0TRIALS", "missing_scope")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "slack", "--json"}, &stdout, &stderr); code != exitCapabilityFailure {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitCapabilityFailure, stderr.String())
	}

	if _, err := os.Stat(filepath.Join(env.data, messagesWatermarkKey)); !os.IsNotExist(err) {
		t.Errorf("a failed capture wrote a watermark (stat err = %v)", err)
	}
}

// A missing credential is exit 4 and not exit 1. Cappy never got to try, so
// "check your configuration" is the true thing to say.
func TestMessagesWithoutATokenIsADependencyFailure(t *testing.T) {
	newFixtureWorkspace(t)
	// Both names the client accepts, because the conventional one answering
	// would make this test pass for the wrong reason.
	t.Setenv("CAPPY_SLACK_TOKEN", "")
	t.Setenv("SLACK_BOT_TOKEN", "")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "slack"}, &stdout, &stderr); code != exitDependencyUnavailable {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitDependencyUnavailable, stderr.String())
	}
}

// The governance rule, enforced rather than documented. The bot's invitations
// are the opt-in: a bot in no channel refuses to run rather than reporting an
// empty success indistinguishable from a quiet week, and it never asks for
// every channel it can see.
func TestMessagesRefusesToRunInNoChannel(t *testing.T) {
	w := newFixtureWorkspace(t)
	w.joinedNone = true

	var stdout, stderr bytes.Buffer
	code := execute([]string{"capture", "pull", "slack", "--json"}, &stdout, &stderr)
	if code == exitOK {
		t.Fatalf("execute() = %d; a capture in no channel must not succeed", code)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing: no capture happened", stdout.String())
	}
	for _, request := range w.requests {
		if strings.Contains(request, "conversations.list") {
			t.Errorf("request %s: the capture asked for every channel the bot can see", request)
		}
	}
}

// The listing asks for the bot's own unarchived public channels, the only ones
// its scopes can read.
func TestMessagesReadOnlyTheChannelsTheBotWasInvitedTo(t *testing.T) {
	w := newFixtureWorkspace(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "slack", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}
	var listing url.Values
	for _, request := range w.requests {
		if query, ok := strings.CutPrefix(request, "/api/users.conversations?"); ok {
			listing, _ = url.ParseQuery(query)
		}
	}
	if listing.Get("types") != "public_channel" || listing.Get("exclude_archived") != "true" {
		t.Errorf("listing = %v, want the bot's unarchived public channels", listing)
	}
}

// The store's own vocabulary is the flag's vocabulary, checked before anything
// is fetched.
func TestMessagesRejectsAnUnknownChangePolicy(t *testing.T) {
	newFixtureWorkspace(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "slack", "--on-changed", "overwrite"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
}

// fixtureWorkspace is a whole environment for one capture: a workspace that
// answers cappy's two request shapes from testdata/slack, a data root, and the
// environment a run reads.
//
// The fixtures are synthetic. They carry the field shapes a real
// conversations.history answer has — blocks, reactions, user_profile, thread
// bookkeeping, an empty last cursor — and none of a real customer channel's
// content, because a test fixture is checked into a repository and a customer
// conversation should not be.
type fixtureWorkspace struct {
	*httptest.Server
	t        *testing.T
	fixtures string
	data     string

	mu        sync.Mutex
	requests  []string
	refuseFor string
	refuseAs  string
	// downloadRefusals are the file ids that answer 302 to a sign-in page,
	// which is how Slack refuses a file a bot token may not read.
	downloadRefusals map[string]bool
	// joinedNone answers the bot's membership listing with no channel.
	joinedNone bool
}

func newFixtureWorkspace(t *testing.T) *fixtureWorkspace {
	t.Helper()

	// Resolved before the test chdirs away from the package directory.
	fixtures, err := filepath.Abs(filepath.Join("..", "..", "testdata", "slack"))
	if err != nil {
		t.Fatalf("resolve fixtures: %v", err)
	}

	w := &fixtureWorkspace{
		t:                t,
		fixtures:         fixtures,
		data:             t.TempDir(),
		downloadRefusals: map[string]bool{"F0TRANSCRIPT": true},
	}
	w.Server = httptest.NewServer(http.HandlerFunc(w.serve))
	t.Cleanup(w.Close)

	t.Setenv("CAPPY_SLACK_TOKEN", "xoxb-fixture-bot-token")
	t.Setenv(envSlackBaseURL, w.URL)
	t.Setenv("CAPPY_DATA_DIR", w.data)
	t.Setenv(envCloudRunJob, "mario-intake-sweep") // a named source is captured on the hosted job only
	// Last, because secrets.Resolve reads a .env from the working directory and
	// from $HOME, and a developer's own must not be able to answer this test.
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())

	return w
}

func (w *fixtureWorkspace) serve(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	w.requests = append(w.requests, r.URL.RequestURI())
	refuseFor, refuseAs := w.refuseFor, w.refuseAs
	w.mu.Unlock()

	if got := r.Header.Get("Authorization"); got != "Bearer xoxb-fixture-bot-token" {
		w.t.Errorf("Authorization = %q, want a bearer bot token", got)
	}

	query := r.URL.Query()
	channel := query.Get("channel")

	// The refusal Slack actually sends: HTTP 200 with ok:false. A fixture that
	// answered a status code instead would let a client that ignores the
	// envelope pass this test.
	// refuseFor != "" matters: a files.info request carries no channel, and an
	// unset refusal would otherwise match it and answer every file read with a
	// refusal carrying no error code.
	if refuseFor != "" && channel == refuseFor {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write([]byte(`{"ok":false,"error":"` + refuseAs + `"}`))
		return
	}

	switch r.URL.Path {
	case "/api/conversations.history":
		name := "history." + channel
		if query.Get("cursor") != "" {
			name += ".page-2"
		}
		// The window Slack applies, applied here too. Without it a watermark
		// test would pass against a server that never filtered anything.
		w.write(rw, name+".json", query.Get("oldest"))
	case "/api/conversations.replies":
		w.write(rw, "replies."+channel+"."+query.Get("ts")+".json", "")
	case "/api/users.conversations":
		if w.joinedNone {
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write([]byte(`{"ok":true,"channels":[]}`))
			return
		}
		w.write(rw, "users.conversations.json", "")
	case "/api/conversations.list", "/api/users.list":
		name := strings.TrimPrefix(r.URL.Path, "/api/")
		if query.Get("cursor") != "" {
			name += ".page-2"
		}
		w.write(rw, name+".json", "")
	case "/api/files.info":
		w.write(rw, "file."+query.Get("file")+".json", "")
	default:
		// The file host. A download is a path on files.slack.com rather than a
		// method name, so it is matched as one.
		if id, ok := strings.CutPrefix(r.URL.Path, "/files-pri/"); ok {
			w.serveDownload(rw, id)
			return
		}
		w.t.Errorf("unexpected request %s", r.URL.RequestURI())
		rw.WriteHeader(http.StatusNotFound)
	}
}

// serveDownload answers a file download, or the redirect Slack sends for a file
// this token may not have. The raw huddle transcript is refused by default,
// because that is what the real workspace does: every transcript measured
// answered a bot token with 302 to a browser login.
func (w *fixtureWorkspace) serveDownload(rw http.ResponseWriter, id string) {
	w.mu.Lock()
	refused := w.downloadRefusals[id]
	w.mu.Unlock()

	if refused {
		rw.Header().Set("Location", "https://example.slack.com/?redir=%2Ffiles-pri%2F"+id)
		rw.WriteHeader(http.StatusFound)
		_, _ = rw.Write([]byte(`<a href="...">Found</a>.`))
		return
	}

	for _, ext := range []string{".html", ".txt"} {
		body, err := os.ReadFile(filepath.Join(w.fixtures, "download."+id+ext))
		if err != nil {
			continue
		}
		rw.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = rw.Write(body)
		return
	}
	rw.WriteHeader(http.StatusNotFound)
}

// downloadsAsked reports the file ids whose bytes were fetched, in order.
func (w *fixtureWorkspace) downloadsAsked() []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	var asked []string
	for _, request := range w.requests {
		if id, ok := strings.CutPrefix(request, "/files-pri/"); ok {
			asked = append(asked, id)
		}
	}
	return asked
}

// write answers with a fixture, dropping the messages at or before oldest the
// way Slack's exclusive bound does. A fixture that does not exist is an empty
// channel, which is what Slack answers for a channel with nothing in the window.
func (w *fixtureWorkspace) write(rw http.ResponseWriter, name, oldest string) {
	body, err := os.ReadFile(filepath.Join(w.fixtures, name))
	if err != nil {
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"ok":true,"messages":[]}`))
		return
	}

	if oldest != "" {
		var page struct {
			OK               bool              `json:"ok"`
			Messages         []json.RawMessage `json:"messages"`
			ResponseMetadata struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			w.t.Fatalf("decode fixture %s: %v", name, err)
		}
		kept := make([]json.RawMessage, 0, len(page.Messages))
		for _, raw := range page.Messages {
			var record struct {
				TS string `json:"ts"`
			}
			if err := json.Unmarshal(raw, &record); err == nil && record.TS > oldest {
				kept = append(kept, raw)
			}
		}
		page.Messages = kept
		if body, err = json.Marshal(page); err != nil {
			w.t.Fatalf("re-encode fixture %s: %v", name, err)
		}
	}

	// A files.info fixture states an empty url_private, because the bytes live
	// on this server and its address is not known until it is listening.
	if id, ok := strings.CutPrefix(strings.TrimSuffix(name, ".json"), "file."); ok {
		body = bytes.Replace(body, []byte(`"url_private": ""`),
			[]byte(`"url_private": "`+w.URL+`/files-pri/`+id+`"`), 1)
	}

	rw.Header().Set("Content-Type", "application/json")
	_, _ = rw.Write(body)
}

// refuse makes one channel answer the way Slack does when the bot is not in it.
func (w *fixtureWorkspace) refuse(channel, code string) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.refuseFor, w.refuseAs = channel, code
}

// forget drops the recorded requests, so a test can assert what the *next* run
// asked without counting past the previous one's pages.
func (w *fixtureWorkspace) forget() {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.requests = nil
}

// historyWindows reports the `oldest` each history listing was asked for, in
// order.
func (w *fixtureWorkspace) historyWindows() []string {
	w.mu.Lock()
	defer w.mu.Unlock()

	var asked []string
	for _, request := range w.requests {
		parsed, err := url.ParseRequestURI(request)
		if err != nil {
			w.t.Errorf("unparseable recorded request %q: %v", request, err)
			continue
		}
		if parsed.Path != "/api/conversations.history" {
			continue
		}
		asked = append(asked, parsed.Query().Get("oldest"))
	}
	return asked
}

// capture runs one whole `cappy-corpus messages` and decodes its result.
func (w *fixtureWorkspace) capture(t *testing.T, wantCode int, args ...string) messagesResult {
	t.Helper()

	var stdout, stderr bytes.Buffer
	if code := execute(append([]string{"capture", "pull", "slack"}, args...), &stdout, &stderr); code != wantCode {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, wantCode, stderr.String())
	}

	// Decoded as a console result envelope, through the generated binding: the
	// capture's own counts travel inside it, and reading them this way means
	// every test above also checks that stdout is the shape
	// schemas/console-result.schema.json promises.
	var envelope consoleresult.ConsoleResult
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("decode the result envelope: %v; stdout = %s", err, stdout.String())
	}
	if envelope.Operation != "capture-pull-slack" {
		t.Errorf("operation = %q, want capture-pull-slack", envelope.Operation)
	}

	payload, err := json.Marshal(envelope.Data)
	if err != nil {
		t.Fatalf("re-encode the payload: %v", err)
	}
	var result messagesResult
	if err := json.Unmarshal(payload, &result); err != nil {
		t.Fatalf("decode the messages payload: %v; payload = %s", err, payload)
	}
	if result.SchemaVersion != messagesResultVersion {
		t.Errorf("payload schemaVersion = %d, want %d", result.SchemaVersion, messagesResultVersion)
	}
	return result
}

// stored lists the artifacts in cappy's custody, sidecars excluded.
func (w *fixtureWorkspace) stored(t *testing.T) []string {
	t.Helper()

	entries, err := os.ReadDir(filepath.Join(w.data, "intake", "slack"))
	if err != nil {
		t.Fatalf("read the store: %v", err)
	}

	var artifacts []string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".intake.json") {
			artifacts = append(artifacts, entry.Name())
		}
	}
	return artifacts
}

// readStored returns the bytes stored for the message with this timestamp.
func (w *fixtureWorkspace) readStored(t *testing.T, ts string) []byte {
	t.Helper()

	body, err := os.ReadFile(w.find(t, ts))
	if err != nil {
		t.Fatalf("read stored artifact: %v", err)
	}
	return body
}

func (w *fixtureWorkspace) readSidecar(t *testing.T, ts string) storedSidecar {
	t.Helper()

	body, err := os.ReadFile(w.find(t, ts) + ".intake.json")
	if err != nil {
		t.Fatalf("read sidecar: %v", err)
	}

	var sidecar storedSidecar
	if err := json.Unmarshal(body, &sidecar); err != nil {
		t.Fatalf("decode sidecar: %v", err)
	}
	return sidecar
}

// find is the path of the artifact stored for one message. The name is a
// projection of the locator and not an identity, so it is looked up by prefix
// rather than rebuilt here — rebuilding it would make this test agree with the
// store's naming by construction instead of checking anything.
//
// The prefix is the whole-seconds part of the ts, because the store's naming
// keeps the leading digits of the locator and drops the punctuation after them.
// That is exactly the coupling this lookup exists to avoid asserting, so it
// matches on the part every naming scheme would keep and no fixture shares.
func (w *fixtureWorkspace) find(t *testing.T, ts string) string {
	t.Helper()

	seconds, _, _ := strings.Cut(ts, ".")
	for _, name := range w.stored(t) {
		if strings.HasPrefix(name, seconds) {
			return filepath.Join(w.data, "intake", "slack", name)
		}
	}
	t.Fatalf("nothing stored for message %s: %v", ts, w.stored(t))
	return ""
}
