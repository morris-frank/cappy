package slack

import (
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
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

const (
	// BaseURL is Slack's Web API host. Every method is a path under it, and
	// there is no per-workspace host: unlike HubSpot there is no legacy alias to
	// accommodate, so WithBaseURL exists for a fixture server and nothing else.
	BaseURL = "https://slack.com"

	// historyPath and repliesPath are the two methods this adapter calls. Both
	// are Web API GETs with a bot token; neither is a beta or a "next" variant,
	// because a capture that has to keep running unattended cannot depend on a
	// surface Slack may withdraw.
	historyPath = "/api/conversations.history"
	repliesPath = "/api/conversations.replies"

	// defaultJSONTimeout bounds one call end to end. Everything read here is
	// metadata-sized JSON — a Slack message is kilobytes — so there is no
	// streaming path this deadline would be wrong for.
	defaultJSONTimeout = 60 * time.Second

	// pageSize is how many messages one page carries. Slack's documented
	// maximum for these two methods is 1000 and its own advice is to stay well
	// below it; 200 is the value Slack's pagination guide uses as a sensible
	// default, and it keeps a page small enough to hold while still costing one
	// round trip per two hundred messages.
	pageSize = 200

	// maxErrorBody caps how much of a failing response is read: enough for
	// Slack's error envelope, far too little to spill a channel into a log.
	maxErrorBody = 8 << 10
)

// Environment names a bot token is accepted under, most specific first. Two
// names for the same reason the HubSpot client takes two: the token is cappy's
// to hold, and an operator who has already exported Slack's conventional name
// should not have to learn a second one.
var tokenNames = []string{"CAPPY_SLACK_TOKEN", "SLACK_BOT_TOKEN"}

// ResolveToken reads the bot token.
//
// A bot token (`xoxb-`) and not a user token: this capture reads channels the
// bot has been invited to, which is an access decision an operator makes per
// channel by inviting it. A user token would read everything its human can see,
// which is precisely the unbounded reach the enumerated channel list exists to
// prevent.
func ResolveToken() (string, error) {
	return secrets.Resolve(tokenNames...)
}

// Client is cappy's Slack transport: bearer auth, cursor-paged JSON reads, and
// the two failure shapes Slack actually uses.
//
// It lives inside the adapter rather than in internal/platform because it has
// exactly one consumer, the same reasoning the HubSpot client records. A second
// Slack consumer would be the reason to move it.
type Client struct {
	token       string
	httpClient  *http.Client
	baseURL     string
	jsonTimeout time.Duration
}

// Option customizes a Client, matching the shape every other outbound adapter
// in cappy uses.
type Option func(*Client)

// WithHTTPClient replaces the client Slack is called with. Every adapter that
// leaves the process accepts one of these; nothing here reaches for
// http.DefaultClient.
func WithHTTPClient(client *http.Client) Option {
	return func(c *Client) {
		if client != nil {
			c.httpClient = client
		}
	}
}

// WithBaseURL redirects the API endpoint. Only a fixture server uses it.
func WithBaseURL(raw string) Option {
	return func(c *Client) { c.baseURL = strings.TrimSuffix(raw, "/") }
}

// NewClient builds a Client for a bot token.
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

// Error is a refusal from Slack.
//
// Slack states two of them in two different places, and this type carries both
// so a caller never has to know which one it met. StatusCode is the HTTP status;
// Code is Slack's own `error` string from an envelope that arrived with HTTP
// 200. Both are exported because both are decision inputs: `not_in_channel`
// means invite the bot, `missing_scope` means reinstall the app, and a caller
// must not have to match on message text to tell them apart.
type Error struct {
	StatusCode int
	Code       string // Slack's own error string, when the envelope carried one.
	URL        string // Already redacted; safe to print.
}

func (e *Error) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("slack: %s: HTTP %d", e.URL, e.StatusCode)
	}
	return fmt.Sprintf("slack: %s: %s", e.URL, e.Code)
}

// Code reports err's Slack error string, and whether err was a Slack refusal at
// all. Callers branch on this instead of unwrapping by hand.
func Code(err error) (string, bool) {
	var apiErr *Error
	if errors.As(err, &apiErr) && apiErr.Code != "" {
		return apiErr.Code, true
	}
	return "", false
}

// envelope is the shape every Web API method answers with.
//
// Slack does not use HTTP status to report a refusal. A missing scope, a
// channel the bot is not in, and a channel that does not exist all arrive as
// **HTTP 200** with `{"ok": false, "error": "..."}`. A client that checked only
// the status would read every one of those as an empty channel and move the
// watermark past it — a silent hole, which is the exact failure the sweep's
// fail-fast rule exists to prevent. So `ok` is checked before anything else is
// believed.
type envelope struct {
	OK               bool              `json:"ok"`
	Error            string            `json:"error"`
	Messages         []json.RawMessage `json:"messages"`
	Channels         []json.RawMessage `json:"channels"`
	Members          []json.RawMessage `json:"members"`
	ResponseMetadata struct {
		NextCursor string `json:"next_cursor"`
	} `json:"response_metadata"`
}

