package hubspot_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/hubspot"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
)

// portal is a fixture-backed stand-in for one HubSpot conversations inbox. It
// answers the two request shapes cappy makes and records them, so a test can
// assert what cappy asked as well as what it concluded — the sweep's rules are
// about which requests are made and when they stop, and no returned value would
// reveal a breach of them.
type portal struct {
	*httptest.Server
	t *testing.T

	mu sync.Mutex
	// requests is every request line cappy sent, in order, path and query.
	requests []string
	// failMessagesFor is the thread whose message listing answers with
	// failStatus instead of a fixture.
	failMessagesFor string
	failStatus      int
}

func newPortal(t *testing.T) *portal {
	t.Helper()

	p := &portal{t: t}
	p.Server = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.Close)
	return p
}

func (p *portal) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.requests = append(p.requests, r.URL.RequestURI())
	failFor, failStatus := p.failMessagesFor, p.failStatus
	p.mu.Unlock()

	if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
		p.t.Errorf("Authorization = %q, want a bearer private app token", got)
	}

	path := strings.TrimPrefix(r.URL.Path, "/conversations/v3/conversations/")
	switch {
	case path == "threads":
		switch {
		case r.URL.Query().Get("archived") == "true":
			p.write(w, "threads.archived.json")
		case r.URL.Query().Get("after") != "":
			p.write(w, "threads."+r.URL.Query().Get("after")+".json")
		default:
			p.write(w, "threads.json")
		}
	case strings.HasSuffix(path, "/messages"):
		thread := strings.TrimSuffix(strings.TrimPrefix(path, "threads/"), "/messages")
		if thread == failFor {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(failStatus)
			_, _ = io.WriteString(w, `{"status":"error","message":"fixture failure","category":"RATE_LIMITS",`+
				`"correlationId":"e5f6a1c2-0000-4b1a-9a3d-0c1d2e3f4a5b"}`)
			return
		}
		p.write(w, "messages."+thread+".json")
	default:
		p.t.Errorf("unexpected request %s", r.URL.RequestURI())
		w.WriteHeader(http.StatusNotFound)
	}
}

func (p *portal) write(w http.ResponseWriter, name string) {
	p.t.Helper()

	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "hubspot", name))
	if err != nil {
		p.t.Errorf("read fixture %s: %v", name, err)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(data)
}

func (p *portal) sent() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.requests...)
}

// connector builds a Connector against the fake portal. The retry budget is
// milliseconds rather than the default quarter-second, so the tests that need
// retries to be exhausted do not spend a second each waiting for them.
func connector(t *testing.T, p *portal) *hubspot.Connector {
	t.Helper()

	return hubspot.New(hubspot.NewClient("test-token",
		hubspot.WithBaseURL(p.URL),
		hubspot.WithHTTPClient(httpx.New(httpx.WithRetry(3, time.Millisecond))),
	))
}

func TestCollectCapturesEveryMessageInEveryThread(t *testing.T) {
	t.Parallel()

	sweep, err := connector(t, newPortal(t)).Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	var locators []string
	for _, found := range sweep.Found {
		locators = append(locators, found.Locator)
	}
	want := []string{
		// Thread 176347007: the two MESSAGE rows, in the order the thread lists
		// them. Its COMMENT and WELCOME_MESSAGE rows are not here.
		"conversations/threads/176347007/messages/5810277613",
		"conversations/threads/176347007/messages/5810277615",
		// Thread 176347008: the row with no id is dropped, the other kept.
		"conversations/threads/176347008/messages/5810277620",
		// Thread 176347010 came from the second page of threads and holds only a
		// status change, so it contributes nothing.
		//
		// Thread 176347009 is archived and reached only by the second pass.
		"conversations/threads/176347009/messages/5810277630",
	}
	if strings.Join(locators, "\n") != strings.Join(want, "\n") {
		t.Errorf("captured locators:\n%s\nwant:\n%s", strings.Join(locators, "\n"), strings.Join(want, "\n"))
	}
}

