// Package msgraph is cappy's one Microsoft Graph transport: delegated or
// explicit app-only authentication, a cached token, paged JSON reads, and an
// authenticated content download that survives Graph's redirect to storage.
//
// It is transport only. What to fetch and how to interpret it belongs to the
// adapter that wants it — this package has never heard of a meeting, and adding
// a "get me the transcripts" helper here is how a platform package turns into a
// second home for the Teams adapter's business rules.
//
// It lives under intake rather than platform because a vendor transport that
// holds a credential is an adapter concern, not a shared technical capability.
// The practical difference is that cutting the Microsoft connector is one
// `rm -r internal/intake/adapter` away rather than a package in the layer every
// binary links for free.
//
// If the Microsoft connector is ever cut, this package goes with it rather than
// staying as speculative infrastructure.
package msgraph

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
)

const (
	// BaseURL is Graph's v1.0 endpoint. Beta is deliberately not used: cappy's
	// daily refresh cannot depend on a surface Microsoft may change without
	// notice.
	BaseURL = "https://graph.microsoft.com/v1.0"

	defaultLoginURL = "https://login.microsoftonline.com"

	// defaultJSONTimeout bounds a metadata call end to end. Content downloads
	// are deliberately not bounded this way — see GetContent.
	defaultJSONTimeout = 60 * time.Second

	// maxErrorBody caps how much of a failing response is read. Enough for
	// Graph's error object, far too little to spill a transcript into a log.
	maxErrorBody = 8 << 10

	// maxMessage caps the quoted portion of Graph's own error message, which
	// carries a request id and a timestamp worth keeping and occasionally a
	// paragraph of remediation prose that is not.
	maxMessage = 200
)

// Client talks to Graph using the delegated or app-only credentials supplied.
type Client struct {
	creds       Credentials
	httpClient  *http.Client
	baseURL     string
	loginURL    string
	jsonTimeout time.Duration
	now         func() time.Time
	tokens      tokenCache
	onCall      func()
}

// Option customizes a Client, matching the shape every other outbound adapter
// in cappy uses.
type Option func(*Client)

// WithHTTPClient replaces the client Graph is called with. Every adapter that
// leaves the process accepts one of these; nothing here ever reaches for
// http.DefaultClient.
func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) { c.httpClient = client }
}

// WithBaseURL redirects the Graph endpoint. Tests point it at an
// httptest.Server; production callers never do.
func WithBaseURL(raw string) Option {
	return func(c *Client) { c.baseURL = strings.TrimSuffix(raw, "/") }
}

// WithLoginURL redirects the token endpoint, for the same reason as
// WithBaseURL. It is separate because the two are separate hosts in
// production, and a test that pointed both at one server would not notice a
// bearer token being sent to the wrong one.
func WithLoginURL(raw string) Option {
	return func(c *Client) { c.loginURL = strings.TrimSuffix(raw, "/") }
}

// WithJSONTimeout bounds each metadata request.
func WithJSONTimeout(d time.Duration) Option {
	return func(c *Client) { c.jsonTimeout = d }
}

// WithCallObserver reports every metadata request this client makes, so a
// caller measuring where a sweep's time goes can count them.
//
// One call per request and therefore one per page: GetPaged reads a collection
// through GetJSON, and a count of collections read would say nothing about how
// many round trips the tenant actually cost. A content download is not counted
// — it is bytes rather than a list, and the caller measuring bytes already has
// them.
func WithCallObserver(f func()) Option {
	return func(c *Client) { c.onCall = f }
}

// WithClock replaces the clock the token cache ages tokens against, so a test
// can prove a token is reused and then abandoned without waiting an hour.
func WithClock(now func() time.Time) Option {
	return func(c *Client) { c.now = now }
}

// New builds a Client for creds.
//
// The default HTTP client carries cappy's outbound policy but no overall
// timeout: GetContent streams recordings of arbitrary size, and any fixed
// deadline is either too short for a long meeting or too long to bound
// anything. httpx's transport timeouts catch every way a call can hang, ctx
// carries the operator's interrupt, and metadata calls get their own deadline.
func New(creds Credentials, opts ...Option) *Client {
	c := &Client{
		creds:       creds,
		httpClient:  httpx.New(),
		baseURL:     BaseURL,
		loginURL:    defaultLoginURL,
		jsonTimeout: defaultJSONTimeout,
		now:         time.Now,
	}
	for _, opt := range opts {
		opt(c)
	}
	c.httpClient = stripAuthAcrossOrigins(c.httpClient)
	return c
}

