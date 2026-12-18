package app

import (
	"cmp"
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// A feed entry is drawn by its date and its publication, the feed config.toml
// names and its locator carries, and by its publication's icon, its feed's
// own site's, where Icons holds one: one icon per publication, never the
// icon of the site an entry links to. The icon is the one feed capture read from the site and this
// server answers at /icon: the reader's browser never asks the site, so
// reading the page tells no publisher who reads it. An icon not held is
// drawn as nothing, never as a stand-in.

// Icons are the publishing sites' icons feed capture read (WithIcons).
type Icons interface {
	// Index is which icons are held and whose: read once per page.
	Index(ctx context.Context) (IconIndex, error)
	// Icon is host's icon, false where none is held. Only a raster image
	// is ever answered.
	Icon(ctx context.Context, host string) (Icon, bool, error)
}

// IconIndex is Sites, per publication, the host its feed is read from, Held
// the hosts whose icon is held, and Titles, per publication, the title its
// feed gave itself.
type IconIndex struct {
	Sites  map[string]string
	Held   map[string]bool
	Titles map[string]string
}

// Icon is one site's icon: a raster image's type and bytes.
type Icon struct {
	MediaType string
	Data      []byte
}

// WithIcons draws each feed entry's publication's icon and answers /icon.
func (p *Page) WithIcons(icons Icons) *Page {
	p.icons = icons
	return p
}

// withIcons is entries with each feed entry's Icon set to its publication's
// site, where that site's icon is held, and its PublicationTitle where its
// feed's title is. A failed
// index read is logged and draws none: an icon is an ornament, and the
// entries are what a reader came for.
func (p *Page) withIcons(ctx context.Context, entries []Entry) []Entry {
	if p.icons == nil {
		return entries
	}
	index, err := p.icons.Index(ctx)
	if err != nil {
		p.logger.WarnContext(ctx, "corpus page: the icon index could not be read", "err", err)
		return entries
	}
	out := slices.Clone(entries)
	for i, e := range out {
		if e.Source != "feed" {
			continue
		}
		out[i].PublicationTitle = index.Titles[e.Publication()]
		if host := index.Sites[e.Publication()]; index.Held[host] {
			out[i].Icon = host
		}
	}
	return out
}

// iconHost is what a host /icon is asked for may be: a dotted name, so no
// parameter reaches the store as a path.
var iconHost = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`)

// icon is GET /icon?host=, a held icon's bytes. An icon is a public site's
// own image, read with no credential and keyed by host, and says nothing of
// any document, so it is answered to whoever the listener lets in, without
// asking List: a page draws a dozen, and each would be a List. It is served
// as the raster type Icons vouches for, never sniffed, under a CSP that
// lets it run nothing even opened on its own.
func (p *Page) icon(w http.ResponseWriter, r *http.Request) {
	host := r.URL.Query().Get("host")
	if p.icons == nil || !iconHost.MatchString(host) {
		http.NotFound(w, r)
		return
	}
	icon, found, err := p.icons.Icon(r.Context(), host)
	switch {
	case err != nil:
		p.fail(w, r, err)
		return
	case !found:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", icon.MediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(icon.Data)
}

// Publication is the feed a feed entry was captured from, empty for anything
// else.
func (e Entry) Publication() string {
	rest, ok := strings.CutPrefix(e.Locator, "feeds/")
	if !ok {
		return ""
	}
	name, _, _ := strings.Cut(rest, "/")
	return name
}

// PublicationLabel is a feed entry's publication as a reader is shown it:
// the title its feed gave itself, else the name config.toml gave it.
func (e Entry) PublicationLabel() string { return cmp.Or(e.PublicationTitle, e.Publication()) }

// PublicationBadge is a feed entry's publication as its one badge draws it,
// nil for anything else.
func (e Entry) PublicationBadge() *publication {
	if e.Source != "feed" || e.Publication() == "" {
		return nil
	}
	return &publication{Name: e.Publication(), Label: e.PublicationLabel(), Icon: e.Icon}
}

// publication is a feed entry's publication as its badge draws it, with
// its site's Icon and the Label a reader reads (PublicationLabel).
type publication struct {
	Name  string
	Label string
	Icon  string
}

// A feed entry is sorted under at most one topic, by a model, at capture:
// Topics hands the page each sorting under the current list, which the page
// draws as an inference and narrows /feeds by. An entry it holds none for is
// not yet sorted, never counted as under none.

// Topics are the feed entries' sortings by locator (WithTopics).
type Topics interface {
	Topics(ctx context.Context) (map[string]TopicSorting, error)
}

// TopicSorting is one entry's: Topic a Topic's Name, empty for none, and the
// model that sorted it.
type TopicSorting struct{ Topic, Model string }

// Topic is one topic of the closed list: the slug /feeds narrows by, the
// label a reader sees, and the glyph and colour it is told apart by, Colour
// one of topicColours.
type Topic struct{ Name, Label, Icon, Colour string }

// topicColours are the colours the page's sheet draws a topic in, each a
// .topic-<colour> rule over one of the sheet's grounds and its ink.
var topicColours = []string{"ok", "brand", "running", "failed", "warn", "muted", "accent"}

// IsTopicColour reports whether the page's sheet draws a topic in colour.
func IsTopicColour(colour string) bool { return slices.Contains(topicColours, colour) }

// WithTopics draws each feed entry's topic from topics, list being every
// topic in the order /feeds offers them.
func (p *Page) WithTopics(topics Topics, list []Topic) *Page {
	p.topics, p.topicList = topics, list
	return p
}

// withTopics is entries with each feed entry's sorting set. A failed read is
// logged and sorts none: the entries are what a reader came for.
func (p *Page) withTopics(ctx context.Context, entries []Entry) []Entry {
	if p.topics == nil {
		return entries
	}
	sortings, err := p.topics.Topics(ctx)
	if err != nil {
		p.logger.WarnContext(ctx, "corpus page: the feed topics could not be read", "err", err)
		return entries
	}
	out := slices.Clone(entries)
	for i, e := range out {
		s, ok := sortings[e.Locator]
		if e.Source != "feed" || !ok {
			continue
		}
		out[i].Sorted, out[i].TopicModel = true, s.Model
		for _, t := range p.topicList {
			if t.Name == s.Topic {
				out[i].Topic = &t
			}
		}
	}
	return out
}

// The topic parameter's two values beside a topic's name.
const (
	topicNone     = "none"
	topicUnsorted = "unsorted"
)

func topicOf(e Entry) string {
	switch {
	case !e.Sorted:
		return topicUnsorted
	case e.Topic == nil:
		return topicNone
	}
	return e.Topic.Name
}
