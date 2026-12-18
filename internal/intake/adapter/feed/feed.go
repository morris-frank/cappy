// Package feed reads an RSS 2.0, RSS 1.0 (RDF) or Atom document into its entries, for
// `cappy-corpus capture pull feeds`, with encoding/xml and nothing else.
//
// An entry is what the document said about one item — its id, title, link,
// date, summary, author and categories — and never the article it links to:
// copying that is the link adapter's, and only for a feed the operator marked
// fulltext. A document that is none of the three is refused rather than
// read as no entries, so a feed that moved to a sign-in page fails its row.
package feed

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/httpx"
)

var (
	// ErrNotAFeed is a document whose root is none of <rss>, <rdf:RDF> or
	// Atom's <feed>.
	ErrNotAFeed = errors.New("feed: not an RSS or Atom document")
	// ErrRefused is a response that is not a 2xx.
	ErrRefused = errors.New("feed: the server refused")
)

// KindEntry is the artifact kind of one captured entry, and MediaTypeEntry
// its bytes': the Entry below as JSON.
const (
	KindEntry      = "entry"
	MediaTypeEntry = "application/json"
)

// maxDocument bounds one document: Seed World's full feed is 3 MB.
const maxDocument = 32 << 20

const (
	atomNS = "http://www.w3.org/2005/Atom"
	dcNS   = "http://purl.org/dc/elements/1.1/"
	rdfNS  = "http://www.w3.org/1999/02/22-rdf-syntax-ns#"
	rss1NS = "http://purl.org/rss/1.0/"
)

// Entry is one item as its feed stated it. GUID is the feed's own id for it
// — RSS's guid or Atom's id — else its link, else a hash of its title and
// summary, so an item that names itself nothing still has one identity.
// Published is zero where the feed dated it in no form this package reads.
// Source is the site RSS's <source url> names as the item's publisher, which
// an aggregator such as Google News states beside a link to itself.
type Entry struct {
	GUID       string    `json:"guid"`
	Title      string    `json:"title,omitempty"`
	Link       string    `json:"link,omitempty"`
	Source     string    `json:"source,omitempty"`
	Published  time.Time `json:"published,omitzero"`
	Summary    string    `json:"summary,omitempty"`
	Author     string    `json:"author,omitempty"`
	Categories []string  `json:"categories,omitempty"`
}

// Bytes is the entry as custody holds it, its summary's markup unescaped so
// the bytes read as the feed wrote it.
func (e Entry) Bytes() ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	err := encoder.Encode(e)
	return out.Bytes(), err
}

// block is a tag that breaks a line, markup any other, and space a run of
// whitespace: an inline tag is dropped without one, so a link's text keeps
// the full stop after it.
var (
	block  = regexp.MustCompile(`(?i)</?(p|br|div|li|ul|ol|h[1-6]|tr|td|th|blockquote|pre|hr)\b[^>]*>`)
	markup = regexp.MustCompile(`<[^>]*>`)
	space  = regexp.MustCompile(`\s+`)
)

// PlainSummary is the summary the feed wrote, its markup dropped and its
// entities read, on one line: the source's words for Association.Summary,
// which a reader is shown as text, never as HTML.
func (e Entry) PlainSummary() string {
	return strings.TrimSpace(space.ReplaceAllString(html.UnescapeString(markup.ReplaceAllString(block.ReplaceAllString(e.Summary, " "), "")), " "))
}

// text is one element's character data under its full name, so an RSS
// element is told from a namespaced one of the same local name (atom:link
// beside link, media:title beside title).
type text struct {
	XMLName xml.Name
	Value   string `xml:",chardata"`
}

// plain is the first of elements in no namespace, trimmed.
func plain(elements []text) string {
	for _, e := range elements {
		if e.XMLName.Space == "" {
			return strings.TrimSpace(e.Value)
		}
	}
	return ""
}

