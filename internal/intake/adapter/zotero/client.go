package zotero

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

const (
	// BaseURL is the Zotero Web API. WithBaseURL exists for a fixture server
	// and nothing else.
	BaseURL = "https://api.zotero.org"

	// APIVersion is the Zotero-API-Version every request states: the version
	// the fixtures under testdata/zotero were answered in.
	APIVersion = "3"

	// pageSize is the API's documented maximum for a listing.
	pageSize = 100

	// keysPerRequest is the API's cap on an itemKey filter.
	keysPerRequest = 50

	listTimeout = 60 * time.Second

	// maxBackoff caps a Backoff header, so a mistaken one cannot park a pass
	// for the rest of its job.
	maxBackoff = 5 * time.Minute

	maxErrorBody = 8 << 10
)

// The key and the group are read under cappy's names alone. ZOTERO_API_KEY
// is the operator's for other tools, and cappy reading it would widen what
// this capture reaches without anybody deciding it should.
var (
	keyNames   = []string{"CAPPY_ZOTERO_API_KEY"}
	groupNames = []string{"CAPPY_ZOTERO_GROUP_ID"}
)

// ErrNoFile is an attachment whose file Zotero's storage does not hold: the
// item names a file nobody synced.
var ErrNoFile = errors.New("zotero: the attachment has no stored file")

// ResolveCredentials reads the API key and the group whose library it mirrors.
// What the capture can see is what that key has been granted in Zotero.
func ResolveCredentials() (key, group string, err error) {
	if key, err = secrets.Resolve(keyNames...); err != nil {
		return "", "", err
	}
	if group, err = secrets.Resolve(groupNames...); err != nil {
		return "", "", err
	}
	if _, err := strconv.ParseUint(group, 10, 64); err != nil {
		return "", "", fmt.Errorf("zotero: %s is not a numeric group id", groupNames[0])
	}
	return key, group, nil
}

// Client is cappy's Zotero transport, and every request it makes is a GET.
// There is no method that creates, edits or deletes an item; a write would
// need a method on API first, and a test pins that set.
type Client struct {
	key        string
	group      string
	httpClient *http.Client
	baseURL    string

	// notBefore is when Zotero's last Backoff lets the next request go, for
	// every reader at once. A 429's Retry-After is httpx's, per request.
	mu        sync.Mutex
	notBefore time.Time
}

// Option customizes a Client.
type Option func(*Client)

// WithBaseURL redirects the API endpoint. Only a fixture server uses it.
func WithBaseURL(raw string) Option {
	return func(c *Client) { c.baseURL = strings.TrimSuffix(raw, "/") }
}

// NewClient builds a Client for one API key and one group library.
func NewClient(key, group string, opts ...Option) *Client {
	c := &Client{key: key, group: group, httpClient: httpx.New(), baseURL: BaseURL}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Error is a refusal from Zotero.
type Error struct {
	StatusCode int
	URL        string // Already redacted; safe to print.
}

func (e *Error) Error() string { return fmt.Sprintf("zotero: %s: HTTP %d", e.URL, e.StatusCode) }

// Page is one page of a listing, its items undecoded so each is kept as
// Zotero sent it.
type Page struct {
	Items []json.RawMessage
	// Total is Zotero's Total-Results: every item the query matches.
	Total int
	// Version is the library's Last-Modified-Version when Zotero answered.
	Version int
	// NotModified is Zotero saying nothing changed since the version asked.
	NotModified bool
}

// Items asks for one page of every item modified after version since,
// starting at start, each with its data and its CSL-JSON. A since above zero
// is also sent as If-Modified-Since-Version, so an unchanged library is one
// 304 and nothing else.
func (c *Client) Items(ctx context.Context, since, start int) (Page, error) {
	query := url.Values{
		"include": {"data,csljson"},
		"limit":   {strconv.Itoa(pageSize)},
		"start":   {strconv.Itoa(start)},
	}
	if since > 0 {
		query.Set("since", strconv.Itoa(since))
	}
	return c.list(ctx, c.groupURL("/items")+"?"+query.Encode(), since)
}

// ItemsByKey asks for the named items, at most fifty.
func (c *Client) ItemsByKey(ctx context.Context, keys []string) (Page, error) {
	if len(keys) > keysPerRequest {
		return Page{}, fmt.Errorf("zotero: %d keys asked at once, the API answers at most %d", len(keys), keysPerRequest)
	}
	query := url.Values{"include": {"data,csljson"}, "itemKey": {strings.Join(keys, ",")}}
	return c.list(ctx, c.groupURL("/items")+"?"+query.Encode(), 0)
}

// Children asks for one page of an item's children, starting at start: an
// item's notes and attachments, or an attachment's annotations.
func (c *Client) Children(ctx context.Context, key string, start int) (Page, error) {
	query := url.Values{"include": {"data"}, "limit": {strconv.Itoa(pageSize)}, "start": {strconv.Itoa(start)}}
	return c.list(ctx, c.groupURL("/items/"+url.PathEscape(key)+"/children")+"?"+query.Encode(), 0)
}

// Collections asks for one page of the library's collections, starting at
// start: their names, which an item's data gives only as keys.
func (c *Client) Collections(ctx context.Context, start int) (Page, error) {
	query := url.Values{"limit": {strconv.Itoa(pageSize)}, "start": {strconv.Itoa(start)}}
	return c.list(ctx, c.groupURL("/collections")+"?"+query.Encode(), 0)
}

// TopKeys asks for the key of every top-level item: every item that is no
// child note, attachment or annotation of another. It pages, whether or not
// Zotero applies the limit to a key listing.
func (c *Client) TopKeys(ctx context.Context) ([]string, error) {
	var keys []string
	for {
		query := url.Values{
			"format": {"keys"},
			"limit":  {strconv.Itoa(pageSize)},
			"start":  {strconv.Itoa(len(keys))},
		}
		page, err := c.keys(ctx, c.groupURL("/items/top")+"?"+query.Encode())
		if err != nil {
			return nil, err
		}
		keys = append(keys, page...)
		if len(page) < pageSize {
			return keys, nil
		}
	}
}

// File opens an attachment's stored file. Zotero answers with a redirect to
// its storage, and the redirect is followed by hand so the API key is sent
// to Zotero and never to the storage host a presigned URL names.
func (c *Client) File(ctx context.Context, key string) (io.ReadCloser, error) {
	rawURL := c.groupURL("/items/" + url.PathEscape(key) + "/file")
	noRedirect := *c.httpClient
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	resp, err := c.get(ctx, &noRedirect, rawURL, true, 0)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return resp.Body, nil
	case http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect:
		_ = resp.Body.Close()
	case http.StatusNotFound:
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%w: %s", ErrNoFile, key)
	default:
		_ = resp.Body.Close()
		return nil, &Error{StatusCode: resp.StatusCode, URL: httpx.RedactURL(rawURL)}
	}

	location, err := resp.Location()
	if err != nil {
		return nil, fmt.Errorf("zotero: %s: redirect without a location: %w", httpx.RedactURL(rawURL), err)
	}
	stored, err := c.get(ctx, &noRedirect, location.String(), false, 0)
	if err != nil {
		return nil, err
	}
	if stored.StatusCode != http.StatusOK {
		_ = stored.Body.Close()
		return nil, &Error{StatusCode: stored.StatusCode, URL: httpx.RedactURL(location.String())}
	}
	return stored.Body, nil
}