// TestRowsThatAreNotMessagesAreSkipped is the second of the three rules this
// unit carries over verbatim from the n8n workflow it replaces.
//
// The rule is a skip on anything that is not MESSAGE rather than a filter
// against a list of known other types, and the fixtures test it that way: one
// thread carries a COMMENT and a WELCOME_MESSAGE, which HubSpot documents, and
// another carries a THREAD_STATUS_CHANGE, which it does not. A value nobody has
// seen before must not arrive as a captured artifact nothing can interpret.
func TestRowsThatAreNotMessagesAreSkipped(t *testing.T) {
	t.Parallel()

	sweep, err := connector(t, newPortal(t)).Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	for _, found := range sweep.Found {
		var record struct {
			Type string `json:"type"`
		}
		body := read(t, found)
		if err := json.Unmarshal(body, &record); err != nil {
			t.Fatalf("decode captured bytes for %s: %v", found.Locator, err)
		}
		if record.Type != "MESSAGE" {
			t.Errorf("%s was captured with type %q", found.Locator, record.Type)
		}
	}

	// The thread whose only row is an undocumented type contributes nothing at
	// all, rather than contributing an artifact with an empty body.
	for _, found := range sweep.Found {
		if found.ThreadID == "176347010" {
			t.Errorf("thread 176347010 holds only a status change, but yielded %s", found.Locator)
		}
	}
}

// TestExhaustedRetriesAbortRatherThanSkipAndContinue is the first of the three
// carried-over rules, and the one with teeth: a watermark advanced past a
// dropped item is a permanent hole, because nothing ever looks behind a
// watermark again.
//
// The Teams sweep reports one organizer of forty as failed and keeps the rest,
// which is right for an independent slice whose failure is visible in the run's
// summary. A thread is not independent — every thread is read against one
// watermark — so here the whole sweep stops.
func TestExhaustedRetriesAbortRatherThanSkipAndContinue(t *testing.T) {
	t.Parallel()

	p := newPortal(t)
	p.failMessagesFor, p.failStatus = "176347008", http.StatusTooManyRequests

	sweep, err := connector(t, p).Collect(context.Background(), time.Time{})
	if err == nil {
		t.Fatalf("Collect succeeded past a failing thread, and found %d messages", len(sweep.Found))
	}
	if apiErr, ok := errors.AsType[*hubspot.Error](err); !ok || apiErr.StatusCode != http.StatusTooManyRequests {
		t.Errorf("err = %v; want a HubSpot 429", err)
	}

	// Nothing partial comes back. A caller handed the messages of the threads
	// that did answer would have no way to tell that from a complete sweep, and
	// would move its watermark over the thread that did not.
	if len(sweep.Found) != 0 || !sweep.Watermark.IsZero() {
		t.Errorf("Collect returned %d messages and watermark %s; want an empty sweep",
			len(sweep.Found), sweep.Watermark)
	}

	// "Exhausted" is part of the rule: the abort follows the retry budget
	// rather than replacing it, so a 429 that would have cleared on the second
	// attempt does not stop a capture.
	var attempts int
	for _, request := range p.sent() {
		if strings.Contains(request, "/threads/176347008/messages") {
			attempts++
		}
	}
	if attempts != 3 {
		t.Errorf("the failing listing was attempted %d times, want the full budget of 3", attempts)
	}
}

