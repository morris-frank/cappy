// Package favicon reads a publishing site's icon, for the corpus to draw
// beside the feed entries it published, and holds it under the site's host.
//
// It is read once per site by `cappy-corpus capture pull feeds` and served
// from the data root, so a reader's browser never asks a third-party site
// for anything. An icon is derived data — the site's own image, read with no
// credential — never custody, and it is replaced when it is read again.
//
// Only a raster image is held: the bytes are sniffed, and what they turn out
// to be decides, never the header the site sent. SVG is refused, because it
// is a document that can carry script, and nothing here needs to draw one.
package favicon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/link"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// MaxBytes bounds one icon: a favicon is a few kilobytes, and anything past
// this is not one.
const MaxBytes = 64 << 10

// maxPage bounds the site's front page, read only for its <link rel=icon>.
const maxPage = 1 << 20

// Refresh is how long a read icon is kept before it is read again, and
// retry how long a site that answered none waits before it is asked again.
const (
	Refresh = 30 * 24 * time.Hour
	retry   = 24 * time.Hour
)

// mediaTypes are the raster types http.DetectContentType names that an icon
// may be.
var mediaTypes = []string{"image/x-icon", "image/png", "image/gif", "image/jpeg", "image/webp"}

// Raster reports whether mediaType is one an icon is held and served as.
func Raster(mediaType string) bool { return slices.Contains(mediaTypes, mediaType) }

// Icon is one site's icon as last asked for. Data is empty where none has
// been read: Failed says why the last ask answered none, and an icon read
// before it is kept, since what the site served then was still its own.
type Icon struct {
	Host      string    `json:"host"`
	CheckedAt time.Time `json:"checkedAt"`
	ReadAt    time.Time `json:"readAt,omitzero"`
	From      string    `json:"from,omitempty"`
	MediaType string    `json:"mediaType,omitempty"`
	Data      []byte    `json:"data,omitempty"`
	Failed    string    `json:"failed,omitempty"`
}

// Held reports whether i holds an image.
func (i Icon) Held() bool { return len(i.Data) > 0 }

// Due reports whether i should be asked for again at now.
func (i Icon) Due(now time.Time) bool {
	wait := Refresh
	if i.Failed != "" {
		wait = retry
	}
	return now.Sub(i.CheckedAt) >= wait
}

// Host is the site rawURL names, as icons are keyed: its host lowercased and
// without "www.", and "" where rawURL is not http(s), or names an address or
// a single-label name, which no public site is.
func Host(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return ""
	}
	return host
}

// userAgent is a build constant, feed's: nothing about the operator or the machine.
const userAgent = "cappy-corpus (+https://github.com/morris-frank/cappy)"

// Client reads icons.
type Client struct{ httpClient *http.Client }

// Option customises a Client.
type Option func(*Client)

// WithHTTPClient replaces the client every read is made with.
func WithHTTPClient(c *http.Client) Option { return func(cl *Client) { cl.httpClient = c } }

