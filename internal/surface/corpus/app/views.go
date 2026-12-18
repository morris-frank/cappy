package app

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// front is what the index draws with no query: every entry List returned,
// whatever its kind, newest first, a page of frontRows at a time; and, on
// /meetings alone, the calendar.
//
// It classifies and reads nothing more. Every entry it draws is one List
// answered, so what a reader sees is exactly what MayRead, their hides and
// [search] public gave them.
type front struct {
	// Calendar is nil where List returned no meeting.
	Calendar *calendar
	// Recent is the page's rows, of Total; More is the next page's link, ""
	// on the last.
	Recent []Entry
	Total  int
	More   string
}

// frontRows is how many rows one page of the index draws.
const frontRows = 50

// recent orders entries newest first by the day each is listed under
// (catalogDay), undated last in List's order: one list across every kind.
// A day after today, a paper's issue dated ahead of its printing, counts as
// today, so newest is what arrived last, not what is dated furthest out.
func recent(entries []Entry) []Entry {
	today := time.Now().UTC().Format(time.DateOnly)
	day := func(e Entry) string { return min(catalogDay(e), today) }
	out := slices.Clone(entries)
	slices.SortStableFunc(out, func(a, b Entry) int { return strings.Compare(day(b), day(a)) })
	return out
}

// Glyph is the mark a row starts with: a meeting's recorded origin, else a
// meeting's; anything else's source.
func (e Entry) Glyph() string {
	if viewOf(e.Source, e.Locator) != "meetings" {
		return e.Source
	}
	if e.Origin != "" {
		return e.Origin
	}
	return "meeting"
}

// Mark is the mark a session's row leads with in its Glyph's place: its
// harness maker's (brandOf), "" for any other entry and for a harness cappy
// knows no mark of, whose row keeps its Glyph rather than a guessed mark.
func (e Entry) Mark() string {
	if e.Source != sessionSource {
		return ""
	}
	return brandOf(e.harness())
}

// MarkTitle names the harness whose Mark a row leads with.
func (e Entry) MarkTitle() string { return harnessName(e.harness()) }

// harness is a session's harness as its locator, "<harness>/<id>", names it.
func (e Entry) harness() string {
	harness, _, _ := strings.Cut(e.Locator, "/")
	return harness
}

// RowTitle is the title a row draws: a reference's own where its record
// holds one, else the entry's, exactly as held. A message the source gave no
// subject is titled by its locator (note.subject), which names nothing a
// reader knows it by: it draws its first words instead, "" where it has none.
// A title that is a bare address is drawn short (shortURL), and first words
// lose the emphasis marks their text wrote ("_13. Gaps_" is "13. Gaps"). A
// meeting's title loses the day its listing already draws before it, and one
// that is only a day is drawn as every date is (web.PrettyDate).
func (e Entry) RowTitle() string {
	if e.Citation != nil && e.Citation.Title != "" {
		return e.Citation.Title
	}
	title, words := e.Title, false
	// A subject of rules alone ("————") names nothing either.
	if strings.HasSuffix(e.Title, e.Locator) || e.Locator != "" && !strings.ContainsFunc(e.Title, isWordRune) {
		title, words = e.Excerpt, true
	}
	switch {
	case bareURL(title):
		return shortURL(title)
	case words:
		return firstWords(plainEmphasis(title))
	case viewOf(e.Source, e.Locator) == "meetings":
		if day, err := time.Parse(time.DateOnly, title); err == nil {
			return web.PrettyDate(day, false, time.Now())
		}
		if e.Date != "" {
			return strings.TrimPrefix(title, e.Date+" ")
		}
	}
	return title
}

// emphasis is a run of words a message's text wraps in Slack's or
// markdown's marks, *bold*, _italic_ or ~struck~, the mark after no letter
// so a snake_case name is not one.
var emphasis = []*regexp.Regexp{
	regexp.MustCompile(`(^|[^\pL\pN])\*+([^*\s](?:[^*\n]*[^*\s])?)\*+`),
	regexp.MustCompile(`(^|[^\pL\pN])_+([^_\s](?:[^_\n]*[^_\s])?)_+`),
	regexp.MustCompile(`(^|[^\pL\pN])~+([^~\s](?:[^~\n]*[^~\s])?)~+`),
}

// plainEmphasis is text without its emphasis marks (emphasis), its words kept.
func plainEmphasis(text string) string {
	for _, marks := range emphasis {
		text = marks.ReplaceAllString(text, "${1}${2}")
	}
	return text
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// firstWords is text cut at a word to a row title's length.
func firstWords(text string) string {
	const most = 90
	if runes := []rune(text); len(runes) > most {
		cut := string(runes[:most])
		if at := strings.LastIndex(cut, " "); at > 0 {
			cut = cut[:at]
		}
		return strings.TrimRight(cut, " ,.;:…") + "…"
	}
	return text
}

// RowMeta is a row's one faint fact, read from the record and never
// supplied: a Slack message's channel and sender, a HubSpot message's
// sender, a feed entry's publication, a paper's server, a reference's byline;
// "" where none is held. A meeting's is RowPeople, drawn as a count.
func (e Entry) RowMeta() string {
	switch {
	case e.Source == "slack":
		if e.From == "" {
			return e.ChannelLabel()
		}
		return strings.TrimPrefix(e.ChannelLabel()+" · ", " · ") + slackName(e.From)
	case e.Source == "hubspot":
		return e.From
	case e.Source == "feed":
		return e.PublicationLabel()
	case e.Source == sessionSource:
		return e.sessionMeta()
	case e.Citation != nil && e.Source == "literature":
		return e.Citation.Server
	case e.Citation != nil:
		return e.Citation.Byline()
	}
	return ""
}

// RowPeople is how many attendees a meeting's row counts, 0 for any other kind.
func (e Entry) RowPeople() int {
	if viewOf(e.Source, e.Locator) == "meetings" {
		return len(e.Participants)
	}
	return 0
}

// RowDate is the day a row is ordered by (catalogDay), "" where none is held.
func (e Entry) RowDate() string {
	if day := catalogDay(e); dayOK(day) {
		return day
	}
	return ""
}

// views are the ids a search may be narrowed to, the sections' own.
var views = []string{"meetings", "literature", "feeds", "library", "inbox"}

// viewOf is the one classification behind both the sections and a narrowed
// search: a meeting's locator is its content hash, and no conversation's is;
// a paper is its literature source, a feed entry its feed, a zotero item or
// captured link the library; everything else is the inbox.
func viewOf(source, locator string) string {
	switch {
	case strings.HasPrefix(locator, "sha256:"):
		return "meetings"
	case source == "literature":
		return "literature"
	case source == "feed":
		return "feeds"
	case source == "zotero", source == "link":
		return "library"
	default:
		return "inbox"
	}
}

// located is a hit of either search: the source and locator it is classified
// and filtered by.
type located interface {
	at() (source, locator string)
}

func (h Hit) at() (string, string)     { return h.Source, h.Locator }
func (p Passage) at() (string, string) { return p.Source, p.Locator }

// narrow keeps the hits Search returned that view classifies as its own, in
// Search's order. It only removes: a narrowed search can never answer a hit
// the unnarrowed one did not, and "" is every view.
func narrow[T located](hits []T, view string) []T {
	if view == "" {
		return hits
	}
	var out []T
	for _, hit := range hits {
		if viewOf(hit.at()) == view {
			out = append(out, hit)
		}
	}
	return out
}