// TestWatermarkHasZeroLeewayAndFullReadsFromTheBeginning is the third
// carried-over rule. Teams re-reads its last two days because a transcript
// appears after the meeting it belongs to; HubSpot stamps a thread when the
// message arrives, and this sweep aborts rather than skipping, so there is no
// gap for an overlap to cover.
func TestWatermarkHasZeroLeewayAndFullReadsFromTheBeginning(t *testing.T) {
	t.Parallel()

	watermark := time.Date(2026, 6, 14, 11, 20, 9, 0, time.UTC)

	if got := hubspot.CutoffFrom(watermark, false); !got.Equal(watermark) {
		t.Errorf("CutoffFrom(watermark, false) = %s, want the watermark itself with no leeway", got)
	}
	if got := hubspot.CutoffFrom(watermark, true); !got.IsZero() {
		t.Errorf("CutoffFrom(watermark, true) = %s, want the zero time: --full ignores the watermark", got)
	}

	// And the cutoff reaches the request. An incremental sweep asks for threads
	// after exactly the stored position. A full one asks with no bound at all,
	// because the live portal answers 400 VALIDATION_ERROR to the epoch — in
	// RFC3339 and in epoch milliseconds alike — and 400 again to a sort with no
	// companion filter. Absence is the only encoding of "from the beginning"
	// the service accepts, so it is what this asserts.
	for _, tc := range []struct {
		name string
		full bool
		want []string
		gone []string
	}{
		{
			name: "incremental",
			full: false,
			want: []string{"latestMessageTimestampAfter=2026-06-14T11%3A20%3A09Z", "sort=latestMessageTimestamp"},
		},
		{
			// Not the epoch: the live portal answers 400 VALIDATION_ERROR to
			// 1970-01-01T00:00:00Z and accepts one second later. And the filter
			// stays rather than being dropped, because dropping it means
			// dropping sort, and the unsorted cursor stops advancing after 200
			// of 2,788 threads.
			name: "full",
			full: true,
			want: []string{"latestMessageTimestampAfter=1970-01-01T00%3A00%3A01Z", "sort=latestMessageTimestamp"},
			gone: []string{"latestMessageTimestampAfter=1970-01-01T00%3A00%3A00Z"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			p := newPortal(t)
			if _, err := connector(t, p).Collect(context.Background(), hubspot.CutoffFrom(watermark, tc.full)); err != nil {
				t.Fatalf("Collect: %v", err)
			}
			for _, want := range tc.want {
				if !strings.Contains(p.sent()[0], want) {
					t.Errorf("first request was %s, want it to carry %s", p.sent()[0], want)
				}
			}
			for _, gone := range tc.gone {
				if strings.Contains(p.sent()[0], gone) {
					t.Errorf("first request was %s, want no %s: the portal rejects a zero lower bound", p.sent()[0], gone)
				}
			}
		})
	}
}

// TestSweepWatermarkIsThePositionActuallyReached covers the other half of the
// zero-leeway rule: with no overlap to fall back on, the position the caller
// stores has to be the newest thread this sweep actually read.
func TestSweepWatermarkIsThePositionActuallyReached(t *testing.T) {
	t.Parallel()

	sweep, err := connector(t, newPortal(t)).Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	// The archived thread's latest message, which is the newest timestamp in
	// the fixtures — and it is reached only because a thread that yielded
	// nothing still moves the position. Thread 176347010 yielded no message at
	// all, and an inbox whose newest threads are all system chatter must not be
	// re-read forever.
	want := time.Date(2026, 6, 20, 7, 15, 2, 750_000_000, time.UTC)
	if !sweep.Watermark.Equal(want) {
		t.Errorf("Watermark = %s, want %s", sweep.Watermark, want)
	}
}

// The count a capture reports as "threads read", and the reason it is not
// derivable from Found: two of these four threads yielded no capturable message,
// and a sweep that read a hundred empty threads read a hundred threads.
func TestSweepCountsEveryThreadItRead(t *testing.T) {
	t.Parallel()

	sweep, err := connector(t, newPortal(t)).Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	// Three from the live listing across its two pages, one more that only the
	// archived pass answers with, and the thread on both lists counted once.
	if sweep.Threads != 4 {
		t.Errorf("Threads = %d, want 4", sweep.Threads)
	}
}