// stripAuthAcrossOrigins returns a copy of client that drops the Authorization
// header when a redirect leaves the origin the request was addressed to.
//
// net/http already does something like this, but only across *domains*: it
// compares hostnames and ignores the port and the scheme, so a redirect from
// one origin to another on the same host — including a downgrade to plaintext
// http, which would put the token on the wire — keeps the bearer token. Graph's
// real redirect does change domain, which is why relying on the built-in
// behaviour looked correct and passed review — a test could not reproduce the
// leak with two httptest servers, because they share 127.0.0.1.
//
// The client is copied rather than mutated: it may be one the caller passed in
// through WithHTTPClient, and reaching into it would change behaviour for
// whatever else holds it.
func stripAuthAcrossOrigins(client *http.Client) *http.Client {
	copied := *client
	inner := copied.CheckRedirect

	copied.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 0 && !sameOrigin(req.URL, via[0].URL) {
			req.Header.Del("Authorization")
		}
		if inner != nil {
			return inner(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &copied
}

// BaseURL reports the endpoint this client calls, so a caller can build a
// request URL without having to know whether it was redirected for a test.
func (c *Client) BaseURL() string { return c.baseURL }

// Error is a non-2xx answer from Graph or from the token endpoint.
//
// StatusCode is exported because it is a decision input, not decoration: the
// meeting refresh skips an organizer on 404 and records a failure on 403, 429
// and 5xx, and it must not have to match on message text to tell them apart.
type Error struct {
	StatusCode int
	Code       string // Graph's own error.code, when the body carried one.
	Message    string // Graph's error.message, truncated.
	URL        string // Already redacted; safe to print.
}

func (e *Error) Error() string {
	detail := strings.TrimSpace(strings.Join([]string{e.Code, e.Message}, ": "))
	detail = strings.Trim(detail, ": ")
	if detail == "" {
		return fmt.Sprintf("msgraph: %s: HTTP %d", e.URL, e.StatusCode)
	}
	return fmt.Sprintf("msgraph: %s: HTTP %d: %s", e.URL, e.StatusCode, detail)
}

// Status reports err's Graph status code, and whether err was a Graph status
// error at all. Callers branch on this instead of unwrapping by hand.
func Status(err error) (int, bool) {
	var graphErr *Error
	if errors.As(err, &graphErr) {
		return graphErr.StatusCode, true
	}
	return 0, false
}

// GetJSON reads url and decodes the body into out.
func (c *Client) GetJSON(ctx context.Context, rawURL string, out any) error {
	if c.onCall != nil {
		c.onCall()
	}

	ctx, cancel := context.WithTimeout(ctx, c.jsonTimeout)
	defer cancel()

	body, err := c.get(ctx, rawURL, "application/json")
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()

	if err := json.NewDecoder(body).Decode(out); err != nil {
		return fmt.Errorf("msgraph: decode %s: %w", httpx.RedactURL(rawURL), err)
	}
	return nil
}

// PatchJSON sends body to rawURL as a PATCH, discarding the answer: the
// auto-record pass's one write, a meeting's recordAutomatically.
func (c *Client) PatchJSON(ctx context.Context, rawURL string, body any) error {
	if c.onCall != nil {
		c.onCall()
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("msgraph: encode request for %s: %w", httpx.RedactURL(rawURL), err)
	}

	ctx, cancel := context.WithTimeout(ctx, c.jsonTimeout)
	defer cancel()

	token, err := c.token(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, rawURL, bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("msgraph: build request for %s: %w", httpx.RedactURL(rawURL), err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("msgraph: patch %s: %w", httpx.RedactURL(rawURL), httpx.RedactErr(err))
	}
	defer func() { _ = resp.Body.Close() }()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return errorFromBody(resp.StatusCode, rawURL, answer)
	}
	return nil
}

// page is the envelope every Graph collection comes in.
type page struct {
	Value    []json.RawMessage `json:"value"`
	NextLink string            `json:"@odata.nextLink"`
}

// GetPaged reads url and every @odata.nextLink after it, returning the items
// undecoded so each caller unmarshals into its own type.
//
// Everything is collected before returning. Graph collections cappy reads are
// metadata — one page of transcripts per organizer, in practice — and a
// streaming iterator would buy nothing but a harder error contract. A caller
// that one day pages through something genuinely large should get a streaming
// sibling rather than a bigger slice.
func (c *Client) GetPaged(ctx context.Context, rawURL string) ([]json.RawMessage, error) {
	items := make([]json.RawMessage, 0, 32)

	for next := rawURL; next != ""; {
		var body page
		if err := c.GetJSON(ctx, next, &body); err != nil {
			return nil, err
		}
		items = append(items, body.Value...)

		// A nextLink that pointed elsewhere would send a tenant-scoped bearer
		// token to an origin of the response's choosing — another host, or the
		// same host over plaintext http. Graph has no reason to emit one, so
		// this refuses rather than follows.
		if body.NextLink != "" && !sameOriginRaw(rawURL, body.NextLink) {
			return nil, fmt.Errorf("msgraph: %s: nextLink left the Graph host", httpx.RedactURL(rawURL))
		}
		next = body.NextLink
	}

	return items, nil
}

// GetContent streams an artifact's bytes. The caller closes the reader.
//
// Graph answers a content request with a 302 to a pre-authenticated storage
// URL on another host. The bearer token is dropped on that hop by
// stripAuthAcrossOrigins: storage rejects a Graph token anyway, and the target
// is a URL Graph chose, so sending a tenant-scoped credential there is a leak
// in every case where it is not merely useless.
//
// accept, when set, is what makes Graph hand back a transcript as WebVTT
// instead of its JSON representation.
func (c *Client) GetContent(ctx context.Context, rawURL, accept string) (io.ReadCloser, error) {
	if !sameOriginRaw(c.baseURL, rawURL) {
		return nil, errors.New("msgraph: content URL left the Graph host")
	}
	return c.get(ctx, rawURL, accept)
}

func (c *Client) get(ctx context.Context, rawURL, accept string) (io.ReadCloser, error) {
	token, err := c.token(ctx)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("msgraph: build request for %s: %w", httpx.RedactURL(rawURL), err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("msgraph: get %s: %w", httpx.RedactURL(rawURL), httpx.RedactErr(err))
	}
	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		return nil, errorFromBody(resp.StatusCode, rawURL, body)
	}

	return resp.Body, nil
}

// graphError is the body Graph returns with a failing status.
type graphError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// oauthError is the token endpoint's spelling of the same thing. It needs its
// own type rather than more fields on graphError: both call the top-level key
// "error", and there it is a string rather than an object.
type oauthError struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

// errorFromBody builds an Error, lifting Graph's own code and message.
//
// The status alone is rarely enough to act on: a 403 on onlineMeetings means
// "no application access policy covers this app for that user", not a missing
// app role, and the two have completely different fixes. The body is worth
// carrying — bounded and never wholesale, so a response that is not an error
// object cannot spill its contents into a terminal or a log.
func errorFromBody(status int, rawURL string, body []byte) error {
	graphErr := &Error{StatusCode: status, URL: httpx.RedactURL(rawURL)}

	var decoded graphError
	if err := json.Unmarshal(body, &decoded); err == nil &&
		(decoded.Error.Code != "" || decoded.Error.Message != "") {
		graphErr.Code = decoded.Error.Code
		graphErr.Message = truncate(decoded.Error.Message)
		return graphErr
	}

	var oauth oauthError
	if err := json.Unmarshal(body, &oauth); err == nil {
		graphErr.Code = oauth.Code
		graphErr.Message = truncate(oauth.Description)
	}
	return graphErr
}

func truncate(message string) string {
	message = strings.TrimSpace(message)
	if len(message) <= maxMessage {
		return message
	}
	return message[:maxMessage] + "…"
}

// sameOrigin compares scheme as well as host: an https URL and its http twin
// are different origins, and treating them as one would let a downgrade carry
// the bearer token in plaintext.
func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func sameOriginRaw(a, b string) bool {
	parsedA, errA := url.Parse(a)
	parsedB, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return false
	}
	return sameOrigin(parsedA, parsedB)
}
