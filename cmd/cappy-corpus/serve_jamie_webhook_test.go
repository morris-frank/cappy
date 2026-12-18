package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs/gcstest"
)

const testJamieSecret = "jamie-signing-secret"

var testJamieNow = time.Unix(1_800_000_000, 0)

// signedByJamie is Jamie's recipe from its docs: HMAC-SHA256 of
// "<t>.<raw body>", hex, as t=<t>,v0=<hex>.
func signedByJamie(secret string, at time.Time, body string) string {
	t := fmt.Sprint(at.Unix())
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(t + "." + body))
	return "t=" + t + ",v0=" + hex.EncodeToString(mac.Sum(nil))
}

// fakeJamieCapture is the capture port as a count, each call held until
// released where release is set.
type fakeJamieCapture struct {
	mu      sync.Mutex
	calls   int
	entered chan struct{}
	release chan struct{}
}

func (f *fakeJamieCapture) capture(context.Context) error {
	f.mu.Lock()
	f.calls++
	f.mu.Unlock()
	if f.entered != nil {
		f.entered <- struct{}{}
	}
	if f.release != nil {
		<-f.release
	}
	return nil
}

func (f *fakeJamieCapture) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// testJamieWebhook is the webhook over a fake capture, hosted, at a fixed now.
func testJamieWebhook(t *testing.T, secret string, capture *fakeJamieCapture, logs io.Writer) *jamieWebhook {
	t.Helper()
	if logs == nil {
		logs = io.Discard
	}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	return &jamieWebhook{
		secret: []byte(secret),
		hosted: true,
		passes: newJamiePasses(t.Context(), capture.capture, logger),
		now:    func() time.Time { return testJamieNow },
		logger: logger,
	}
}

// readCounter is a body that counts whether anything read it.
type readCounter struct {
	io.Reader
	reads int
}

func (r *readCounter) Read(p []byte) (int, error) {
	r.reads++
	return r.Reader.Read(p)
}

func deliverJamie(t *testing.T, h http.Handler, event, signature string, body io.Reader) int {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://corpus"+jamieWebhookPath, body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("jamie-delivery", "7893456789012345678")
	if event != "" {
		req.Header.Set("jamie-event", event)
	}
	if signature != "" {
		req.Header.Set("x-jamie-signature", signature)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

const completedBody = `{"metadata":{"event":"meeting.completed","id":"7893456789012345678"},"data":{"transcript":"secret words"}}`

func TestAJamieWebhookWithNoSecretIs503(t *testing.T) {
	capture := &fakeJamieCapture{}
	h := testJamieWebhook(t, "", capture, nil)
	if got := deliverJamie(t, h, "meeting.completed", signedByJamie("", testJamieNow, completedBody), strings.NewReader(completedBody)); got != http.StatusServiceUnavailable {
		t.Errorf("a delivery with no secret configured = %d, want 503", got)
	}
	h.passes.wait()
	if capture.count() != 0 {
		t.Errorf("capture ran %d times, want none", capture.count())
	}
}

// On a data root directory a pass would publish to the vault, and
// publication is cappy's capture render; there is no webhook there.
func TestAJamieWebhookOffTheHostedDataRootIs503(t *testing.T) {
	capture := &fakeJamieCapture{}
	h := testJamieWebhook(t, testJamieSecret, capture, nil)
	h.hosted = false
	if got := deliverJamie(t, h, "meeting.completed", signedByJamie(testJamieSecret, testJamieNow, completedBody), strings.NewReader(completedBody)); got != http.StatusServiceUnavailable {
		t.Errorf("a delivery off the hosted data root = %d, want 503", got)
	}
	h.passes.wait()
	if capture.count() != 0 {
		t.Errorf("capture ran %d times, want none", capture.count())
	}
}

// A signature that cannot be right is refused before a byte of the body is
// read, and nothing starts.
func TestAnUnsignedJamieDeliveryIs401BeforeItsBodyIsRead(t *testing.T) {
	signed := signedByJamie(testJamieSecret, testJamieNow, completedBody)
	for name, header := range map[string]string{
		"missing":              "",
		"Jamie's API Key mode": "sk_" + "not-a-signature",
		"malformed":            "t=1800000000;v0=00",
		"no v0":                "t=1800000000",
		"t 301s old":           signedByJamie(testJamieSecret, testJamieNow.Add(-301*time.Second), completedBody),
		"t 301s ahead":         signedByJamie(testJamieSecret, testJamieNow.Add(301*time.Second), completedBody),
		"a truncated v0":       signed[:len(signed)-2],
		"v0 not hex":           "t=1800000000,v0=" + strings.Repeat("0", 63) + "g",
	} {
		capture := &fakeJamieCapture{}
		h := testJamieWebhook(t, testJamieSecret, capture, nil)
		body := &readCounter{Reader: strings.NewReader(completedBody)}
		if got := deliverJamie(t, h, "meeting.completed", header, body); got != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", name, got)
		}
		if body.reads != 0 {
			t.Errorf("%s: the body was read %d times before the signature was refused", name, body.reads)
		}
		h.passes.wait()
		if capture.count() != 0 {
			t.Errorf("%s: capture ran %d times, want none", name, capture.count())
		}
	}
}

func TestAWrongJamieSignatureIs401AndStartsNothing(t *testing.T) {
	for name, header := range map[string]string{
		"another secret":   signedByJamie("another-secret", testJamieNow, completedBody),
		"another body":     signedByJamie(testJamieSecret, testJamieNow, completedBody+" "),
		"the API key's":    signedByJamie("CAPPY_JAMIE_API_KEY's value", testJamieNow, completedBody),
		"another t signed": strings.Replace(signedByJamie(testJamieSecret, testJamieNow, completedBody), fmt.Sprint(testJamieNow.Unix()), fmt.Sprint(testJamieNow.Unix()+1), 1),
	} {
		capture := &fakeJamieCapture{}
		h := testJamieWebhook(t, testJamieSecret, capture, nil)
		if got := deliverJamie(t, h, "meeting.completed", header, strings.NewReader(completedBody)); got != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", name, got)
		}
		h.passes.wait()
		if capture.count() != 0 {
			t.Errorf("%s: capture ran %d times, want none", name, capture.count())
		}
	}
}