func TestCollectRecordsWhatOnlyTheFetchCouldKnow(t *testing.T) {
	t.Parallel()

	sweep, err := connector(t, newPortal(t)).Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	found := locate(t, sweep, "conversations/threads/176347007/messages/5810277613")
	assoc := found.Association

	// The thread is the series, and nothing else. PairKey and OccurrenceKey are
	// the only keys that merge two captures automatically, and two
	// messages in one thread are two messages.
	if assoc.SeriesKey != "176347007" {
		t.Errorf("SeriesKey = %q, want the thread id", assoc.SeriesKey)
	}
	if assoc.PairKey != "" || assoc.OccurrenceKey != "" {
		t.Errorf("PairKey = %q and OccurrenceKey = %q; a conversation asserts neither",
			assoc.PairKey, assoc.OccurrenceKey)
	}

	// HubSpot states when the message was created, and that is the event rather
	// than a proxy for it, so it earns datetime precision.
	wantAt := time.Date(2026, 6, 11, 8, 59, 40, 112_000_000, time.UTC)
	if !assoc.OccurredAt.Equal(wantAt) {
		t.Errorf("OccurredAt = %s, want %s", assoc.OccurredAt, wantAt)
	}
	if assoc.OccurredAtSource != domain.DateSourceProvided ||
		assoc.OccurredAtPrecision != domain.DatePrecisionDateTime {
		t.Errorf("date evidence = %q/%q, want source-provided at datetime precision",
			assoc.OccurredAtSource, assoc.OccurredAtPrecision)
	}

	if assoc.Title != "Auswertung Bodenproben Block 3" {
		t.Errorf("Title = %q, want the email subject", assoc.Title)
	}
	// No SourceURL: the inbox deep link needs a portal id no payload read here
	// carries, and a guessed one resolves to somebody else's inbox.
	if assoc.SourceURL != "" {
		t.Errorf("SourceURL = %q, want none", assoc.SourceURL)
	}

	want := []domain.Participant{
		{DisplayName: "Anke Riedel", Handle: "a.riedel@example-agrar.de", Role: "sender"},
		{DisplayName: "Acme Support", Handle: "support@acme.example", Role: "recipient"},
	}
	if len(assoc.Participants) != len(want) {
		t.Fatalf("Participants = %+v, want %+v", assoc.Participants, want)
	}
	for i, participant := range assoc.Participants {
		if participant != want[i] {
			t.Errorf("Participants[%d] = %+v, want %+v", i, participant, want[i])
		}
	}

	// The whole capture is valid intake on its own terms: a connector that
	// recorded a date without its evidence would be rejected at the store.
	if _, err := domain.NewIntake("intake-1",
		domain.Source{Kind: "hubspot", Locator: found.Locator},
		time.Now().UTC(),
		domain.CapturedArtifact{
			Ref: artifact.Ref{Kind: found.Kind, Location: "somewhere", ContentHash: "sha256:0", MediaType: found.MediaType},
		},
		assoc,
	); err != nil {
		t.Errorf("the association does not make a valid Intake: %v", err)
	}
}

// TestAMessageWithNoDateCarriesNoDateEvidence is the pairing the domain
// enforces from the other side: a chat row HubSpot stamped nothing on must
// arrive with no source and no precision either, or building an Intake from it
// fails.
func TestAMessageWithNoDateCarriesNoDateEvidence(t *testing.T) {
	t.Parallel()

	sweep, err := connector(t, newPortal(t)).Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	assoc := locate(t, sweep, "conversations/threads/176347008/messages/5810277620").Association
	if !assoc.OccurredAt.IsZero() || assoc.OccurredAtSource != "" || assoc.OccurredAtPrecision != "" {
		t.Errorf("date evidence = %s/%q/%q, want all three empty",
			assoc.OccurredAt, assoc.OccurredAtSource, assoc.OccurredAtPrecision)
	}
	// The delivery identifier is the handle even where the actor has no name: a
	// phone number is who a human would say this was, and a HubSpot actor id
	// means nothing outside the portal that minted it.
	if len(assoc.Participants) != 1 || assoc.Participants[0].Handle != "+4915112345678" {
		t.Errorf("Participants = %+v, want the sender's phone number as its handle", assoc.Participants)
	}
}

