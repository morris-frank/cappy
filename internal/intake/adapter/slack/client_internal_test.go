package slack

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
)

func TestNewClientDoesNotUseTheUnboundedDefaultClient(t *testing.T) {
	t.Parallel()

	// http.DefaultClient has no timeout of any kind, so a workspace that
	// accepted a connection and then never answered would hang a capture
	// forever. Every adapter that leaves the process carries httpx's policy
	// instead.
	if NewClient("token").httpClient == http.DefaultClient {
		t.Error("NewClient() uses http.DefaultClient; it must carry the httpx policy")
	}
}

func TestResolveTokenAcceptsSlacksOwnName(t *testing.T) {
	t.Setenv("CAPPY_SLACK_TOKEN", "")
	t.Setenv("SLACK_BOT_TOKEN", "xoxb-from-the-app")

	// Slack's own documentation, every SDK and every deployment guide call it
	// SLACK_BOT_TOKEN. An operator who has already exported it should not have
	// to learn a second name to run a capture.
	token, err := ResolveToken()
	if err != nil {
		t.Fatalf("ResolveToken() error = %v, want nil", err)
	}
	if token != "xoxb-from-the-app" {
		t.Errorf("ResolveToken() = %q, want the SLACK_BOT_TOKEN value", token)
	}
}

func TestResolveTokenPrefersCappysOwnName(t *testing.T) {
	t.Setenv("CAPPY_SLACK_TOKEN", "xoxb-marios")
	t.Setenv("SLACK_BOT_TOKEN", "xoxb-somebody-elses")

	// A host that already runs another Slack tool has a SLACK_BOT_TOKEN for it.
	// The specific name wins so cappy reads the workspace it was given rather
	// than whichever app got to the environment first.
	token, err := ResolveToken()
	if err != nil {
		t.Fatalf("ResolveToken() error = %v, want nil", err)
	}
	if token != "xoxb-marios" {
		t.Errorf("ResolveToken() = %q, want the CAPPY_SLACK_TOKEN value", token)
	}
}

// The failure this whole client is shaped around. Slack answers a refusal with
// HTTP 200 and `ok: false`, so a client that trusted the status would read
// "the bot is not in this channel" as "this channel is empty", capture nothing,
// and let the watermark move past it — a silent, permanent hole.
func TestARefusalArrivesWithHTTP200AndIsStillAFailure(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":false,"error":"not_in_channel"}`))
	}))
	defer server.Close()

	client := NewClient("token", WithBaseURL(server.URL))
	_, err := client.getPaged(context.Background(), server.URL+historyPath)
	if err == nil {
		t.Fatal("getPaged() error = nil, want a refusal")
	}

	code, ok := Code(err)
	if !ok || code != "not_in_channel" {
		t.Errorf("Code(err) = %q, %v; want not_in_channel, true", code, ok)
	}
}

