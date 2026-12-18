package hubspot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

const (
	// BaseURL is HubSpot's API host as its own reference documents it.
	// `api.hubapi.com` is the older alias and still answers; the documented name
	// is used here so the one place a reader checks against the docs matches
	// them, and WithBaseURL covers the case where an account is pinned to the
	// legacy host.
	BaseURL = "https://api.hubspot.com"

	// conversationsPath is the v3 Conversations surface. There is no v4 and no
	// beta variant in use: a capture that has to finish before the January 2027
	// renewal cannot depend on a surface HubSpot may change without notice.
	conversationsPath = "/conversations/v3/conversations"

	// defaultJSONTimeout bounds one metadata call end to end. Every call this
	// client makes is metadata — a message is kilobytes of JSON, not a
	// recording — so unlike msgraph there is no unbounded streaming path here
	// and the deadline applies to everything.
	defaultJSONTimeout = 60 * time.Second

	// pageSize is how many threads one page carries. HubSpot's documented
	// maximum is 500; 100 keeps a page small enough to hold and re-read while
	// still costing one round trip per hundred threads.
	pageSize = 100

	// maxErrorBody caps how much of a failing response is read: enough for
	// HubSpot's error object, far too little to spill a customer conversation
	// into a log.
	maxErrorBody = 8 << 10

	// maxMessage caps the quoted portion of HubSpot's own error message, which
	// carries a correlation id worth keeping and occasionally a paragraph of
	// remediation prose that is not.
	maxMessage = 200
)

// Environment names a private app token is accepted under, most specific
// first. Two names because the token is cappy's to hold but the estate's n8n
// workflow reads the generic one, and an operator who has already exported it
// should not have to learn a second name to run a capture.
var tokenNames = []string{"CAPPY_HUBSPOT_TOKEN", "HUBSPOT_ACCESS_TOKEN"}

// ResolveToken reads the private app access token.
//
// HubSpot retired API keys, so this is a private app token and it is a bearer
// credential with no refresh step: there is nothing to cache and no token
// endpoint, which is why this client is a fraction of msgraph's size.
func ResolveToken() (string, error) {
	return secrets.Resolve(tokenNames...)
}

// Client is cappy's HubSpot transport: bearer auth, paged JSON reads, and
// errors that carry HubSpot's own category without carrying its bodies.
//
// It is inside the adapter rather than in internal/platform because it has
// exactly one consumer. msgraph earned a platform home by having two at design
// time; a second HubSpot consumer would be the reason to move
// this, and until then it stays where its caller is.
type Client struct {
	token       string
	httpClient  *http.Client
	baseURL     string
	jsonTimeout time.Duration
}

// Option customizes a Client, matching the shape every other outbound adapter
// in cappy uses.
type Option func(*Client)

// WithHTTPClient replaces the client HubSpot is called with. Every adapter that
// leaves the process accepts one of these; nothing here ever reaches for
// http.DefaultClient.
func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) {
		if client != nil {
			c.httpClient = client
		}
	}
}

// WithBaseURL redirects the API endpoint. Tests point it at an httptest.Server;
// an operator pinned to the legacy host may point it there.
func WithBaseURL(raw string) Option {
	return func(c *Client) { c.baseURL = strings.TrimSuffix(raw, "/") }
}