// TestFetchHandsBackTheSourceBytesVerbatim is the custody rule: what is stored
// is what HubSpot said, not cappy's re-encoding of it. A field this package
// does not read — truncationStatus, attachments, direction — survives in the
// bytes, which is what makes a later projection possible without a re-fetch
// that January 2027 may make impossible.
func TestFetchHandsBackTheSourceBytesVerbatim(t *testing.T) {
	t.Parallel()

	sweep, err := connector(t, newPortal(t)).Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	found := locate(t, sweep, "conversations/threads/176347009/messages/5810277630")
	body := string(read(t, found))

	fixture, err := os.ReadFile(filepath.Join("..", "..", "..", "..",
		"testdata", "hubspot", "messages.176347009.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	if !strings.Contains(strings.Join(strings.Fields(string(fixture)), " "),
		strings.Join(strings.Fields(body), " ")) {
		t.Errorf("captured bytes are not the fixture's message object verbatim:\n%s", body)
	}
	for _, kept := range []string{
		`"truncationStatus": "TRUNCATED_TO_MOST_RECENT_REPLY"`,
		`"fileId": "88213004"`,
		`"direction": "INCOMING"`,
	} {
		if !strings.Contains(body, kept) {
			t.Errorf("captured bytes dropped %s", kept)
		}
	}
	if found.MediaType != "application/json" {
		t.Errorf("MediaType = %q, want application/json", found.MediaType)
	}
}

// TestFetchRefusesAnArtifactItDidNotCapture keeps custody honest: the bytes are
// unexported, so the only Discovered with any is one a sweep produced, and a
// hand-built one must not store zero bytes under a real locator.
func TestFetchRefusesAnArtifactItDidNotCapture(t *testing.T) {
	t.Parallel()

	_, err := connector(t, newPortal(t)).Fetch(context.Background(), hubspot.Discovered{
		Kind: hubspot.KindMessage, Locator: "conversations/threads/1/messages/2",
	})
	if err == nil {
		t.Fatal("Fetch invented a body for an artifact that was never fetched")
	}
}

// TestPagingFollowsTheCursorOnCappyOwnURL covers the transport rule this client
// keeps from msgraph: a cursor is applied to the request cappy built, and
// paging.next.link — an absolute URL of the response's choosing — is never
// followed, because a bearer token must not go to a host the answer named.
func TestPagingFollowsTheCursorOnCappyOwnURL(t *testing.T) {
	t.Parallel()

	p := newPortal(t)
	// An incremental cutoff rather than a full read, because the invariant here
	// is that a cursor is *added* to whatever query cappy built — which is only
	// visible when that query carries something to preserve.
	since := time.Date(2026, time.June, 14, 11, 20, 9, 0, time.UTC)
	if _, err := connector(t, p).Collect(context.Background(), since); err != nil {
		t.Fatalf("Collect: %v", err)
	}

	var paged string
	for _, request := range p.sent() {
		if strings.Contains(request, "after=page-2") {
			paged = request
		}
	}
	if paged == "" {
		t.Fatalf("the second page was never asked for; requests: %v", p.sent())
	}
	// The cursor is added to cappy's own query rather than replacing it, so the
	// second page is the same request as the first plus a position.
	for _, kept := range []string{"limit=100", "sort=latestMessageTimestamp", "latestMessageTimestampAfter="} {
		if !strings.Contains(paged, kept) {
			t.Errorf("paged request %s dropped %s", paged, kept)
		}
	}
}

// TestArchivedThreadsAreASecondPass states why the sweep asks twice: `archived`
// is a filter and not an inclusion, so a capture that ran only the default pass
// would look complete and leave every filed conversation behind.
func TestArchivedThreadsAreASecondPass(t *testing.T) {
	t.Parallel()

	p := newPortal(t)
	sweep, err := connector(t, p).Collect(context.Background(), time.Time{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}

	var archived int
	for _, request := range p.sent() {
		if strings.Contains(request, "archived=true") {
			archived++
		}
	}
	if archived == 0 {
		t.Errorf("no archived pass was made; requests: %v", p.sent())
	}

	// A thread on both lists is read once. The archived fixture repeats
	// 176347007 deliberately: a portal that answers both ways about one thread
	// must not cost two fetches of every message in it.
	var listings int
	for _, request := range p.sent() {
		if strings.Contains(request, "/threads/176347007/messages") {
			listings++
		}
	}
	if listings != 1 {
		t.Errorf("thread 176347007's messages were listed %d times, want once", listings)
	}
	if got := len(sweep.Found); got != 4 {
		t.Errorf("captured %d messages, want 4 with no duplicates", got)
	}
}

// TestAnErrorNamesTheThreadWithoutTheToken keeps a failure diagnosable without
// making it a leak: the path names the thread and HubSpot's own bounded error
// object is quoted, while the credential never is.
func TestAnErrorNamesTheThreadWithoutTheToken(t *testing.T) {
	t.Parallel()

	p := newPortal(t)
	p.failMessagesFor, p.failStatus = "176347007", http.StatusForbidden

	_, err := connector(t, p).Collect(context.Background(), time.Time{})
	if err == nil {
		t.Fatal("Collect succeeded against a 403")
	}

	message := err.Error()
	if strings.Contains(message, "test-token") {
		t.Errorf("the error quotes the access token: %s", message)
	}
	for _, want := range []string{"HTTP 403", "/threads/176347007/messages", "RATE_LIMITS", "correlationId"} {
		if !strings.Contains(message, want) {
			t.Errorf("error %q does not name %s", message, want)
		}
	}
}

func TestCollectStopsOnACancelledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := connector(t, newPortal(t)).Collect(ctx, time.Time{}); err == nil {
		t.Fatal("Collect ran to completion on a cancelled context")
	}
}

func locate(t *testing.T, sweep hubspot.Sweep, locator string) hubspot.Discovered {
	t.Helper()

	for _, found := range sweep.Found {
		if found.Locator == locator {
			return found
		}
	}
	t.Fatalf("%s is not in the sweep", locator)
	return hubspot.Discovered{}
}

func read(t *testing.T, found hubspot.Discovered) []byte {
	t.Helper()

	// A connector with no client: Fetch reads no network, because the bytes
	// were captured during discovery.
	body, err := hubspot.New(nil).Fetch(context.Background(), found)
	if err != nil {
		t.Fatalf("Fetch %s: %v", found.Locator, err)
	}
	defer func() { _ = body.Close() }()

	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read %s: %v", found.Locator, err)
	}
	return data
}