// A rate limit is documented protocol, not an anomaly: these methods sit in a
// per-minute tier and a sweep of a dozen channels meets one routinely. It is
// waited out and the request is remade — by internal/platform/httpx, which owns
// every outbound retry cappy makes, and which honours Slack's stated wait. This
// asserts the adapter actually gets that behaviour rather than reimplementing
// it: the client is built with the shared policy, so a 429 followed by a 200 is
// one successful read.
func TestARateLimitIsWaitedOutByTheSharedRetryPolicy(t *testing.T) {
	t.Parallel()

	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"ok":false,"error":"ratelimited"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"messages":[{"ts":"1750000000.000100"}]}`))
	}))
	defer server.Close()

	// The retry budget in milliseconds rather than seconds, so the path is
	// exercised without the wall clock being spent on it.
	client := NewClient("token",
		WithBaseURL(server.URL),
		WithHTTPClient(httpx.New(httpx.WithRetry(3, time.Millisecond))),
	)

	messages, err := client.getPaged(context.Background(), server.URL+historyPath)
	if err != nil {
		t.Fatalf("getPaged() error = %v, want nil", err)
	}
	if len(messages) != 1 {
		t.Errorf("getPaged() returned %d messages, want 1", len(messages))
	}
	if calls != 2 {
		t.Errorf("made %d requests, want 2: the 429 and the retry", calls)
	}
}

// A 429 that outlives the shared budget is a failure, and it is named. The
// status alone reads as a transient blip; this one means the retries were
// already spent waiting, so the fix is fewer channels or a slower schedule
// rather than another attempt, and a caller must be able to tell that from the
// error rather than from its text.
func TestARateLimitThatOutlivesTheRetryBudgetIsReportedAsOne(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"ok":false,"error":"ratelimited"}`))
	}))
	defer server.Close()

	client := NewClient("token",
		WithBaseURL(server.URL),
		WithHTTPClient(httpx.New(httpx.WithRetry(2, time.Millisecond))),
	)

	_, err := client.getPaged(context.Background(), server.URL+historyPath)
	if err == nil {
		t.Fatal("getPaged() error = nil, want a rate-limit failure")
	}
	if code, ok := Code(err); !ok || code != "ratelimited" {
		t.Errorf("Code(err) = %q, %v; want ratelimited, true", code, ok)
	}
}

// Slack pages with an opaque cursor and ends by sending an empty one. Every
// page is read, and the cursor is applied to cappy's own URL rather than to any
// address the response chose.
func TestEveryPageIsRead(t *testing.T) {
	t.Parallel()

	var cursors []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cursors = append(cursors, r.URL.Query().Get("cursor"))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if r.URL.Query().Get("cursor") == "" {
			_, _ = w.Write([]byte(
				`{"ok":true,"messages":[{"ts":"1750000000.000100"}],` +
					`"response_metadata":{"next_cursor":"page-2"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"messages":[{"ts":"1750000001.000100"}]}`))
	}))
	defer server.Close()

	client := NewClient("token", WithBaseURL(server.URL))
	messages, err := client.getPaged(context.Background(), server.URL+historyPath)
	if err != nil {
		t.Fatalf("getPaged() error = %v, want nil", err)
	}
	if len(messages) != 2 {
		t.Errorf("getPaged() returned %d messages, want both pages", len(messages))
	}
	if len(cursors) != 2 || cursors[1] != "page-2" {
		t.Errorf("cursors asked for = %v, want the second page asked with page-2", cursors)
	}
}

// A cursor already handed out coming back is a cycle. Slack documents the end
// of a listing as an *empty* cursor, so unlike HubSpot's echoing last page there
// is no benign reading of a repeat, and a run that meets one stops rather than
// filling a disk deciding what to believe.
func TestARepeatedCursorAbortsRatherThanLooping(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(
			`{"ok":true,"messages":[{"ts":"1750000000.000100"}],` +
				`"response_metadata":{"next_cursor":"always-the-same"}}`))
	}))
	defer server.Close()

	client := NewClient("token", WithBaseURL(server.URL))
	if _, err := client.getPaged(context.Background(), server.URL+historyPath); err == nil {
		t.Fatal("getPaged() error = nil, want a refusal to follow a cycle")
	}
}

func TestATimestampSurvivesBeingReadAndWrittenBack(t *testing.T) {
	t.Parallel()

	// A ts is an identifier that happens to look like a time. Six decimals is
	// what Slack sends, and a value that changed by a microsecond would name a
	// message that does not exist — which is why parseTS splits on the dot
	// rather than going through a float64, whose 15-16 significant digits cannot
	// hold ten integer digits and six decimals.
	const ts = "1756728123.456789"

	at, ok := parseTS(ts)
	if !ok {
		t.Fatalf("parseTS(%q) reported failure", ts)
	}
	if got := formatTS(at); got != ts {
		t.Errorf("formatTS(parseTS(%q)) = %q, want the value unchanged", ts, got)
	}
}
