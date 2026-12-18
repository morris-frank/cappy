package httpx_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
)

func TestGetIsRetriedOnATransientStatus(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	resp, err := get(t, srv.URL, httpx.New(httpx.WithRetry(3, time.Millisecond)))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want 200", resp.StatusCode)
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("server saw %d calls, want 3", got)
	}
}

func TestPostIsNeverRetried(t *testing.T) {
	// The rule that keeps cappy from paying twice for one synthesis, uploading
	// a file twice, or creating two transcription jobs.
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	client := httpx.New(httpx.WithRetry(3, time.Millisecond))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if got := calls.Load(); got != 1 {
		t.Errorf("server saw %d calls; a POST must never be replayed", got)
	}
}

func TestClientErrorsAreNotRetried(t *testing.T) {
	// A 404 or a 401 will fail identically on replay; retrying only wastes the
	// user's time and the provider's rate limit.
	for _, status := range []int{http.StatusUnauthorized, http.StatusNotFound, http.StatusBadRequest} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(status)
		}))

		resp, err := get(t, srv.URL, httpx.New(httpx.WithRetry(3, time.Millisecond)))
		if err != nil {
			t.Fatalf("status %d: get: %v", status, err)
		}
		_ = resp.Body.Close()
		srv.Close()

		if got := calls.Load(); got != 1 {
			t.Errorf("status %d: server saw %d calls, want 1", status, got)
		}
	}
}

func TestRetriesAreBounded(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	resp, err := get(t, srv.URL, httpx.New(httpx.WithRetry(3, time.Millisecond)))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusInternalServerError {
		t.Errorf("status = %d; the last response must be returned, not swallowed", resp.StatusCode)
	}
	if got := calls.Load(); got != 3 {
		t.Errorf("server saw %d calls, want exactly 3", got)
	}
}

func TestRetryAfterOverridesBackoff(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	start := time.Now()
	resp, err := get(t, srv.URL, httpx.New(httpx.WithRetry(2, time.Millisecond)))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// The configured backoff is 1ms; honouring Retry-After means waiting ~1s.
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Errorf("waited %v; Retry-After: 1 should have held the retry for about a second", elapsed)
	}
}

func TestAnInterruptDuringBackoffReturnsImmediately(t *testing.T) {
	// This is what makes Ctrl-C during a poll loop exit 130
	// instead of waiting out the backoff.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(t.Context())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}

	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	resp, err := httpx.New(httpx.WithRetry(3, time.Second)).Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}

	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("took %v; the backoff did not observe cancellation", elapsed)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v; errors.Is(err, context.Canceled) must hold so the CLI can map it to exit 130", err)
	}
}

func TestRetryCanBeDisabled(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	resp, err := get(t, srv.URL, httpx.New(httpx.WithRetry(1, time.Millisecond)))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if got := calls.Load(); got != 1 {
		t.Errorf("server saw %d calls, want 1", got)
	}
}

func TestWithTimeoutBoundsTheWholeExchange(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(5 * time.Second):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	client := httpx.New(httpx.WithTimeout(100*time.Millisecond), httpx.WithRetry(1, time.Millisecond))
	start := time.Now()
	resp, err := get(t, srv.URL, client)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("took %v; WithTimeout did not bound the exchange", elapsed)
	}
}

func get(t *testing.T, url string, client *http.Client) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	return client.Do(req)
}