// TestASignedAttachmentURLIsNotPartOfTheMessage is the regression for a capture
// that could never run twice. HubSpot serves a file attachment as a CloudFront
// URL it re-signs on every read, so a message retained whole came back with a
// different Expires and Signature on each sweep and the artifact store — rightly
// — called that a changed artifact. Every message carrying a file then failed
// the default policy forever, and accumulated one content-addressed copy per run
// under --on-changed capture.
//
// The portal here re-signs exactly as HubSpot does, so the assertion is the one
// that matters operationally: two sweeps of an unchanged inbox produce the same
// bytes.
func TestASignedAttachmentURLIsNotPartOfTheMessage(t *testing.T) {
	t.Parallel()

	var signings int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/threads") && r.URL.Query().Get("archived") == "true":
			_, _ = io.WriteString(w, `{"results":[]}`)
		case strings.HasSuffix(r.URL.Path, "/threads"):
			_, _ = io.WriteString(w, `{"results":[{"id":"9001",`+
				`"latestMessageTimestamp":"2026-09-14T16:22:37.000Z"}]}`)
		default:
			n := atomic.AddInt64(&signings, 1)
			_, _ = fmt.Fprintf(w, `{"results":[{"id":"m-1","type":"MESSAGE",`+
				`"text":"Anbei die Schlagkartei.","attachments":[{"name":"attachment.ics",`+
				`"type":"FILE","url":"https://48570222.cdnp1.hubspotusercontent-na1.net`+
				`/hubfs/48570222/email-media/a49a9109/attachment.ics`+
				`?Expires=178948959%d&Signature=sig-%d&Key-Pair-Id=K2RQ"}]}]}`, n, n)
		}
	}))
	t.Cleanup(server.Close)

	c := hubspot.New(hubspot.NewClient("test-token", hubspot.WithBaseURL(server.URL)))
	sweep := func() []byte {
		t.Helper()

		s, err := c.Collect(context.Background(), time.Time{})
		if err != nil {
			t.Fatalf("Collect: %v", err)
		}
		return read(t, locate(t, s, "conversations/threads/9001/messages/m-1"))
	}

	first, second := sweep(), sweep()
	if atomic.LoadInt64(&signings) != 2 {
		t.Fatalf("the portal signed %d times, so the two sweeps did not both read it",
			atomic.LoadInt64(&signings))
	}
	if string(first) != string(second) {
		t.Errorf("two sweeps of an unchanged message captured different bytes:\n%s\n%s", first, second)
	}
	if strings.Contains(string(first), "Signature=") || strings.Contains(string(first), "Expires=") {
		t.Errorf("the captured message still carries HubSpot's signature:\n%s", first)
	}
	// The resource survives; only the credential on it does not.
	if !strings.Contains(string(first), `"url":"https://48570222.cdnp1.hubspotusercontent-na1.net`+
		`/hubfs/48570222/email-media/a49a9109/attachment.ics"`) {
		t.Errorf("the attachment's own URL did not survive unsigning:\n%s", first)
	}
	if !strings.Contains(string(first), `"name":"attachment.ics"`) {
		t.Errorf("unsigning rewrote more of the attachment than the URL:\n%s", first)
	}
}
