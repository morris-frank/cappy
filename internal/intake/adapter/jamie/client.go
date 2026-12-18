package jamie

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
	// BaseURL is Jamie's public API. WithBaseURL exists for a fixture server
	// and nothing else.
	BaseURL = "https://beta-api.meetjamie.ai/v1"

	// pageSize is how many meetings one listing asks for.
	pageSize = 50

	requestTimeout = 60 * time.Second

	maxErrorBody = 8 << 10
)

// keyNames is the key under cappy's name alone, as Zotero's is.
var keyNames = []string{"CAPPY_JAMIE_API_KEY"}

// userScoped is what Jamie answers a workspace key asking a /me route.
const userScoped = "user-scoped"

// ResolveKey reads the API key. What the capture can see is what Jamie lets
// that key read: a personal key its owner's meetings and those shared with
// them, a workspace key every member's.
func ResolveKey() (string, error) { return secrets.Resolve(keyNames...) }

// Client is cappy's Jamie transport, and every request it makes is a GET.
//
// Jamie's API docs give each key type its own route set, the same requests
// under each: a personal key /me, a workspace key /workspace, and the wrong
// one is a 403. The key does not say which it is, so a Client asks /me first
// and, told the key is a workspace key, asks /workspace from then on. It is
// not safe for concurrent use.
type Client struct {
	key        string
	httpClient *http.Client
	baseURL    string
	// routes is "me" until Jamie says the key is a workspace key.
	routes string
}

// Option customizes a Client.
type Option func(*Client)

// WithHTTPClient replaces the client Jamie is called with. Nothing here
// reaches for http.DefaultClient.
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

// NewClient builds a Client for one API key, personal or workspace.
func NewClient(key string, opts ...Option) *Client {
	c := &Client{key: key, httpClient: httpx.New(), baseURL: BaseURL, routes: "me"}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Error is a refusal from Jamie.
type Error struct {
	StatusCode int
	Path       string
}

func (e *Error) Error() string { return fmt.Sprintf("jamie: %s: HTTP %d", e.Path, e.StatusCode) }

// Page is one page of the meetings the key reads, newest first.
type Page struct {
	Meetings []Listed `json:"meetings"`
	// NextCursor is empty on the last page.
	NextCursor string `json:"nextCursor"`
}

// Listed is a meeting as the listing names it: enough to decide whether it
// is already held.
type Listed struct {
	ID        string    `json:"id"`
	StartTime time.Time `json:"startTime"`
	// EndTime is nil while the meeting is still being recorded.
	EndTime *time.Time `json:"endTime"`
}

// Meetings asks for one page of the meetings the key reads starting at or
// after since, zero meaning all of them.
func (c *Client) Meetings(ctx context.Context, cursor string, since time.Time) (Page, error) {
	params := map[string]any{"limit": pageSize}
	if cursor != "" {
		params["cursor"] = cursor
	}
	if !since.IsZero() {
		params["startDate"] = since.UTC().Format(time.RFC3339)
	}
	raw, err := c.call(ctx, "meetings.list", params)
	if err != nil {
		return Page{}, err
	}
	var page Page
	if err := json.Unmarshal(raw, &page); err != nil {
		return Page{}, fmt.Errorf("jamie: decode meetings.list: %w", err)
	}
	return page, nil
}

// Meeting answers one meeting as Jamie returned it, undecoded: those bytes
// are what custody keeps.
func (c *Client) Meeting(ctx context.Context, id string) (json.RawMessage, error) {
	return c.call(ctx, "meetings.get", map[string]any{"meetingId": id})
}

// call is one tRPC query under the key's route set: the input as
// {"json": params} in the query string, the answer at result.data.json. A
// user-scoped refusal on /me moves the Client to /workspace and asks again,
// once.
func (c *Client) call(ctx context.Context, procedure string, params map[string]any) (json.RawMessage, error) {
	raw, err := c.get(ctx, c.routes+"/"+procedure, params)
	if errors.Is(err, errUserScoped) && c.routes == "me" {
		c.routes = "workspace"
		return c.get(ctx, c.routes+"/"+procedure, params)
	}
	return raw, err
}

// errUserScoped is Jamie refusing a workspace key a /me route.
var errUserScoped = errors.New("jamie: the route needs a user-scoped API key")

func (c *Client) get(ctx context.Context, path string, params map[string]any) (json.RawMessage, error) {
	input, err := json.Marshal(map[string]any{"json": params})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/"+path+"?input="+url.QueryEscape(string(input)), nil)
	if err != nil {
		return nil, fmt.Errorf("jamie: build request for %s: %w", path, err)
	}
	req.Header.Set("x-api-key", c.key)
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jamie: GET %s: %w", path, redactErr(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		if resp.StatusCode == http.StatusForbidden && strings.Contains(string(body), userScoped) {
			return nil, fmt.Errorf("%w: %s", errUserScoped, path)
		}
		return nil, &Error{StatusCode: resp.StatusCode, Path: path}
	}
	var envelope struct {
		Result struct {
			Data struct {
				JSON json.RawMessage `json:"json"`
			} `json:"data"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return nil, fmt.Errorf("jamie: decode %s: %w", path, err)
	}
	if len(envelope.Result.Data.JSON) == 0 {
		return nil, fmt.Errorf("jamie: %s answered no result.data.json", path)
	}
	return envelope.Result.Data.JSON, nil
}

// redactErr keeps a transport error from carrying the query string.
func redactErr(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	parsed, perr := url.Parse(urlErr.URL)
	if perr != nil {
		return fmt.Errorf("%s [unparseable url]: %w", urlErr.Op, urlErr.Err)
	}
	parsed.RawQuery = ""
	return fmt.Errorf("%s %s: %w", urlErr.Op, parsed.String(), urlErr.Err)
}