// TestAStalledAttemptLeavesBudgetForTheNextOne is the regression for a retry
// policy that was configured for three attempts and took one.
//
// The intake clients all bound a call at one minute against a transport that
// waits one minute for a response header, so a connection that stalled spent
// the entire budget on attempt one and the context was already expired when the
// backoff was reached. The observed error blamed the backoff —
// "backoff interrupted: context deadline exceeded" — which named the symptom
// and hid that two attempts had silently not happened.
func TestAStalledAttemptLeavesBudgetForTheNextOne(t *testing.T) {
	t.Parallel()

	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			// The stall: headers never sent, exactly as a half-dead connection
			// behaves, until the attempt's own deadline cuts it off.
			<-r.Context().Done()
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := httpx.New(httpx.WithRetry(3, time.Millisecond)).Do(req)
	if err != nil {
		t.Fatalf("a stalled first attempt consumed the whole budget: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("StatusCode = %d, want 200", resp.StatusCode)
	}
	if got := attempts.Load(); got != 2 {
		t.Errorf("the server saw %d attempts, want 2", got)
	}
}

// TestAnAttemptsSliceDoesNotCutShortTheBodyItReturned is the regression for a
// recording fetch failing as "gcs: read …: context deadline exceeded": the gcs
// store's ten-minute client bound was split three ways, and the first
// attempt's three minutes then bounded reading a body that had already
// started arriving. The slice exists to cut a stall short, which is a wait for
// headers; once they are in, only the caller's own deadline bounds the read.
func TestAnAttemptsSliceDoesNotCutShortTheBodyItReturned(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		// Longer than a third of the budget, well inside all of it.
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte("bytes"))
	}))
	defer srv.Close()

	client := httpx.New(httpx.WithTimeout(600*time.Millisecond), httpx.WithRetry(3, time.Millisecond))
	resp, err := get(t, srv.URL, client)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("the body was cut off by the first attempt's slice: %v", err)
	}
	if string(data) != "bytes" {
		t.Errorf("body = %q, want %q", data, "bytes")
	}
}

// TestARequestWithNoDeadlineIsNotGivenOne keeps the division from inventing a
// bound. An adapter that deliberately sets no deadline — a large object read —
// must not acquire one because it was retried.
func TestARequestWithNoDeadlineIsNotGivenOne(t *testing.T) {
	t.Parallel()

	var seen atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := r.Context().Deadline(); ok {
			seen.Store(true)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := httpx.New(httpx.WithRetry(3, time.Millisecond)).Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if seen.Load() {
		t.Error("a request with no deadline was given one by the retry budget")
	}
}

// The half of "where did the sweep's time go" that nothing above the transport
// can see: a 429 is answered inside the retrying RoundTripper, so a caller
// counting its own calls measures the wait as work.
func TestTimeHeldByAThrottleIsReported(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	var held []time.Duration
	resp, err := get(t, srv.URL, httpx.New(
		httpx.WithRetry(2, 20*time.Millisecond),
		httpx.WithThrottleObserver(func(d time.Duration) { held = append(held, d) }),
	))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if len(held) != 1 {
		t.Fatalf("observed %v, want one wait: the one 429", held)
	}
	if held[0] < 20*time.Millisecond {
		t.Errorf("observed %v, want at least the configured backoff", held[0])
	}
}

// A provider that is broken is not a provider that is rate-limiting, and an
// operator reading "throttled for 4 minutes" would fix the wrong thing.
func TestATransientFailureIsNotReportedAsAThrottle(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	var held []time.Duration
	resp, err := get(t, srv.URL, httpx.New(
		httpx.WithRetry(2, time.Millisecond),
		httpx.WithThrottleObserver(func(d time.Duration) { held = append(held, d) }),
	))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if len(held) != 0 {
		t.Errorf("observed %v, want nothing: a 502 is the provider being broken", held)
	}
}

func TestWithResponseHeaderTimeoutBoundsTheWaitForAHeader(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	post := func(header time.Duration) error {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, server.URL, strings.NewReader("x"))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := httpx.New(httpx.WithResponseHeaderTimeout(header), httpx.WithRetry(1, 0)).Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	}

	if err := post(50 * time.Millisecond); err == nil || !strings.Contains(err.Error(), "timeout awaiting response headers") {
		t.Fatalf("err = %v, want a response header timeout", err)
	}
	if err := post(5 * time.Second); err != nil {
		t.Fatalf("err = %v, want the slow header waited for", err)
	}
}