func TestAVerifiedJamieDeliveryOfAnotherEventIs204(t *testing.T) {
	capture := &fakeJamieCapture{}
	h := testJamieWebhook(t, testJamieSecret, capture, nil)
	body := `{"metadata":{"event":"meeting.started"}}`
	for _, event := range []string{"meeting.started", ""} {
		if got := deliverJamie(t, h, event, signedByJamie(testJamieSecret, testJamieNow, body), strings.NewReader(body)); got != http.StatusNoContent {
			t.Errorf("a verified %q = %d, want 204", event, got)
		}
	}
	h.passes.wait()
	if capture.count() != 0 {
		t.Errorf("capture ran %d times, want none", capture.count())
	}
}

// A verified meeting.completed starts one pass, and the log line is the
// delivery, the event and the status: nothing of the body.
func TestAVerifiedMeetingCompletedIs202AndStartsAPass(t *testing.T) {
	capture := &fakeJamieCapture{}
	var logs strings.Builder
	h := testJamieWebhook(t, testJamieSecret, capture, &logs)
	if got := deliverJamie(t, h, "meeting.completed", signedByJamie(testJamieSecret, testJamieNow, completedBody), strings.NewReader(completedBody)); got != http.StatusAccepted {
		t.Fatalf("a verified meeting.completed = %d, want 202", got)
	}
	h.passes.wait()
	if capture.count() != 1 {
		t.Errorf("capture ran %d times, want once", capture.count())
	}
	line := strings.TrimSpace(logs.String())
	for _, want := range []string{"jamie-delivery=7893456789012345678", "event=meeting.completed", "status=202"} {
		if !strings.Contains(line, want) {
			t.Errorf("log line %q holds no %s", line, want)
		}
	}
	if strings.Contains(line, "secret words") || strings.Contains(line, "transcript") || strings.Contains(line, "x-jamie-signature") {
		t.Errorf("log line %q holds something of the delivery beyond its headers", line)
	}
}

