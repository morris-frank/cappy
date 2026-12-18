package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/morris-frank/cappy/internal/gen/contract/consoleresult"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs/gcstest"
	"github.com/morris-frank/cappy/internal/platform/runtime"
)

// The acceptance test for `cappy-corpus capture pull hubspot`: a whole capture against a
// fixture portal, with no credential of consequence and no network.
//
// It asserts what cappy ended up holding rather than the shape of the plumbing.
// Every unit test below it can pass while the wiring between them is wrong; this
// is the one that cannot.
func TestConversationsEndToEndAgainstAFixturePortal(t *testing.T) {
	env := newFixturePortal(t)

	result := env.capture(t, exitOK, "--json")

	// Four threads: two on the first page of the live listing, one on its
	// second, and one that only the archived pass answers with. The thread on
	// both lists is read once.
	if result.Threads != 4 {
		t.Errorf("Threads = %d, want 4", result.Threads)
	}
	// Four messages out of eight rows. A COMMENT, a WELCOME_MESSAGE and a
	// THREAD_STATUS_CHANGE are not messages between people, and one MESSAGE
	// carries no id, so nothing could recognise a re-fetch of it.
	if result.Messages != 4 {
		t.Errorf("Messages = %d, want 4", result.Messages)
	}
	if created := result.created(); created != 4 {
		t.Errorf("created = %d, want 4; outcomes = %v", created, result.Outcomes)
	}
	// The newest latestMessageTimestamp of every thread read, which is the
	// archived thread's — so a sweep that skipped the archived pass would leave
	// a visibly different position behind.
	if result.Watermark != "2026-06-20T07:15:02Z" {
		t.Errorf("Watermark = %q, want the newest thread's timestamp", result.Watermark)
	}

	// One artifact and one sidecar per captured message, and nothing else.
	stored := env.stored(t)
	if len(stored) != 4 {
		t.Fatalf("stored %d artifacts, want 4: %v", len(stored), stored)
	}
}

// TestTheCapturedBytesAreHubSpotsOwnJSON is the point of the whole unit: what
// custody means here is the record as HubSpot answered with it, including the
// fields this adapter never reads. The corpus stops being fetchable at the
// January 2027 renewal, so a field dropped now is a field gone for good.
func TestTheCapturedBytesAreHubSpotsOwnJSON(t *testing.T) {
	env := newFixturePortal(t)
	env.capture(t, exitOK, "--json")

	stored := env.readStored(t, "5810277630")

	var got map[string]any
	if err := json.Unmarshal(stored, &got); err != nil {
		t.Fatalf("stored bytes are not JSON: %v", err)
	}

	// Three fields nothing in cappy reads. Each survives because the artifact is
	// the message object rather than a projection of the parts the sweep needed.
	for field, want := range map[string]any{
		"truncationStatus": "TRUNCATED_TO_MOST_RECENT_REPLY",
		"direction":        "INCOMING",
		"channelAccountId": "148662",
	} {
		if got[field] != want {
			t.Errorf("stored %s = %v, want %v", field, got[field], want)
		}
	}
	if _, ok := got["attachments"]; !ok {
		t.Error("stored bytes carry no attachments, so an attachment reference was dropped")
	}
}

// TestTheSidecarRecordsWhereTheMessageCameFrom pins the two facts the custody
// path adds to what the sweep already knew: the source kind, whose producer this
// command is, and the locator that lets a later run recognise a re-fetch.
func TestTheSidecarRecordsWhereTheMessageCameFrom(t *testing.T) {
	env := newFixturePortal(t)
	env.capture(t, exitOK, "--json")

	sidecar := env.readSidecar(t, "5810277630")

	if got := sidecar.Source.Kind; got != "hubspot" {
		t.Errorf("source.kind = %q, want hubspot", got)
	}
	if want := "conversations/threads/176347009/messages/5810277630"; sidecar.Source.Locator != want {
		t.Errorf("source.locator = %q, want %q", sidecar.Source.Locator, want)
	}
	if sidecar.RunID == "" {
		t.Error("runId is empty, so these bytes have no edge back to the run that fetched them")
	}
	// What only the fetch could have known, carried through the store rather
	// than reconstructed from the bytes afterwards.
	if sidecar.Association.SeriesKey != "176347009" {
		t.Errorf("association.seriesKey = %q, want the thread id", sidecar.Association.SeriesKey)
	}
	if sidecar.Association.Title != "Bewirtschaftungshistorie" {
		t.Errorf("association.title = %q, want the email subject", sidecar.Association.Title)
	}
}

