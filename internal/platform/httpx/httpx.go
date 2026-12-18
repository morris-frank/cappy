// Package httpx builds the one HTTP client every cappy adapter that leaves the
// process uses. Both network adapters previously used
// http.DefaultClient, which has no timeout of any kind: a provider that accepts
// a connection and then never answers hangs cappy forever.
//
// It is deliberately small. It builds a client and a retrying RoundTripper; it
// does not wrap requests, does not know what a Gemini or AssemblyAI call looks
// like, and never becomes a place where request building accumulates.
package httpx

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"
)

// Transport bounds. These are the honest ones: they catch every way a call can
// hang without bounding how long a legitimately slow transfer may take.
const (
	dialTimeout           = 10 * time.Second
	tlsHandshakeTimeout   = 10 * time.Second
	responseHeaderTimeout = 60 * time.Second
	idleConnTimeout       = 90 * time.Second
)

// Retry defaults. Three attempts total, so two retries.
const (
	defaultAttempts   = 3
	defaultBackoff    = 250 * time.Millisecond
	maxRetryAfterWait = 30 * time.Second
)

type config struct {
	timeout     time.Duration
	header      time.Duration
	attempts    int
	backoff     time.Duration
	transport   http.RoundTripper
	onThrottled func(time.Duration)
}

// Option customizes the client New returns.
type Option func(*config)

// WithTimeout sets an overall deadline covering the entire exchange, including
// the request body upload and the response body read.
//
// There is deliberately no default: http.Client.Timeout bounds the whole
// exchange, and AssemblyAI's upload sends a media file of arbitrary size, so
// any fixed value is either too short for a long recording or too long to be a
// useful bound. The transport timeouts above catch every *hang*; ctx carries
// the user's interrupt. Callers making a genuinely bounded call opt in here.
func WithTimeout(d time.Duration) Option {
	return func(c *config) { c.timeout = d }
}

// WithResponseHeaderTimeout replaces how long a connected request waits for
// its first header, for a provider that answers only once the work is done:
// speech synthesis returns a part's audio whole, a minute and more after the
// request. It applies only to the default transport.
func WithResponseHeaderTimeout(d time.Duration) Option {
	return func(c *config) { c.header = d }
}

// WithRetry overrides the retry budget. Tests use it to exercise the retry path
// in milliseconds instead of seconds; attempts of 1 disables retrying.
func WithRetry(attempts int, backoff time.Duration) Option {
	return func(c *config) {
		c.attempts = attempts
		c.backoff = backoff
	}
}

// WithThrottleObserver reports how long a 429 held a request before it was
// replayed, so a caller measuring where a sweep's time goes can separate
// waiting for a provider's rate limit from doing work.
//
// Only 429 is reported. The other retryable statuses are the provider being
// broken rather than the provider saying "not now", and folding the two
// together would make a bad gateway read as a rate limit.
func WithThrottleObserver(f func(time.Duration)) Option {
	return func(c *config) { c.onThrottled = f }
}

// WithTransport replaces the underlying RoundTripper the retry logic wraps.
func WithTransport(rt http.RoundTripper) Option {
	return func(c *config) { c.transport = rt }
}

// New returns an HTTP client carrying cappy's outbound policy.
func New(opts ...Option) *http.Client {
	cfg := config{header: responseHeaderTimeout, attempts: defaultAttempts, backoff: defaultBackoff}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.transport == nil {
		cfg.transport = newTransport(cfg.header)
	}

	return &http.Client{
		Timeout: cfg.timeout,
		Transport: &retryTransport{
			base:        cfg.transport,
			attempts:    cfg.attempts,
			backoff:     cfg.backoff,
			onThrottled: cfg.onThrottled,
		},
	}
}

func newTransport(header time.Duration) *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   dialTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       idleConnTimeout,
		TLSHandshakeTimeout:   tlsHandshakeTimeout,
		ExpectContinueTimeout: 1 * time.Second,
		// The one that matters: the bound on "connected, then silence" — the
		// exact failure http.DefaultClient cannot detect.
		ResponseHeaderTimeout: header,
	}
}

// retryTransport retries only what is safe to replay. Every POST cappy issues
// either costs money (speech synthesis), uploads bytes (AssemblyAI upload), or
// creates a job (AssemblyAI submit); none may be replayed blindly. Rather than
// ask each adapter to remember that, this refuses any method but GET.
type retryTransport struct {
	base        http.RoundTripper
	attempts    int
	backoff     time.Duration
	onThrottled func(time.Duration)
}

