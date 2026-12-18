// Package hostedcustody is `cappy-corpus serve`'s custody routes as a
// workstation calls them: the capture-list and capture-read reads an
// account-scoped fetch copies through, and the create-only upload route
// serve --operator's page writes through.
//
// It is the transport and nothing else. The routes' result types are
// internal/surface/corpus's, which no context may import, so a caller names
// the route and decodes into its own value; the upload's wire format is the
// route's, built beside it, so a caller hands Upload the request.
package hostedcustody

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
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// timeout bounds one exchange with the listener, a recording's bytes
// included.
const timeout = 5 * time.Minute

// ErrRefused is the listener saying it would not answer this identity at all.
var ErrRefused = errors.New("the corpus listener refused this identity")

// ErrThrottled is an upload answered 429: the gateway's rate ban, or Cloud
// Run finding the one instance too busy to take it. Sending again later is
// how it is answered.
var ErrThrottled = errors.New("the corpus listener is throttling uploads")

// ErrUnavailable is a read answered 503 after httpx's retries: serve not
// ready yet, as while it renders a reader's vault afresh.
var ErrUnavailable = errors.New("the corpus listener is not ready to answer")

// ErrHeld is hosted custody already holding the key an upload names, a
// conflict: nothing was overwritten.
var ErrHeld = errors.New("hosted custody already holds it")

// Client calls one listener as the identity its bearer token is, which IAP in
// front of it verifies.
type Client struct {
	base   string
	token  string
	client *http.Client
}

// Option configures a Client.
type Option func(*Client)

// WithHTTPClient replaces the client every call is made with.
func WithHTTPClient(c *http.Client) Option { return func(cl *Client) { cl.client = c } }

// New is the listener at base, called with token.
func New(base, token string, opts ...Option) Client {
	c := Client{base: base, token: token, client: httpx.New(httpx.WithTimeout(timeout))}
	for _, opt := range opts {
		opt(&c)
	}
	return c
}

// Read GETs path, answered in the console envelope, and decodes its data
// into into. 401 and 403 are ErrRefused, and so is a 429 left after httpx's
// retries: the gateway bans an address that keeps asking. 404 is
// objectstore.ErrNotFound, and 503 ErrUnavailable, in the listener's words where
// it gave any.
func (c Client) Read(ctx context.Context, path string, query url.Values, into any) error {
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
		resp.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("%w (%s)", ErrRefused, resp.Status)
	case resp.StatusCode == http.StatusNotFound:
		return objectstore.ErrNotFound
	case resp.StatusCode == http.StatusServiceUnavailable:
		var refusal struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&refusal) == nil && refusal.Error != "" {
			return fmt.Errorf("%w: %s", ErrUnavailable, refusal.Error)
		}
		return fmt.Errorf("%w (%s answered %s)", ErrUnavailable, c.base, resp.Status)
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("%s answered %s", c.base, resp.Status)
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return fmt.Errorf("%s answered something that is not the console envelope: %w", c.base, err)
	}
	return json.Unmarshal(envelope.Data, into)
}

// Upload sends the request build makes against the listener's base: 201 is
// nil, 409 ErrHeld, 401 or 403 ErrRefused and 429 ErrThrottled, each with
// the listener's own words. It is never retried: httpx replays only GET.
func (c Client) Upload(ctx context.Context, build func(ctx context.Context, base string) (*http.Request, error)) error {
	return c.post(ctx, build, nil)
}

// UploadBatch is Upload of a request answered 200 with a JSON body, decoded
// into into.
func (c Client) UploadBatch(ctx context.Context, build func(ctx context.Context, base string) (*http.Request, error), into any) error {
	return c.post(ctx, build, into)
}

func (c Client) post(ctx context.Context, build func(ctx context.Context, base string) (*http.Request, error), into any) error {
	post, err := build(ctx, c.base)
	if err != nil {
		return err
	}
	post.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.client.Do(post)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if into != nil && resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
			return fmt.Errorf("%s answered something that is not JSON: %w", c.base, err)
		}
		return nil
	}
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	words := strings.TrimSpace(string(said))
	switch resp.StatusCode {
	case http.StatusCreated:
		if into == nil {
			return nil
		}
	case http.StatusConflict:
		return fmt.Errorf("%w: %s", ErrHeld, words)
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: %s", ErrRefused, words)
	case http.StatusTooManyRequests:
		return fmt.Errorf("%w: %s", ErrThrottled, words)
	}
	return fmt.Errorf("%s answered %s: %s", c.base, resp.Status, words)
}