// TestASecondCaptureStoresNothingTwice is the immutability rule seen from the
// command: identical bytes are the same object, so a re-run over an inbox that
// has not changed is entirely "unchanged" and writes no second copy.
func TestASecondCaptureStoresNothingTwice(t *testing.T) {
	env := newFixturePortal(t)
	env.capture(t, exitOK, "--json")
	first := env.stored(t)

	// --full, so the second run reads the same window rather than the empty one
	// the watermark would give it. Re-reading is the only way this asserts
	// anything about what the store does with bytes it already holds.
	second := env.capture(t, exitOK, "--json", "--full")

	if got := second.Outcomes["unchanged"]; got != 4 {
		t.Errorf("unchanged = %d, want 4; outcomes = %v", got, second.Outcomes)
	}
	if got := second.created(); got != 0 {
		t.Errorf("created = %d on a re-run, want 0", got)
	}
	if after := env.stored(t); len(after) != len(first) {
		t.Errorf("store holds %d artifacts after a re-run, want the original %d", len(after), len(first))
	}
}

// TestARevisedMessageIsCapturedBesideTheOneHeld is the default for a source
// that revises what it already sent: HubSpot rewrote createdBy on a real
// message after a contact merge, and failing the sweep closed on it stopped
// every capture behind it (operator decision of 2026-09-25).
func TestARevisedMessageIsCapturedBesideTheOneHeld(t *testing.T) {
	env := newFixturePortal(t)
	env.capture(t, exitOK, "--json")
	first := env.stored(t)

	env.fixtures = revisedFixtures(t, env.fixtures, "messages.176347007.json", `"createdBy": "V-1401"`, `"createdBy": "V-9999"`)
	second := env.capture(t, exitOK, "--json", "--full")

	if got := second.Outcomes["captured-new"]; got != 1 {
		t.Errorf("captured-new = %d, want 1; outcomes = %v", got, second.Outcomes)
	}
	if after := env.stored(t); len(after) != len(first)+1 {
		t.Errorf("store holds %d artifacts, want the original %d and the revision beside them", len(after), len(first))
	}
}

// revisedFixtures copies a fixture directory and rewrites one file in the copy,
// which is how a source that revised a message it already sent is staged.
func revisedFixtures(t *testing.T, dir, name, old, revised string) string {
	t.Helper()

	copied := t.TempDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read fixtures: %v", err)
	}
	for _, entry := range entries {
		body, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatalf("read fixture %s: %v", entry.Name(), err)
		}
		if entry.Name() == name {
			if !bytes.Contains(body, []byte(old)) {
				t.Fatalf("fixture %s holds no %s", name, old)
			}
			body = bytes.Replace(body, []byte(old), []byte(revised), 1)
		}
		if err := os.WriteFile(filepath.Join(copied, entry.Name()), body, 0o600); err != nil {
			t.Fatalf("write fixture %s: %v", entry.Name(), err)
		}
	}
	return copied
}

// TestTheNextCaptureReadsFromTheStoredWatermark pins the zero-leeway rule where
// an operator meets it: the position written by one run is exactly what the next
// one asks from, with no overlap subtracted.
func TestTheNextCaptureReadsFromTheStoredWatermark(t *testing.T) {
	env := newFixturePortal(t)
	env.capture(t, exitOK, "--json")

	env.forget()
	env.capture(t, exitOK, "--json")

	asked := env.threadRequests()
	if len(asked) == 0 {
		t.Fatal("the second run made no thread request")
	}
	if got := asked[0]; got != "2026-06-20T07:15:02Z" {
		t.Errorf("second run read from %q, want the stored watermark with no leeway", got)
	}
}