type rssItem struct {
	Title       []text `xml:"title"`
	Link        []text `xml:"link"`
	GUID        []text `xml:"guid"`
	PubDate     []text `xml:"pubDate"`
	Description []text `xml:"description"`
	Author      []text `xml:"author"`
	Category    []text `xml:"category"`
	Source      []struct {
		XMLName xml.Name
		URL     string `xml:"url,attr"`
	} `xml:"source"`
	Creator []string `xml:"http://purl.org/dc/elements/1.1/ creator"`
	Date    string   `xml:"http://purl.org/dc/elements/1.1/ date"`
}

// rdfItem is RSS 1.0's item, a sibling of its channel under <rdf:RDF>, named
// by its rdf:about; Nature and APS publish it, with no <description> at all
// in Nature's case.
type rdfItem struct {
	About       string   `xml:"http://www.w3.org/1999/02/22-rdf-syntax-ns# about,attr"`
	Title       string   `xml:"http://purl.org/rss/1.0/ title"`
	Link        string   `xml:"http://purl.org/rss/1.0/ link"`
	Description string   `xml:"http://purl.org/rss/1.0/ description"`
	Content     string   `xml:"http://purl.org/rss/1.0/modules/content/ encoded"`
	Creator     []string `xml:"http://purl.org/dc/elements/1.1/ creator"`
	Subject     []string `xml:"http://purl.org/dc/elements/1.1/ subject"`
	Date        string   `xml:"http://purl.org/dc/elements/1.1/ date"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
}

type atomEntry struct {
	ID        string     `xml:"http://www.w3.org/2005/Atom id"`
	Title     string     `xml:"http://www.w3.org/2005/Atom title"`
	Links     []atomLink `xml:"http://www.w3.org/2005/Atom link"`
	Published string     `xml:"http://www.w3.org/2005/Atom published"`
	Updated   string     `xml:"http://www.w3.org/2005/Atom updated"`
	Summary   string     `xml:"http://www.w3.org/2005/Atom summary"`
	Content   string     `xml:"http://www.w3.org/2005/Atom content"`
	Authors   []struct {
		Name string `xml:"http://www.w3.org/2005/Atom name"`
	} `xml:"http://www.w3.org/2005/Atom author"`
	Categories []struct {
		Term  string `xml:"term,attr"`
		Label string `xml:"label,attr"`
	} `xml:"http://www.w3.org/2005/Atom category"`
}

type document struct {
	XMLName   xml.Name
	Channel   []text      `xml:"channel>title"`
	AtomTitle string      `xml:"http://www.w3.org/2005/Atom title"`
	Items     []rssItem   `xml:"channel>item"`
	RDF       []rdfItem   `xml:"http://purl.org/rss/1.0/ item"`
	Entries   []atomEntry `xml:"http://www.w3.org/2005/Atom entry"`
}

// Document is what one feed document said: its own title (RSS's channel
// <title>, Atom's feed <title>), empty where it gave none, and its entries
// in document order.
type Document struct {
	Title   string
	Entries []Entry
}

// Parse reads an RSS 2.0, RSS 1.0 or Atom document.
func Parse(data []byte) (Document, error) {
	var doc document
	decoder := xml.NewDecoder(bytes.NewReader(data))
	// Feeds declare ISO-8859-1 and windows-1252 often enough; their bytes
	// are passed through as they are rather than refused for want of a
	// charset table, which the standard library does not carry.
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	if err := decoder.Decode(&doc); err != nil {
		return Document{}, fmt.Errorf("%w: %w", ErrNotAFeed, err)
	}
	var out Document
	switch {
	case doc.XMLName.Space == "" && doc.XMLName.Local == "rss":
		out.Title = plain(doc.Channel)
		for _, item := range doc.Items {
			out.Entries = append(out.Entries, item.entry())
		}
	case doc.XMLName.Space == rdfNS && doc.XMLName.Local == "RDF":
		if at := slices.IndexFunc(doc.Channel, func(t text) bool { return t.XMLName.Space == rss1NS }); at >= 0 {
			out.Title = strings.TrimSpace(doc.Channel[at].Value)
		}
		for _, item := range doc.RDF {
			out.Entries = append(out.Entries, item.entry())
		}
	case doc.XMLName.Space == atomNS && doc.XMLName.Local == "feed":
		out.Title = strings.TrimSpace(doc.AtomTitle)
		for _, item := range doc.Entries {
			out.Entries = append(out.Entries, item.entry())
		}
	default:
		return Document{}, fmt.Errorf("%w: its root is <%s>", ErrNotAFeed, doc.XMLName.Local)
	}
	return out, nil
}

func (i rssItem) entry() Entry {
	e := Entry{
		GUID:    plain(i.GUID),
		Title:   plain(i.Title),
		Link:    plain(i.Link),
		Summary: plain(i.Description),
		Author:  plain(i.Author),
	}
	for _, s := range i.Source {
		if s.XMLName.Space == "" {
			e.Source = strings.TrimSpace(s.URL)
			break
		}
	}
	if e.Author == "" && len(i.Creator) > 0 {
		e.Author = strings.TrimSpace(strings.Join(i.Creator, ", "))
	}
	for _, c := range i.Category {
		if c.XMLName.Space == "" && strings.TrimSpace(c.Value) != "" {
			e.Categories = append(e.Categories, strings.TrimSpace(c.Value))
		}
	}
	e.Published = parseDate(plain(i.PubDate))
	if e.Published.IsZero() {
		e.Published = parseDate(i.Date)
	}
	return e.identified()
}

func (i rdfItem) entry() Entry {
	e := Entry{
		GUID:      strings.TrimSpace(i.About),
		Title:     strings.TrimSpace(i.Title),
		Link:      strings.TrimSpace(i.Link),
		Summary:   cmp.Or(strings.TrimSpace(i.Description), strings.TrimSpace(i.Content)),
		Author:    strings.TrimSpace(strings.Join(i.Creator, ", ")),
		Published: parseDate(i.Date),
	}
	for _, s := range i.Subject {
		if s = strings.TrimSpace(s); s != "" {
			e.Categories = append(e.Categories, s)
		}
	}
	return e.identified()
}

func (a atomEntry) entry() Entry {
	e := Entry{
		GUID:    strings.TrimSpace(a.ID),
		Title:   strings.TrimSpace(a.Title),
		Summary: strings.TrimSpace(a.Summary),
	}
	if e.Summary == "" {
		e.Summary = strings.TrimSpace(a.Content)
	}
	for _, l := range a.Links {
		if l.Rel == "" || l.Rel == "alternate" {
			e.Link = strings.TrimSpace(l.Href)
			break
		}
	}
	if e.Link == "" && len(a.Links) > 0 {
		e.Link = strings.TrimSpace(a.Links[0].Href)
	}
	var names []string
	for _, author := range a.Authors {
		if name := strings.TrimSpace(author.Name); name != "" {
			names = append(names, name)
		}
	}
	e.Author = strings.Join(names, ", ")
	for _, c := range a.Categories {
		if term := cmp.Or(strings.TrimSpace(c.Term), strings.TrimSpace(c.Label)); term != "" {
			e.Categories = append(e.Categories, term)
		}
	}
	e.Published = parseDate(a.Published)
	if e.Published.IsZero() {
		e.Published = parseDate(a.Updated)
	}
	return e.identified()
}

func (e Entry) identified() Entry {
	if e.GUID == "" {
		e.GUID = e.Link
	}
	if e.GUID == "" {
		e.GUID = contenthash.String(e.Title + "\n" + e.Summary)
	}
	return e
}

// dateLayouts are RFC 822's spellings as feeds write them, then RFC 3339's,
// then the bare date Dublin Core allows and Nature writes.
var dateLayouts = []string{
	time.RFC1123Z, time.RFC1123,
	"Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST",
	"2 Jan 2006 15:04:05 -0700", "Mon, 02 Jan 2006 15:04 -0700",
	time.RFC3339Nano, time.RFC3339, time.DateOnly,
}

func parseDate(value string) time.Time {
	value = strings.TrimSpace(value)
	for _, layout := range dateLayouts {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// Watermark is one feed's position: the latest date a pass captured, the
// GUIDs captured at exactly that date, and the GUIDs of the undated entries
// the last document carried. Dates alone would drop a second item published
// in the same second; GUIDs alone would grow without bound.
type Watermark struct {
	Latest   time.Time `json:"latest,omitzero"`
	AtLatest []string  `json:"atLatest,omitempty"`
	Undated  []string  `json:"undated,omitempty"`
}

// New is the entries past w, in their order.
func (w Watermark) New(entries []Entry) []Entry {
	var fresh []Entry
	for _, e := range entries {
		switch {
		case e.Published.IsZero():
			if slices.Contains(w.Undated, e.GUID) {
				continue
			}
		case e.Published.Before(w.Latest):
			continue
		case e.Published.Equal(w.Latest) && slices.Contains(w.AtLatest, e.GUID):
			continue
		}
		fresh = append(fresh, e)
	}
	return fresh
}

// Advance is w moved past every entry of a document a pass captured.
func (w Watermark) Advance(entries []Entry) Watermark {
	next := Watermark{Latest: w.Latest, AtLatest: slices.Clone(w.AtLatest)}
	for _, e := range entries {
		switch {
		case e.Published.IsZero():
			if !slices.Contains(next.Undated, e.GUID) {
				next.Undated = append(next.Undated, e.GUID)
			}
		case e.Published.After(next.Latest):
			next.Latest, next.AtLatest = e.Published, []string{e.GUID}
		case e.Published.Equal(next.Latest) && !slices.Contains(next.AtLatest, e.GUID):
			next.AtLatest = append(next.AtLatest, e.GUID)
		}
	}
	return next
}

// userAgent is a build constant: nothing about the operator or the machine.
const userAgent = "cappy-corpus (+https://github.com/morris-frank/cappy)"

// pace is the least time between two reads of one host: Google News answered
// 429 to nine searches sent back to back from Cloud Run.
const pace = 3 * time.Second

// Client reads feed documents, one host at its pace.
type Client struct {
	httpClient *http.Client
	pace       time.Duration
	last       map[string]time.Time
}

// Option customises a Client.
type Option func(*Client)

// WithHTTPClient replaces the client every read is made with.
func WithHTTPClient(c *http.Client) Option { return func(cl *Client) { cl.httpClient = c } }

// WithPace replaces the least time between two reads of one host.
func WithPace(d time.Duration) Option { return func(cl *Client) { cl.pace = d } }

// New returns a Client over httpx's, whose retry after a 429 without a
// Retry-After waits seconds, not the default's quarter second.
func New(opts ...Option) *Client {
	c := &Client{httpClient: httpx.New(httpx.WithRetry(3, 5*time.Second)), pace: pace, last: map[string]time.Time{}}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Fetch GETs url and parses what it answers.
func (c *Client) Fetch(ctx context.Context, url string) (Document, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Document{}, fmt.Errorf("feed: request %s: %w", url, err)
	}
	if err := c.wait(ctx, req.URL.Hostname()); err != nil {
		return Document{}, fmt.Errorf("feed: %s: %w", url, err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml;q=0.9, text/xml;q=0.8, */*;q=0.1")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Document{}, fmt.Errorf("feed: fetch %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return Document{}, fmt.Errorf("%w: %s answered %s", ErrRefused, url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDocument+1))
	if err != nil {
		return Document{}, fmt.Errorf("feed: read %s: %w", url, err)
	}
	if len(data) > maxDocument {
		return Document{}, fmt.Errorf("feed: %s is larger than %d bytes", url, maxDocument)
	}
	return Parse(data)
}

// wait holds a read until the pace since the last read of host has passed;
// a server on this machine, a fixture's, has no rate limit to pace for. The
// pass reads feeds in turn, so no lock.
func (c *Client) wait(ctx context.Context, host string) error {
	if ip := net.ParseIP(host); host == "localhost" || ip != nil && ip.IsLoopback() {
		return nil
	}
	if d := c.pace - time.Since(c.last[host]); d > 0 {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	c.last[host] = time.Now()
	return nil
}