// Deliveries during a running pass queue one more, never more: Jamie's five
// attempts of one delivery cost at most one pass each.
func TestJamiePassesAreSingleFlightQueuingAtMostOne(t *testing.T) {
	capture := &fakeJamieCapture{entered: make(chan struct{}), release: make(chan struct{})}
	h := testJamieWebhook(t, testJamieSecret, capture, nil)
	deliver := func() {
		if got := deliverJamie(t, h, "meeting.completed", signedByJamie(testJamieSecret, testJamieNow, completedBody), strings.NewReader(completedBody)); got != http.StatusAccepted {
			t.Fatalf("a verified meeting.completed = %d, want 202", got)
		}
	}

	deliver()
	<-capture.entered
	for range 5 {
		deliver()
	}
	capture.release <- struct{}{}
	<-capture.entered
	capture.release <- struct{}{}
	h.passes.wait()
	if capture.count() != 2 {
		t.Errorf("six deliveries, five during a pass, ran %d passes; want 2", capture.count())
	}

	// Idle again, the next delivery starts a pass of its own.
	deliver()
	<-capture.entered
	capture.release <- struct{}{}
	h.passes.wait()
	if capture.count() != 3 {
		t.Errorf("a delivery after the passes ended ran %d in all; want 3", capture.count())
	}
}

// The route answers without an identity behind IAP: a delivery carrying no
// assertion reaches the webhook (503, no secret) and is not the identifier's
// 401, while every other route still is.
func TestServeBehindIAPAnswersTheJamieWebhookWithoutAnIdentity(t *testing.T) {
	seedTeam(t, "")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	t.Setenv("CAPPY_JAMIE_WEBHOOK_SECRET", "")
	t.Setenv("CAPPY_JAMIE_API_KEY", "reads-every-meeting")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})

	post := func(path string) int {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+path, strings.NewReader(completedBody))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("jamie-event", "meeting.completed")
		req.Header.Set("x-jamie-api-key", "reads-every-meeting")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if got := post(jamieWebhookPath); got != http.StatusServiceUnavailable {
		t.Errorf("POST %s with no secret = %d, want 503 from the webhook itself", jamieWebhookPath, got)
	}
	if got := post(uploadPath); got != http.StatusUnauthorized {
		t.Errorf("POST %s without an assertion = %d, want the identifier's 401", uploadPath, got)
	}
}

// The webhook's pass is capture pull jamie's: custody of meetings.get's bytes,
// assembly, the index, the watermark and a run record naming the webhook, and
// no note anywhere.
func TestTheJamieWebhookPassIsCapturePullJamiesWithoutPublishing(t *testing.T) {
	a := newJamieAccount(t)
	bucket := gcstest.NewBucket(t, "example-project")
	t.Setenv(envBucket, "example-project")
	t.Setenv(envGCSBaseURL, bucket.URL)
	t.Setenv(envGCSToken, "fixture-access-token")

	if err := webhookJamiePass(t.Context(), serveJamieClient(nil)); err != nil {
		t.Fatalf("the webhook's pass: %v", err)
	}
	if len(a.fetched) != 3 {
		t.Errorf("fetched %v, want the three listed meetings", a.fetched)
	}
	keys := bucket.Keys()
	for _, want := range []struct{ what, prefix, suffix string }{
		{"a meeting's bytes", "mario/intake/jamie/", ".json"},
		{"a canonical document", "mario/meetings/store/", ".meeting.json"},
		{"a run record", "mario/runs/", ".run.json"},
	} {
		if !anyKey(keys, want.prefix, want.suffix) {
			t.Errorf("the bucket holds no %s (%s…%s):\n%s", want.what, want.prefix, want.suffix, strings.Join(keys, "\n"))
		}
	}
	if _, ok := bucket.Object("mario/" + jamieWatermarkKey); !ok {
		t.Errorf("no watermark; the bucket holds:\n%s", strings.Join(keys, "\n"))
	}
	record, ok := bucket.Object(firstKey(t, keys, "mario/runs/", ".run.json"))
	if !ok || !strings.Contains(string(record), jamieWebhookInvocation) {
		t.Errorf("the run record = %s, want it to name %q", record, jamieWebhookInvocation)
	}
	for _, key := range keys {
		if strings.HasSuffix(key, ".md") {
			t.Errorf("the webhook's pass published %s", key)
		}
	}
	if entries, err := os.ReadDir(a.vault); err != nil || len(entries) > 0 {
		t.Errorf("the webhook's pass wrote %d files into the vault (%v)", len(entries), err)
	}
}