// TestFullReachesBackPastTheWatermark is why --full exists: with no leeway, an
// incremental sweep can never reach a thread older than the position it starts
// from, so the first run to write a watermark would otherwise put the backlog
// permanently out of reach.
func TestFullReachesBackPastTheWatermark(t *testing.T) {
	env := newFixturePortal(t)
	env.capture(t, exitOK, "--json")

	env.forget()
	env.capture(t, exitOK, "--json", "--full")

	asked := env.threadRequests()
	if len(asked) == 0 {
		t.Fatal("the second run made no thread request")
	}
	// One second past the epoch, not the epoch itself: the live portal answers
	// 400 VALIDATION_ERROR to latestMessageTimestampAfter=1970-01-01T00:00:00Z
	// and accepts one second later. Measured against the real service on the
	// first sweep, and the smallest bound it will take is what "from the
	// beginning" has to mean.
	if got := asked[0]; got != "1970-01-01T00:00:01Z" {
		t.Errorf("--full read from %q, want the smallest instant the portal accepts", got)
	}
}

// TestAFailedSweepLeavesTheWatermarkWhereItWas is the abort rule at the level an
// operator sees it. A watermark past a dropped message is a permanent hole, so a
// capture that could not finish must leave the next one asking the same
// question.
func TestAFailedSweepLeavesTheWatermarkWhereItWas(t *testing.T) {
	env := newFixturePortal(t)
	env.failMessagesFor("176347008", http.StatusInternalServerError)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "hubspot", "--json"}, &stdout, &stderr); code != exitCapabilityFailure {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitCapabilityFailure, stderr.String())
	}

	if _, err := os.Stat(filepath.Join(env.data, conversationsWatermarkKey)); !os.IsNotExist(err) {
		t.Errorf("a failed capture wrote a watermark (stat err = %v)", err)
	}
}

// TestConversationsWithoutATokenIsADependencyFailure: a missing credential is
// exit 4 and not exit 1. Cappy never got to try, so "check your configuration"
// is the true thing to say.
func TestConversationsWithoutATokenIsADependencyFailure(t *testing.T) {
	newFixturePortal(t)
	// Both names the client accepts, because the estate's generic one answering
	// would make this test pass for the wrong reason.
	t.Setenv("CAPPY_HUBSPOT_TOKEN", "")
	t.Setenv("HUBSPOT_ACCESS_TOKEN", "")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "hubspot"}, &stdout, &stderr); code != exitDependencyUnavailable {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitDependencyUnavailable, stderr.String())
	}
}

// TestConversationsRejectsAnUnknownChangePolicy: the store's own vocabulary is
// the flag's vocabulary, checked before anything is fetched.
// The hosted job's HubSpot pull keeps what it reads in hosted custody: the
// bucket, the watermark and the run record, and nothing under the data root.
func TestConversationsKeepsCustodyInTheHostedBucketAndNothingLocally(t *testing.T) {
	p := newFixturePortal(t)
	p.capture(t, exitOK, "--json")

	if len(p.stored(t)) == 0 {
		t.Fatal("the hosted bucket holds no HubSpot capture")
	}
	for _, prefix := range []string{"watermarks/hubspot-conversations.watermark", "runs/"} {
		if keys, err := p.hosted.List(t.Context(), prefix); err != nil || len(keys) == 0 {
			t.Errorf("hosted %s = %v, %v, want it held", prefix, keys, err)
		}
	}
	if entries, _ := os.ReadDir(p.data); len(entries) != 0 {
		t.Errorf("the data root holds %v, want nothing", entries)
	}
}

// Off the hosted job HubSpot is refused like every tenant source: exit 2,
// nothing read, nothing held.
func TestConversationsOffTheHostedJobIsRefused(t *testing.T) {
	p := newFixturePortal(t)
	t.Setenv(envCloudRunJob, "")
	t.Setenv(runtime.EnvProfile, "workstation")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "hubspot"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
	if len(p.requests) != 0 {
		t.Errorf("read the portal %v, want nothing read", p.requests)
	}
	if entries, _ := os.ReadDir(filepath.Join(p.data, "intake")); len(entries) != 0 {
		t.Errorf("the data root holds %v, want nothing", entries)
	}
}