// getPaged reads rawURL and every page after it, returning the messages
// undecoded so each caller unmarshals into its own type.
//
// The cursor is applied to the caller's own URL. Slack's cursor is opaque and
// the method is re-stated by cappy each time, so unlike a `next.link` there is
// never a host of the response's choosing to follow — the hazard the HubSpot
// client refuses a link for does not arise here, and the same discipline is
// kept anyway.
//
// Everything is collected before returning. A channel's window is hundreds of
// small objects, so a streaming iterator would buy nothing but a harder error
// contract.
func (c *Client) getPaged(ctx context.Context, rawURL string) ([]json.RawMessage, error) {
	return c.getPagedOf(ctx, rawURL, func(e envelope) []json.RawMessage { return e.Messages })
}

// getPagedOf is getPaged for a listing whose items are not under `messages`:
// conversations.list answers `channels` and users.list `members`, paged alike.
func (c *Client) getPagedOf(ctx context.Context, rawURL string, items func(envelope) []json.RawMessage) ([]json.RawMessage, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("slack: parse %s: %w", httpx.RedactURL(rawURL), err)
	}

	found := make([]json.RawMessage, 0, pageSize)
	seen := make(map[string]struct{})

	for {
		body, err := c.get(ctx, parsed.String())
		if err != nil {
			return nil, err
		}
		found = append(found, items(body)...)

		cursor := body.ResponseMetadata.NextCursor
		if cursor == "" {
			return found, nil
		}
		// A cursor handed out earlier in this call coming back now is a cycle.
		// Unlike HubSpot, whose last page echoes the cursor it was asked with,
		// Slack documents an empty next_cursor as the end — so here a repeat has
		// no benign reading, and a run that meets one stops rather than filling
		// a disk deciding what to believe.
		if _, repeated := seen[cursor]; repeated {
			return nil, fmt.Errorf("slack: %s: paging cursor repeated", httpx.RedactURL(rawURL))
		}
		seen[cursor] = struct{}{}

		query := parsed.Query()
		query.Set("cursor", cursor)
		parsed.RawQuery = query.Encode()
	}
}

// get performs one request and returns the envelope Slack answered with.
func (c *Client) get(ctx context.Context, rawURL string) (envelope, error) {
	raw, err := c.do(ctx, rawURL)
	if err != nil {
		return envelope{}, err
	}
	var body envelope
	if err := json.Unmarshal(raw, &body); err != nil {
		return envelope{}, fmt.Errorf("slack: decode %s: %w", httpx.RedactURL(rawURL), err)
	}
	return body, nil
}

// getObject performs one request and decodes it into out, for a method whose
// answer is not a message listing. `files.info` is the only such method this
// adapter calls; everything about the request — auth, status handling and the
// `ok` check — is do's, so a second method cannot acquire a second opinion
// about what a Slack refusal looks like.
func (c *Client) getObject(ctx context.Context, rawURL string, out any) error {
	raw, err := c.do(ctx, rawURL)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("slack: decode %s: %w", httpx.RedactURL(rawURL), err)
	}
	return nil
}

// do performs one request and returns the JSON body, having already refused
// every shape of failure Slack uses.
//
// The body is read into memory rather than streamed, which is what lets one
// response be decoded twice — once for the `ok` check every method shares, once
// into the caller's own type. Everything read here is metadata-sized JSON, so
// there is no streaming path this is wrong for.
//
// Rate limiting is deliberately *not* handled here. internal/platform/httpx
// already retries a GET on 429 and honours Retry-After, capped, and that is the
// one place in cappy where outbound retry policy lives — a second budget inside
// this adapter would multiply against it invisibly, so a 429 that outlives the
// shared budget arrives here as a failure and is reported as one.
func (c *Client) do(ctx context.Context, rawURL string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, c.jsonTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("slack: build request for %s: %w", httpx.RedactURL(rawURL), err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("slack: get %s: %w", httpx.RedactURL(rawURL), httpx.RedactErr(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		// Drained so the connection can be reused, and bounded so a failure
		// whose body is a whole HTML page cannot be read into memory.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBody))
		apiErr := &Error{StatusCode: resp.StatusCode, URL: httpx.RedactURL(rawURL)}
		if resp.StatusCode == http.StatusTooManyRequests {
			// Named, because the status alone reads as a transient blip and this
			// one is not: it means the shared retry budget was already spent
			// waiting, so the fix is fewer channels or a slower schedule rather
			// than another attempt.
			apiErr.Code = "ratelimited"
		}
		return nil, apiErr
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("slack: read %s: %w", httpx.RedactURL(rawURL), httpx.RedactErr(err))
	}

	// The check that makes this client correct. See envelope's comment.
	var status struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &status); err != nil {
		return nil, fmt.Errorf("slack: decode %s: %w", httpx.RedactURL(rawURL), err)
	}
	if !status.OK {
		return nil, &Error{
			StatusCode: resp.StatusCode,
			Code:       status.Error,
			URL:        httpx.RedactURL(rawURL),
		}
	}
	return raw, nil
}