func (c *Client) groupURL(path string) string {
	return c.baseURL + "/groups/" + url.PathEscape(c.group) + path
}

func (c *Client) list(ctx context.Context, rawURL string, since int) (Page, error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	resp, err := c.get(ctx, c.httpClient, rawURL, true, since)
	if err != nil {
		return Page{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	version, _ := strconv.Atoi(resp.Header.Get("Last-Modified-Version"))
	if resp.StatusCode == http.StatusNotModified {
		return Page{Version: since, NotModified: true}, nil
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBody))
		return Page{}, &Error{StatusCode: resp.StatusCode, URL: httpx.RedactURL(rawURL)}
	}
	total, _ := strconv.Atoi(resp.Header.Get("Total-Results"))
	page := Page{Total: total, Version: version}
	if err := json.NewDecoder(resp.Body).Decode(&page.Items); err != nil {
		return Page{}, fmt.Errorf("zotero: decode %s: %w", httpx.RedactURL(rawURL), err)
	}
	return page, nil
}

// keys reads a listing Zotero answers as one key per line.
func (c *Client) keys(ctx context.Context, rawURL string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	resp, err := c.get(ctx, c.httpClient, rawURL, true, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBody))
		return nil, &Error{StatusCode: resp.StatusCode, URL: httpx.RedactURL(rawURL)}
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("zotero: read %s: %w", httpx.RedactURL(rawURL), err)
	}
	return strings.Fields(string(body)), nil
}

// get performs one GET, the only method this client has. keyed says whether
// the request is to Zotero, which alone is sent the API key.
func (c *Client) get(ctx context.Context, client *http.Client, rawURL string, keyed bool, ifModifiedSince int) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("zotero: build request for %s: %w", httpx.RedactURL(rawURL), err)
	}
	if keyed {
		req.Header.Set("Zotero-API-Key", c.key)
		req.Header.Set("Zotero-API-Version", APIVersion)
	}
	if ifModifiedSince > 0 {
		req.Header.Set("If-Modified-Since-Version", strconv.Itoa(ifModifiedSince))
	}
	if keyed {
		if err := c.backedOff(ctx); err != nil {
			return nil, fmt.Errorf("zotero: GET %s: %w", httpx.RedactURL(rawURL), err)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("zotero: GET %s: %w", httpx.RedactURL(rawURL), httpx.RedactErr(err))
	}
	if keyed {
		c.backoff(resp.Header.Get("Backoff"))
	}
	return resp, nil
}

// backedOff waits out the last Backoff Zotero sent, or ctx.
func (c *Client) backedOff(ctx context.Context) error {
	c.mu.Lock()
	wait := time.Until(c.notBefore)
	c.mu.Unlock()
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("backoff interrupted: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

// backoff holds every later request for the seconds a Backoff header asks:
// Zotero's word that it is loaded, sent on an answer it still gave.
func (c *Client) backoff(header string) {
	seconds, err := strconv.Atoi(strings.TrimSpace(header))
	if err != nil || seconds <= 0 {
		return
	}
	until := time.Now().Add(min(time.Duration(seconds)*time.Second, maxBackoff))
	c.mu.Lock()
	if until.After(c.notBefore) {
		c.notBefore = until
	}
	c.mu.Unlock()
}