// The sweep holds a hubspot row, which a job with no token did not consult.
func TestASweepWithNoHubSpotTokenSkipsIt(t *testing.T) {
	p := newFixturePortal(t)
	t.Setenv("CAPPY_HUBSPOT_TOKEN", "")
	t.Setenv("HUBSPOT_ACCESS_TOKEN", "")
	for _, src := range sweepSources() {
		if src.verb != "hubspot" {
			continue
		}
		var stdout, stderr bytes.Buffer
		if _, err := src.run(t.Context(), newRootCmd(), &stdout, &stderr); !errors.Is(err, errNotConsulted) {
			t.Fatalf("no token = %v, want hubspot not consulted", err)
		}
		if len(p.requests) != 0 {
			t.Errorf("read the portal %v, want nothing read", p.requests)
		}
		return
	}
	t.Fatal("the sweep has no hubspot source")
}

func TestConversationsRejectsAnUnknownChangePolicy(t *testing.T) {
	newFixturePortal(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "hubspot", "--on-changed", "overwrite"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
}

// fixturePortal is a whole environment for one capture: a portal that answers
// cappy's two request shapes from internal/intake/adapter/hubspot's fixtures, a
// workstation data root whose config.toml names the hosted bucket, that bucket,
// and the environment a run reads.
type fixturePortal struct {
	*httptest.Server
	t        *testing.T
	fixtures string
	data     string
	hosted   objectstore.Store

	mu       sync.Mutex
	requests []string
	failFor  string
	failWith int
}

func newFixturePortal(t *testing.T) *fixturePortal {
	t.Helper()

	// Resolved before the test chdirs away from the package directory.
	fixtures, err := filepath.Abs(filepath.Join("..", "..", "testdata", "hubspot"))
	if err != nil {
		t.Fatalf("resolve fixtures: %v", err)
	}

	p := &fixturePortal{t: t, fixtures: fixtures, data: t.TempDir()}
	p.Server = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.Close)

	t.Setenv("CAPPY_HUBSPOT_TOKEN", "fixture-private-app-token")
	t.Setenv(envHubSpotBaseURL, p.URL)
	t.Setenv("CAPPY_DATA_DIR", p.data)
	bucket := gcstest.NewBucket(t, "example-corpus")
	t.Setenv(envCloudRunJob, "mario-intake-sweep") // HubSpot is captured on the hosted job only
	t.Setenv(envBucket, "example-corpus")
	t.Setenv(runtime.EnvProfile, "")
	t.Setenv(envGCSBaseURL, bucket.URL)
	t.Setenv(envGCSToken, "fixture-access-token")
	p.hosted = prefixedBucketStore("example-corpus", runtime.DefaultPrefix)
	// Last, because secrets.Resolve reads a .env from the working directory and
	// from $HOME, and a developer's own must not be able to answer this test.
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())

	return p
}

func (p *fixturePortal) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.requests = append(p.requests, r.URL.RequestURI())
	failFor, failWith := p.failFor, p.failWith
	p.mu.Unlock()

	if got := r.Header.Get("Authorization"); got != "Bearer fixture-private-app-token" {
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
			w.WriteHeader(failWith)
			_, _ = w.Write([]byte(`{"status":"error","message":"fixture failure","category":"RATE_LIMITS"}`))
			return
		}
		p.write(w, "messages."+thread+".json")
	default:
		p.t.Errorf("unexpected request %s", r.URL.RequestURI())
		w.WriteHeader(http.StatusNotFound)
	}
}