func (t *retryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !t.retryable(req) {
		return t.base.RoundTrip(req)
	}

	wait := t.backoff
	var lastErr error

	for attempt := 1; ; attempt++ {
		attemptReq, headed, cancel := share(req, t.attempts-attempt+1)
		resp, err := t.base.RoundTrip(attemptReq)
		headed()

		if attempt >= t.attempts || !shouldRetry(resp, err) {
			// The last attempt's body outlives this call, so its share cannot
			// be cancelled here; the caller's own context still bounds it.
			return resp, err
		}
		cancel()

		lastErr = err
		hold := wait
		throttled := resp != nil && resp.StatusCode == http.StatusTooManyRequests
		if resp != nil {
			if after, ok := retryAfter(resp); ok {
				hold = after
			}
			// Drain nothing, just close: the body is being discarded, and a
			// retryable status carries no payload worth reading.
			_ = resp.Body.Close()
		}

		// Measured around the sleep rather than taken from hold: an interrupt
		// cuts the wait short, and the number worth reporting is the time the
		// caller actually spent held.
		heldFrom := time.Now()
		if sleepErr := sleep(req, hold); sleepErr != nil {
			if lastErr != nil {
				return nil, fmt.Errorf("%w (last attempt: %w)", sleepErr, lastErr)
			}
			return nil, sleepErr
		}
		if throttled && t.onThrottled != nil {
			t.onThrottled(time.Since(heldFrom))
		}
		wait *= 2
	}
}

// share bounds one attempt to its slice of whatever deadline the caller set, so
// the attempts after it still have one.
//
// Without this the retry budget was spent by the first attempt whenever a
// caller's deadline was no longer than responseHeaderTimeout — which is exactly
// the shape the intake clients have, all three of them one minute against a
// transport that waits one minute for a header. A connection that stalled took
// the whole minute, the context expired, and the two remaining attempts were
// never made: three attempts configured, one taken, and the error said
// "backoff interrupted: context deadline exceeded" rather than naming the
// stall. Found by a HubSpot sweep that aborted four times on `http2: timeout
// awaiting response headers` against threads answering in a second.
//
// An equal slice rather than a shrinking one: the attempt that stalls is the
// one that needs cutting short, and there is no reason to believe a later
// attempt deserves less time than the first. A request with no deadline is
// unchanged — there is nothing to divide, and inventing one here would put a
// bound on adapters that deliberately set none.
//
// The slice bounds the wait for headers and not the body: headed lifts it once
// RoundTrip returns. A deadline would have outlived that and cut off a
// recording still arriving after a third of gcs's ten minutes.
func share(req *http.Request, left int) (_ *http.Request, headed func(), cancel context.CancelFunc) {
	none := func() {}
	deadline, ok := req.Context().Deadline()
	if !ok || left <= 1 {
		return req, none, none
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return req, none, none
	}
	ctx, cancel := context.WithCancel(req.Context())
	slice := time.AfterFunc(remaining/time.Duration(left), cancel)
	return req.WithContext(ctx), func() { slice.Stop() }, cancel
}

// retryable reports whether req may be replayed at all. GetBody is required
// because a request whose body cannot be rewound would replay empty.
func (t *retryTransport) retryable(req *http.Request) bool {
	if t.attempts <= 1 || req.Method != http.MethodGet {
		return false
	}
	return req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
}

// shouldRetry reports whether this outcome is worth another attempt. Transport
// errors are; so are the statuses that mean "not now". Every other 4xx is the
// caller's fault and will fail identically on replay.
func shouldRetry(resp *http.Response, err error) bool {
	if err != nil {
		return true
	}
	switch resp.StatusCode {
	case http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// retryAfter reads a Retry-After delay in seconds. It is capped so a hostile or
// mistaken header cannot park cappy for an hour, and the HTTP-date form is
// deliberately not parsed: no provider cappy calls uses it, and guessing at
// clock skew is worse than falling back to the computed backoff.
func retryAfter(resp *http.Response) (time.Duration, bool) {
	raw := resp.Header.Get("Retry-After")
	if raw == "" {
		return 0, false
	}
	seconds, err := strconv.Atoi(raw)
	if err != nil || seconds < 0 {
		return 0, false
	}
	wait := time.Duration(seconds) * time.Second
	if wait > maxRetryAfterWait {
		wait = maxRetryAfterWait
	}
	return wait, true
}

// sleep waits for d, or returns as soon as the request's context is done — so
// an interrupt during a backoff is honoured immediately rather than after the
// full delay. The context error is wrapped rather than replaced, so
// errors.Is(err, context.Canceled) still holds at the composition root, which
// is what maps an interrupt to exit 130.
func sleep(req *http.Request, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-req.Context().Done():
		return fmt.Errorf("httpx: backoff interrupted: %w", req.Context().Err())
	case <-timer.C:
		return nil
	}
}