// New returns a Client over httpx's that dials public addresses only, as
// link's does, since a feed names the site; each exchange is bounded, so a
// site that stalls costs one icon, never the pass.
func New(opts ...Option) *Client {
	c := &Client{httpClient: httpx.New(httpx.WithTransport(link.PublicTransport()), httpx.WithTimeout(20*time.Second))}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Read asks host, over https, for its icon: each <link rel=icon> its front
// page names, in order, then /favicon.ico, the first that is a raster image
// within MaxBytes.
func (c *Client) Read(ctx context.Context, host string, now time.Time) Icon {
	icon := Icon{Host: host, CheckedAt: now}
	front := "https://" + host + "/"
	candidates, err := c.links(ctx, front)
	if err != nil {
		icon.Failed = err.Error()
	}
	if root, err := url.Parse(front); err == nil {
		candidates = append(candidates, root.ResolveReference(&url.URL{Path: "/favicon.ico"}).String())
	}
	for _, candidate := range slices.Compact(candidates) {
		mediaType, data, err := c.image(ctx, candidate)
		if err != nil {
			icon.Failed = err.Error()
			continue
		}
		icon.ReadAt, icon.From, icon.MediaType, icon.Data, icon.Failed = now, candidate, mediaType, data, ""
		return icon
	}
	return icon
}

var (
	linkTag   = regexp.MustCompile(`(?is)<link\b[^>]*>`)
	attribute = regexp.MustCompile(`(?is)\b(rel|href)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
)

// links are the icons front's page names in <link rel=icon> or "shortcut
// icon", resolved against where the page was answered from.
func (c *Client) links(ctx context.Context, front string) ([]string, error) {
	resp, err := c.get(ctx, front, "text/html")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	page, err := io.ReadAll(io.LimitReader(resp.Body, maxPage))
	if err != nil {
		return nil, fmt.Errorf("favicon: read %s: %w", front, err)
	}
	var out []string
	for _, tag := range linkTag.FindAll(page, -1) {
		var rel, href string
		for _, m := range attribute.FindAllSubmatch(tag, -1) {
			value := string(m[2]) + string(m[3]) + string(m[4])
			if strings.EqualFold(string(m[1]), "rel") {
				rel = strings.ToLower(value)
			} else {
				href = strings.TrimSpace(value)
			}
		}
		if !slices.Contains(strings.Fields(rel), "icon") || href == "" {
			continue
		}
		ref, err := resp.Request.URL.Parse(href)
		if err != nil || (ref.Scheme != "https" && ref.Scheme != "http") {
			continue
		}
		out = append(out, ref.String())
	}
	return out, nil
}

// image is one candidate's bytes and what they sniff as, refused where that
// is not a raster type or they run past MaxBytes.
func (c *Client) image(ctx context.Context, candidate string) (string, []byte, error) {
	resp, err := c.get(ctx, candidate, "image/*")
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	switch {
	case err != nil:
		return "", nil, fmt.Errorf("favicon: read %s: %w", candidate, err)
	case len(data) > MaxBytes:
		return "", nil, fmt.Errorf("favicon: %s is larger than %d bytes", candidate, MaxBytes)
	}
	mediaType := http.DetectContentType(data)
	if !Raster(mediaType) {
		return "", nil, fmt.Errorf("favicon: %s is %s, not a raster image", candidate, mediaType)
	}
	return mediaType, data, nil
}

func (c *Client) get(ctx context.Context, target, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("favicon: request %s: %w", target, err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", accept)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("favicon: fetch %s: %w", target, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("favicon: %s answered %s", target, resp.Status)
	}
	return resp, nil
}

// Index is what the corpus reads to draw icons without asking for each:
// Publishers, per feed entry's locator, the host of the site its feed named
// as its publisher where that is not its link's (an aggregator's), Held
// the hosts whose icon is held, Titles, per feed name, the title the
// feed's own document gave itself, drawn as the publication's name, and
// Sites, per feed name, the host its feed is read from, whose icon is the
// publication's.
type Index struct {
	Publishers map[string]string `json:"publishers,omitempty"`
	Held       []string          `json:"held,omitempty"`
	Titles     map[string]string `json:"titles,omitempty"`
	Sites      map[string]string `json:"sites,omitempty"`
}

// indexKey and iconKey are where a Store keeps the index and each icon, in
// the data root.
const indexKey = "favicons/index.json"

func iconKey(host string) string { return "favicons/" + host + ".json" }

// Store keeps icons and their index in a data root, each a small record
// replaced only at the generation it was read at.
type Store struct{ data objectstore.Reader }

// Writer is a Store that may write.
type Writer struct {
	Store
	data objectstore.Store
}

// NewStore reads icons from data.
func NewStore(data objectstore.Reader) Store { return Store{data: data} }

// NewWriter reads and writes icons in data.
func NewWriter(data objectstore.Store) Writer { return Writer{Store: Store{data: data}, data: data} }

// Icon is host's icon as last asked for, false where it never was.
func (s Store) Icon(ctx context.Context, host string) (Icon, bool, error) {
	var icon Icon
	found, _, err := s.read(ctx, iconKey(host), &icon)
	return icon, found, err
}

// Index is the index as last written, empty where none is.
func (s Store) Index(ctx context.Context) (Index, error) {
	var index Index
	_, _, err := s.read(ctx, indexKey, &index)
	return index, err
}

func (s Store) read(ctx context.Context, key string, into any) (bool, objectstore.Generation, error) {
	object, err := s.data.Get(ctx, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return false, "", nil
	}
	if err != nil {
		return false, "", fmt.Errorf("favicon: read %s: %w", key, err)
	}
	if err := json.Unmarshal(object.Data, into); err != nil {
		return false, "", fmt.Errorf("favicon: parse %s: %w", key, err)
	}
	return true, object.Generation, nil
}

// PutIcon records icon under its host.
func (w Writer) PutIcon(ctx context.Context, icon Icon) error {
	return w.put(ctx, iconKey(icon.Host), func(json.RawMessage) (any, error) { return icon, nil })
}

// Merge adds publishers, titles and sites to the index and sets each of
// checked's hosts held or not as it says, keeping what the index said of
// every other.
func (w Writer) Merge(ctx context.Context, publishers, titles, sites map[string]string, checked map[string]bool) error {
	return w.put(ctx, indexKey, func(prior json.RawMessage) (any, error) {
		var index Index
		if prior != nil {
			if err := json.Unmarshal(prior, &index); err != nil {
				return nil, fmt.Errorf("favicon: parse %s: %w", indexKey, err)
			}
		}
		if index.Publishers == nil {
			index.Publishers = map[string]string{}
		}
		for locator, host := range publishers {
			index.Publishers[locator] = host
		}
		if index.Titles == nil && len(titles) > 0 {
			index.Titles = map[string]string{}
		}
		maps.Copy(index.Titles, titles)
		if index.Sites == nil && len(sites) > 0 {
			index.Sites = map[string]string{}
		}
		maps.Copy(index.Sites, sites)
		index.Held = slices.DeleteFunc(index.Held, func(host string) bool { _, ok := checked[host]; return ok })
		for host, held := range checked {
			if held {
				index.Held = append(index.Held, host)
			}
		}
		slices.Sort(index.Held)
		return index, nil
	})
}

// put writes next(the bytes key holds, nil where none) at key: created where
// nothing is, else replaced at the generation read, so a writer that raced
// another is refused rather than overwriting it.
func (w Writer) put(ctx context.Context, key string, next func(json.RawMessage) (any, error)) error {
	object, err := w.data.Get(ctx, key)
	missing := errors.Is(err, objectstore.ErrNotFound)
	if err != nil && !missing {
		return fmt.Errorf("favicon: read %s: %w", key, err)
	}
	var prior json.RawMessage
	if !missing {
		prior = object.Data
	}
	value, err := next(prior)
	if err != nil {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if missing {
		err = w.data.Create(ctx, key, bytes.NewReader(data))
	} else {
		err = w.data.Replace(ctx, key, data, object.Generation)
	}
	if err != nil {
		return fmt.Errorf("favicon: write %s: %w", key, err)
	}
	return nil
}