func (p *fixturePortal) write(w http.ResponseWriter, name string) {
	body, err := os.ReadFile(filepath.Join(p.fixtures, name))
	if err != nil {
		p.t.Errorf("read fixture %s: %v", name, err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func (p *fixturePortal) failMessagesFor(thread string, status int) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.failFor, p.failWith = thread, status
}

// forget drops the recorded requests, so a test can assert what the *next* run
// asked without counting past the previous one's pages.
func (p *fixturePortal) forget() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.requests = nil
}

// threadRequests reports the cutoff each thread listing was asked for, in order.
func (p *fixturePortal) threadRequests() []string {
	p.mu.Lock()
	defer p.mu.Unlock()

	var asked []string
	for _, request := range p.requests {
		parsed, err := url.ParseRequestURI(request)
		if err != nil {
			p.t.Errorf("unparseable recorded request %q: %v", request, err)
			continue
		}
		if parsed.Path != "/conversations/v3/conversations/threads" {
			continue
		}
		asked = append(asked, parsed.Query().Get("latestMessageTimestampAfter"))
	}
	return asked
}

// capture runs one whole `cappy-corpus capture pull hubspot` and decodes its result.
func (p *fixturePortal) capture(t *testing.T, wantCode int, args ...string) conversationsResult {
	t.Helper()

	var stdout, stderr bytes.Buffer
	if code := execute(append([]string{"capture", "pull", "hubspot"}, args...), &stdout, &stderr); code != wantCode {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, wantCode, stderr.String())
	}

	// Decoded as a console result envelope, through the generated binding: the
	// capture's own counts travel inside it, and reading them this way means
	// every test below also checks that stdout is the shape
	// schemas/console-result.schema.json promises.
	var envelope consoleresult.ConsoleResult
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("decode the result envelope: %v; stdout = %s", err, stdout.String())
	}
	if envelope.Operation != "capture-pull-hubspot" {
		t.Errorf("operation = %q, want capture-pull-hubspot", envelope.Operation)
	}

	payload, err := json.Marshal(envelope.Data)
	if err != nil {
		t.Fatalf("re-encode the payload: %v", err)
	}
	var result conversationsResult
	if err := json.Unmarshal(payload, &result); err != nil {
		t.Fatalf("decode the conversations payload: %v; payload = %s", err, payload)
	}
	if result.SchemaVersion != conversationsResultVersion {
		t.Errorf("payload schemaVersion = %d, want %d", result.SchemaVersion, conversationsResultVersion)
	}
	return result
}

// stored lists the artifacts in cappy's custody, sidecars excluded.
func (p *fixturePortal) stored(t *testing.T) []string {
	t.Helper()

	const dir = "intake/hubspot/"
	objects, err := p.hosted.List(t.Context(), dir)
	if err != nil {
		t.Fatalf("read the store: %v", err)
	}

	var artifacts []string
	for _, name := range objects {
		if !strings.HasSuffix(name, ".intake.json") {
			artifacts = append(artifacts, strings.TrimPrefix(name, dir))
		}
	}
	return artifacts
}

// readStored returns the bytes stored for the message whose id is in the name.
func (p *fixturePortal) readStored(t *testing.T, messageID string) []byte {
	t.Helper()

	return p.read(t, p.find(t, messageID))
}

func (p *fixturePortal) readSidecar(t *testing.T, messageID string) storedSidecar {
	t.Helper()

	body := p.read(t, p.find(t, messageID)+".intake.json")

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
func (p *fixturePortal) find(t *testing.T, messageID string) string {
	t.Helper()

	for _, name := range p.stored(t) {
		if strings.HasPrefix(name, messageID) {
			return "intake/hubspot/" + name
		}
	}
	t.Fatalf("nothing stored for message %s: %v", messageID, p.stored(t))
	return ""
}

// read is one object's bytes in the hosted bucket.
func (p *fixturePortal) read(t *testing.T, key string) []byte {
	t.Helper()
	object, err := p.hosted.Get(t.Context(), key)
	if err != nil {
		t.Fatalf("read %s: %v", key, err)
	}
	return object.Data
}

// writeFetchBucket names bucket as config.toml's [fetch] bucket in data.
func writeFetchBucket(t *testing.T, data, bucket string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(data, "config.toml"), []byte("[fetch]\nbucket = \""+bucket+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// storedSidecar is the part of the intake sidecar these tests read. Deliberately
// not the generated type: what is asserted here is the JSON an operator or a
// later reader finds on disk, and decoding through the same generated struct the
// writer used would hide a field that stopped being written.
type storedSidecar struct {
	RunID  string `json:"runId"`
	Source struct {
		Kind    string `json:"kind"`
		Locator string `json:"locator"`
	} `json:"source"`
	Association struct {
		SeriesKey string `json:"seriesKey"`
		Title     string `json:"title"`
	} `json:"association"`
}
