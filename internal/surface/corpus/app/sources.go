package app

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// navOf is the corpus nav's entries: Meetings first, then one per source
// among entries — every document type the reader holds — each with its glyph,
// its count and how fresh its newest document is. Every number is counted
// from entries, what List returned, so it reads and grants nothing itself;
// listed false is a List that did not answer, its counts unknown, never 0.
func navOf(entries []Entry, listed bool, here string, today time.Time) []web.Link {
	type tally struct {
		label, href, newest string
		total               int
	}
	meetings := &tally{label: "Meetings", href: "meetings"}
	bySource := map[string]*tally{}
	var sources []string
	for _, entry := range entries {
		t := meetings
		if viewOf(entry.Source, entry.Locator) != "meetings" {
			if t = bySource[entry.Source]; t == nil {
				t = &tally{label: entry.SourceLabel(), href: sourceHref(entry.Source)}
				bySource[entry.Source] = t
				sources = append(sources, entry.Source)
			}
		}
		t.total++
		if day := catalogDay(entry); dayOK(day) && day > t.newest {
			t.newest = day
		}
	}
	slices.SortFunc(sources, func(a, b string) int {
		if i, j := rank(a), rank(b); i != j {
			return i - j
		}
		return strings.Compare(a, b)
	})
	link := func(glyph string, t *tally) web.Link {
		l := web.Link{Label: t.label, Href: t.href, Glyph: glyph, Count: web.UnknownCount}
		if listed {
			l.Count = strconv.Itoa(t.total)
			if t.total > 0 { // an empty entry has nothing to date
				l.Meta = freshness(t.newest, today)
			}
			l.Title = strconv.Itoa(t.total) + " you may read"
			if t.newest != "" {
				l.Title += ", newest " + t.newest
			}
		}
		if t.href == here {
			l.Current = web.CurrentPage
		}
		return l
	}
	links := []web.Link{link("meetings", meetings)}
	for _, source := range sources {
		links = append(links, link(source, bySource[source]))
	}
	return links
}

// sourceHref is a source's listing: literature and the feeds keep the
// sections they always had, any other source is at its own name.
func sourceHref(source string) string {
	if source == "feed" {
		return "feeds"
	}
	return source
}

// freshness is how long ago day was, "undated" where no day is held: unknown
// is drawn as such, the word a row's date uses, never as absence.
func freshness(day string, today time.Time) string {
	at, err := time.Parse(time.DateOnly, day)
	if err != nil {
		return "undated"
	}
	switch days := int(today.UTC().Truncate(24*time.Hour).Sub(at).Hours() / 24); {
	case days <= 0:
		return "today"
	case days < 60:
		return strconv.Itoa(days) + "d ago"
	default:
		return day
	}
}

func dayOK(day string) bool {
	_, err := time.Parse(time.DateOnly, day)
	return err == nil
}

// sourceOrder places the nav's sources, a source it does not name after
// them alphabetically; sourceLabels names them, any other by its source.
var (
	sourceOrder  = []string{"sessions", "zotero", "literature", "feed", "hubspot", "slack", "link"}
	sourceLabels = map[string]string{
		"slack": "Slack", "zotero": "Zotero", "link": "Links", "sessions": "Sessions", "hubspot": "HubSpot", "literature": "Literature", "feed": "Feeds",
		// A meeting's capture names where it came from (meeting.schema.json's sources).
		"teams": "Teams", "onedrive": "OneDrive", "jamie": "Jamie", "local-file": "Local file",
	}
)

// catalogDay is the day entry is counted on: its Date, else a paper's
// publication day, else the day a Zotero item was added to the library,
// whose publication date is often only a year.
func catalogDay(entry Entry) string {
	if dated(entry) || entry.Citation == nil {
		return entry.Date
	}
	if _, err := time.Parse(time.DateOnly, entry.Citation.Published); err == nil {
		return entry.Citation.Published
	}
	if !entry.Citation.Added.IsZero() {
		return entry.Citation.Added.UTC().Format(time.DateOnly)
	}
	return entry.Date
}

// SourceLabel is the entry's source as the catalogue names it, any other by
// its source: what a record's row draws as where it came from.
func (e Entry) SourceLabel() string {
	if label, named := sourceLabels[e.Source]; named {
		return label
	}
	return e.Source
}

// SourceLabels is every source label the entry draws: its Source, a
// meeting's other sources, and the origin its transcript's filer recorded,
// each once, in that order.
func (e Entry) SourceLabels() []string {
	labels := []string{e.Source}
	for _, label := range append(slices.Clone(e.Sources), e.Origin) {
		if label != "" && !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	return labels
}

func rank(source string) int {
	if i := slices.Index(sourceOrder, source); i >= 0 {
		return i
	}
	return len(sourceOrder)
}
