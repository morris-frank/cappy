// Package link fetches the bytes one public http(s) URL names, exactly as
// received, for a fulltext feed's articles (`cappy-corpus capture pull feeds`).
//
// What leaves the process is one GET per hop to the URL an operator typed and
// the redirects it answers, and nothing else: no proxy, no cookie jar, no
// Referer, no credential, and a dialer that refuses any address that is not a
// public unicast one — checked on the address actually dialled, so a name
// resolving to 127.0.0.1 or a redirect to the metadata server is refused as the
// literal would be.
//
// **A login redirect is a refusal, and never content** — the huddle-canvas rule
// of internal/intake/adapter/slack's huddles.go, where a 302 to a browser
// sign-in read as HTTP 200 would be hashed as the artifact's identity forever.
// A link may redirect legitimately (http to https, a moved page), so here a
// redirect is followed unless it looks like a sign-in: a hop to a path segment
// or host naming one, or carrying the URL it came from back as a return
// address. That test is a heuristic over the redirect and never over the
// bytes; a sign-in page served 200 with no redirect is not caught by it.
//
// **A Google News feed stays metadata-only.** Its entry links are
// news.google.com/rss/articles redirects, which from an EU address answer with
// Google's consent page and so are refused here; past consent they answer 200
// with Google's own script page, which names no article. The feed item names
// only the publisher's site (<source url>), and its article id is an opaque
// token, not an encoded URL, so nothing in the item resolves the article
// without asking Google a second, undocumented API.
package link

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
)

var (
	// ErrNotPublic is a URL that is not public http(s), or an address that is
	// not a public unicast one.
	ErrNotPublic = errors.New("link: not a public http(s) url")
	// ErrLoginRedirect is a redirect to a sign-in, which is a refusal.
	ErrLoginRedirect = errors.New("link: redirected to a sign-in")
	// ErrRefused is a response that is not a 2xx.
	ErrRefused = errors.New("link: the server refused")
)

const maxRedirects = 10

// userAgent is a build constant: nothing about the operator or the machine.
const userAgent = "cappy-corpus (+https://github.com/morris-frank/cappy)"

// Fetched is one response, its body unread.
type Fetched struct {
	// Final is the URL the bytes were answered from, after redirects.
	Final string
	// FetchedAt is when the response's headers arrived.
	FetchedAt time.Time
	// MediaType is what the server asserted, without its parameters.
	MediaType string
	Body      io.ReadCloser
}

// Client fetches links.
type Client struct{ httpClient *http.Client }

// Option customises a Client.
type Option func(*Client)

// WithHTTPClient replaces the client every fetch is made with, which also
// replaces the public-address dialer; the redirect rule is this package's
// either way.
func WithHTTPClient(c *http.Client) Option { return func(cl *Client) { cl.httpClient = c } }

// New returns a Client that dials public addresses only.
func New(opts ...Option) *Client {
	c := &Client{httpClient: httpx.New(httpx.WithTransport(PublicTransport()))}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Fetch GETs rawURL, following redirects that are not a sign-in.
func (c *Client) Fetch(ctx context.Context, rawURL string) (Fetched, error) {
	target, err := checkURL(rawURL)
	if err != nil {
		return Fetched{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return Fetched{}, fmt.Errorf("link: request %s: %w", rawURL, err)
	}
	req.Header.Set("User-Agent", userAgent)

	// A copy, so the redirect rule is a property of this call rather than of
	// whatever client was passed in.
	client := *c.httpClient
	client.Jar = nil
	client.CheckRedirect = checkRedirect
	resp, err := client.Do(req)
	if err != nil {
		return Fetched{}, fmt.Errorf("link: fetch %s: %w", rawURL, err)
	}
	fetchedAt := time.Now().UTC()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_ = resp.Body.Close()
		return Fetched{}, fmt.Errorf("%w: %s answered %s", ErrRefused, resp.Request.URL, resp.Status)
	}
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || mediaType == "" {
		mediaType = "application/octet-stream"
	}
	return Fetched{Final: resp.Request.URL.String(), FetchedAt: fetchedAt, MediaType: mediaType, Body: resp.Body}, nil
}

func checkURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(rawURL)
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w: %w", ErrNotPublic, err)
	case u.Scheme != "http" && u.Scheme != "https", u.Hostname() == "":
		return nil, fmt.Errorf("%w: %s", ErrNotPublic, rawURL)
	case u.User != nil:
		// A credential in the URL would be sent with it.
		return nil, fmt.Errorf("%w: %s carries a credential", ErrNotPublic, u.Redacted())
	}
	return u, nil
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("link: stopped after %d redirects", maxRedirects)
	}
	if _, err := checkURL(req.URL.String()); err != nil {
		return err
	}
	if loginRedirect(via[len(via)-1].URL, req.URL) {
		return fmt.Errorf("%w: %s", ErrLoginRedirect, req.URL.Redacted())
	}
	req.Header.Del("Referer")
	return nil
}

// signInWords are what a sign-in's path segment or leading host label is
// called, matched whole except "login" and "signin", which are matched inside
// a segment too (Google's ServiceLogin).
var signInWords = map[string]bool{
	"login": true, "log-in": true, "logon": true, "signin": true, "sign-in": true, "sign_in": true,
	"auth": true, "oauth": true, "oauth2": true, "authorize": true, "sso": true, "saml": true, "cas": true,
	"accounts": true,
}

func loginRedirect(from, to *url.URL) bool {
	for segment := range strings.SplitSeq(strings.ToLower(to.Path), "/") {
		if signInWords[segment] || strings.Contains(segment, "login") || strings.Contains(segment, "signin") {
			return true
		}
	}
	if label, _, _ := strings.Cut(strings.ToLower(to.Hostname()), "."); signInWords[label] {
		return true
	}
	// A return address naming the page it came from is how every sign-in
	// hands the reader back, whatever the page is called.
	for _, values := range to.Query() {
		for _, v := range values {
			if back, err := url.Parse(v); err == nil && back.Hostname() != "" && strings.EqualFold(back.Hostname(), from.Hostname()) {
				return true
			}
		}
	}
	return false
}

// PublicTransport dials public unicast addresses only, checked on the address
// dialled: what a fetch of a URL a third party named goes through.
func PublicTransport() *http.Transport {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: publicOnly}
	return &http.Transport{
		// No proxy: a proxy is somewhere else the URL would be sent, and the
		// dialer would be checking the proxy's address instead of the page's.
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
}

// publicOnly refuses to connect to an address that is not public unicast.
func publicOnly(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrNotPublic, address)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !Public(ip) {
		return fmt.Errorf("%w: %s is not a public address", ErrNotPublic, host)
	}
	return nil
}

// cgnat is the shared address space of RFC 6598, which IsPrivate omits.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// Public says whether ip is a public unicast address.
func Public(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !cgnat.Contains(ip)
}