// NewClient builds a Client for a private app token.
func NewClient(token string, opts ...Option) *Client {
	c := &Client{
		token:       token,
		httpClient:  httpx.New(),
		baseURL:     BaseURL,
		jsonTimeout: defaultJSONTimeout,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// BaseURL reports the endpoint this client calls.
func (c *Client) BaseURL() string { return c.baseURL }

// Error is a non-2xx answer from HubSpot.
//
// StatusCode is exported because it is a decision input rather than
// decoration: a caller that has to tell "this thread is gone" from "this token
// cannot read the inbox" must not have to match on message text.
type Error struct {
	StatusCode int
	Category   string // HubSpot's own error category, when the body carried one.
	Message    string // HubSpot's message, truncated.
	URL        string // Already redacted; safe to print.
}

func (e *Error) Error() string {
	detail := strings.Trim(strings.TrimSpace(e.Category+": "+e.Message), ": ")
	if detail == "" {
		return fmt.Sprintf("hubspot: %s: HTTP %d", e.URL, e.StatusCode)
	}
	return fmt.Sprintf("hubspot: %s: HTTP %d: %s", e.URL, e.StatusCode, detail)
}

// getJSON reads rawURL and decodes the body into out.
func (c *Client) getJSON(ctx context.Context, rawURL string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, c.jsonTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fmt.Errorf("hubspot: build request for %s: %w", httpx.RedactURL(rawURL), err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("hubspot: get %s: %w", httpx.RedactURL(rawURL), httpx.RedactErr(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		return errorFromBody(resp.StatusCode, rawURL, body)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("hubspot: decode %s: %w", httpx.RedactURL(rawURL), err)
	}
	return nil
}

// page is the envelope every Conversations collection comes in.
type page struct {
	Results []json.RawMessage `json:"results"`
	Paging  struct {
		Next struct {
			After string `json:"after"`
			Link  string `json:"link"`
		} `json:"next"`
	} `json:"paging"`
}

// getPaged reads rawURL and every page after it, returning the items undecoded
// so each caller unmarshals into its own type.
//
// The cursor is applied to the caller's own URL rather than following
// paging.next.link, which is an absolute URL of the response's choosing. Trust
// there would put a bearer token on an origin HubSpot named — the same hazard
// msgraph.GetPaged refuses an off-host nextLink for, and cheaper to avoid here
// because a cursor carries everything the next request needs.
//
// Everything is collected before returning. A thread's messages number in the
// tens and a portal's threads in the thousands of small objects, so a
// streaming iterator would buy nothing but a harder error contract.
func (c *Client) getPaged(ctx context.Context, rawURL string) ([]json.RawMessage, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("hubspot: parse %s: %w", httpx.RedactURL(rawURL), err)
	}

	items := make([]json.RawMessage, 0, pageSize)
	seen := make(map[string]struct{})
	// The cursor this loop last asked with, so the echo that means "no more
	// pages" can be told apart from a genuine cycle.
	var used string

	for {
		var body page
		if err := c.getJSON(ctx, parsed.String(), &body); err != nil {
			return nil, err
		}
		items = append(items, body.Results...)

		after := body.Paging.Next.After
		if after == "" {
			return items, nil
		}
		// The last page carries a cursor too. Measured against the live portal:
		// an inbox of 2,788 threads pages 28 times at 100 and then answers with
		// 88 results and a paging.next.after *equal to the cursor that request
		// was made with* — never an absent paging block. So a cursor that
		// repeats the one just used is HubSpot saying there is nothing after it,
		// and the sweep is complete rather than broken.
		//
		// Any other repeat still aborts. A cursor handed out earlier in the run
		// coming back now is a cycle, and a run that meets one should stop
		// rather than fill a disk deciding what to believe.
		if after == used {
			return items, nil
		}
		if _, repeated := seen[after]; repeated {
			return nil, fmt.Errorf("hubspot: %s: paging cursor repeated", httpx.RedactURL(rawURL))
		}
		seen[after] = struct{}{}
		used = after

		query := parsed.Query()
		query.Set("after", after)
		parsed.RawQuery = query.Encode()
	}
}

// hubspotError is the body HubSpot returns with a failing status.
type hubspotError struct {
	Category      string `json:"category"`
	Message       string `json:"message"`
	CorrelationID string `json:"correlationId"`
}

// errorFromBody builds an Error, lifting HubSpot's own category and message.
//
// The status alone is often not enough to act on: a 403 on a thread means the
// private app's scopes do not cover conversations, while a 403 on the portal
// means the account does not have the inbox at all, and the two have entirely
// different fixes. The body is worth carrying — bounded and never wholesale, so
// a response that is not an error object cannot spill a conversation into a
// terminal or a log.
func errorFromBody(status int, rawURL string, body []byte) error {
	apiErr := &Error{StatusCode: status, URL: httpx.RedactURL(rawURL)}

	var decoded hubspotError
	if err := json.Unmarshal(body, &decoded); err == nil {
		apiErr.Category = decoded.Category
		apiErr.Message = truncate(decoded.Message)
		if decoded.CorrelationID != "" {
			// The one thing HubSpot support can act on, and the only reason to
			// quote a failing body at all.
			apiErr.Message = strings.TrimSpace(apiErr.Message + " [correlationId " + decoded.CorrelationID + "]")
		}
	}
	return apiErr
}

func truncate(message string) string {
	message = strings.TrimSpace(message)
	if len(message) <= maxMessage {
		return message
	}
	return message[:maxMessage] + "…"
}
