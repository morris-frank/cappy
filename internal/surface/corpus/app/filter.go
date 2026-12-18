package app

import (
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	queryapp "github.com/morris-frank/cappy/internal/query/app"
)

// filter narrows what List answered: to one participant and one source, each
// an optional parameter, and by the field tokens the search box's line holds
// under the filter grammar (internal/query/app's Parse), each a document's
// metadata — participant, source, kind, a reference's tag, collection, type or
// publication, and an after:/before: date range.
// Like narrow it only removes: a token is matched against nothing List did
// not answer, so a reader is never matched against a value only a document
// MayRead denies them carries. Each narrowing is drawn as a chip of its
// field's property, one with the Filter menu's (menus.go).
//
// A parameter is a deep link's, the whole value the dropdowns it replaced
// once offered, so it keeps a document naming exactly it, as it always has;
// a typed token matches as the grammar says, queryapp.Fuzzy, as the
// discovery route's suggestions do.
type filter struct {
	Participant, Source string
	// everyone is a participant asked as inputAny: none narrows, an opening
	// participant (ownMeetings) cleared, and a calendar link carries it on so
	// it stays cleared.
	everyone bool
	// fields are the line's field tokens that narrow, in its order.
	fields []queryapp.Term
	// phrases are the line's quoted free terms, which a passage found by
	// meaning must hold (holding).
	phrases []string
	// Refused are the tokens that narrow nothing, each said in words.
	Refused []string
	// parsed is the line as read, which a chip takes a field's tokens from.
	parsed queryapp.Parsed
}

// lineWithout is the line typed back with every term of fields left out,
// each other term, an unknown one too, as the reader typed it.
func (f filter) lineWithout(fields []string) string {
	var tokens []string
	for _, term := range f.parsed.Terms {
		if term.Field == "" || !slices.Contains(fields, term.Field) {
			tokens = append(tokens, term.String())
		}
	}
	for _, term := range f.parsed.Unknown {
		tokens = append(tokens, term.String())
	}
	return strings.Join(tokens, " ")
}

// FieldSyntax is one field the query line accepts, as the page's syntax help
// lists it: the field, an example the line takes, and what it narrows by.
type FieldSyntax struct{ Field, Example, Says string }

// filterSyntax is the line's one field list: discoveryFields, and a date
// range's two bounds. The parser's map, the palette's fields, a refusal's
// words and the syntax help are each read from it, so none can drift.
var filterSyntax = []FieldSyntax{
	{"participant", "participant:jane", "someone who attended or wrote it"},
	{"source", "source:literature", "where it was captured from"},
	{"kind", "kind:meetings", "the section it is listed under, meetings, inbox, library, literature or feeds"},
	{"tag", "tag:drought", "a Zotero tag on the reference"},
	{"collection", `collection:"Yield risk model"`, "a Zotero collection holding the reference"},
	{"type", "type:journalArticle", "the reference's Zotero item type"},
	{"publication", `publication:"Open Journal of Statistics"`, "the journal or publisher the reference appeared in"},
	{"after", "after:2026-10-01", "dated on or after that day"},
	{"before", "before:2026-11-01", "dated before that day"},
}

// filterFields are the field names the line accepts, each its own canonical
// name, from filterSyntax.
var filterFields = func() map[string]string {
	fields := make(map[string]string, len(filterSyntax))
	for _, f := range filterSyntax {
		fields[f.Field] = f.Field
	}
	return fields
}()

// filterFieldWords is the fields in words, "participant, source, kind, after or before".
func filterFieldWords() string {
	names := make([]string, len(filterSyntax))
	for i, f := range filterSyntax {
		names[i] = f.Field
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// filterOf reads r's filter and the free text its line searches for. The
// text is the line itself where it is nothing but words, so a search with no
// token asks exactly what it asked before the grammar read it; otherwise it
// is the line's free terms, each a word or a phrase, in order and as typed,
// a phrase still quoted.
func filterOf(r *http.Request) (filter, string) {
	q := r.URL.Query()
	f := filter{Participant: strings.TrimSpace(q.Get("participant")), Source: strings.TrimSpace(q.Get("source"))}
	if f.Participant == inputAny {
		f.Participant, f.everyone = "", true
	}
	line := strings.TrimSpace(q.Get("query"))
	parsed := queryapp.Parse(line, filterFields)
	f.parsed = parsed
	for _, unknown := range parsed.Unknown {
		f.Refused = append(f.Refused, unknown.String()+": "+unknown.Field+" is not a field here, so it narrows nothing; a field is "+filterFieldWords())
	}
	var words []string
	plain := len(parsed.Unknown) == 0
	for _, term := range parsed.Terms {
		switch {
		case term.Field == "" && term.Negated:
			plain = false
			f.Refused = append(f.Refused, term.String()+": a search finds words and excludes none, so it narrows nothing")
		case term.Field == "":
			words = append(words, term.String())
			if term.Quoted {
				f.phrases = append(f.phrases, term.Value)
			}
		case term.Field == "after" || term.Field == "before":
			plain = false
			if said := refusedBound(term); said != "" {
				f.Refused = append(f.Refused, term.String()+": "+said+", so it narrows nothing")
				continue
			}
			f.fields = append(f.fields, term)
		default:
			plain = false
			f.fields = append(f.fields, term)
		}
	}
	if plain {
		return f, line
	}
	return f, strings.Join(words, " ")
}

// refusedBound is why a date bound narrows nothing, "" where it does.
func refusedBound(term queryapp.Term) string {
	if term.Negated {
		return "a date bound is not negated: write the other bound"
	}
	if _, err := time.Parse(time.DateOnly, term.Value); err != nil {
		return "a date is YYYY-MM-DD"
	}
	return ""
}

func (f filter) set() bool { return f.Participant != "" || f.Source != "" || len(f.fields) > 0 }

// Line is the line's narrowing tokens typed back, for a link or a form to
// carry the filter on; it holds no free text, which narrows nothing.
func (f filter) Line() string {
	tokens := make([]string, len(f.fields))
	for i, term := range f.fields {
		tokens[i] = term.String()
	}
	return strings.Join(tokens, " ")
}

// names is whether entry names person, as an attendee or otherwise.
func (e Entry) names(person string) bool {
	return slices.Contains(e.Participants, person) || slices.Contains(e.Others, person)
}

func (f filter) keeps(entry Entry) bool {
	if f.Source != "" && entry.Source != f.Source ||
		f.Participant != "" && !entry.names(f.Participant) {
		return false
	}
	for _, term := range f.fields {
		if fieldMatches(term, entry) == term.Negated {
			return false
		}
	}
	return true
}

// fieldMatches is whether entry's metadata holds term's value: a participant,
// any of its source labels or its kind as the grammar matches a value, an after: bound on or after
// its day and a before: bound before it, so the two make a half-open range;
// an undated entry is inside no range.
func fieldMatches(term queryapp.Term, entry Entry) bool {
	switch term.Field {
	case "participant":
		if entry.person != nil && slices.Contains(entry.Participants, entry.person(term.Value)) {
			return true
		}
		return slices.ContainsFunc(slices.Concat(entry.Participants, entry.spelled), func(p string) bool { return queryapp.Fuzzy(term.Value, p) })
	case "source":
		return slices.ContainsFunc(entry.SourceLabels(), func(s string) bool { return queryapp.Fuzzy(term.Value, s) })
	case "kind":
		return queryapp.Fuzzy(term.Value, viewOf(entry.Source, entry.Locator))
	case "tag", "collection", "type", "publication":
		return slices.ContainsFunc(citationValues(term.Field, entry.Citation), func(v string) bool { return queryapp.Fuzzy(term.Value, v) })
	}
	day, ok := dayOf(entry)
	if !ok {
		return false
	}
	if term.Field == "after" {
		return day >= term.Value
	}
	return day < term.Value
}

// citationValues are the values a citation holds under a filter field, none
// for an entry without one.
func citationValues(field string, c *Citation) []string {
	if c == nil {
		return nil
	}
	switch field {
	case "tag":
		return c.Tags
	case "collection":
		return c.Collections
	case "type":
		return []string{c.ItemType}
	}
	return []string{c.Publication}
}

// dayOf is entry's day as YYYY-MM-DD, false where its date states none.
func dayOf(entry Entry) (string, bool) {
	if len(entry.Date) < len(time.DateOnly) {
		return "", false
	}
	day := entry.Date[:len(time.DateOnly)]
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		return "", false
	}
	return day, true
}

// apply keeps the entries f keeps, in List's order.
func (f filter) apply(entries []Entry) []Entry {
	if !f.set() {
		return entries
	}
	var kept []Entry
	for _, entry := range entries {
		if f.keeps(entry) {
			kept = append(kept, entry)
		}
	}
	return kept
}

// kept keeps the hits whose document f keeps among entries, in Search's
// order: a hit names no participants, so it is judged by its listing.
func kept[T located](f filter, hits []T, entries []Entry) []T {
	if !f.set() {
		return hits
	}
	keep := map[string]bool{}
	for _, entry := range f.apply(entries) {
		keep[entry.Locator] = true
	}
	var out []T
	for _, hit := range hits {
		if _, locator := hit.at(); keep[locator] {
			out = append(out, hit)
		}
	}
	return out
}

// narrowing is f, and view's kind, as an index applies them beside the
// reader's filter, resolved against entries, what List gave the reader: no
// fewer documents than f and narrow keep, so kept, run after, stays the
// judge. A participant is matched as the grammar matches it against
// Entry.Participants, handles the index does not hold, so it is sent as the
// documents it keeps; a source or kind as the sources of the documents it
// keeps, or for a negated one the sources none of whose documents it keeps;
// a date bound as the latest after and the earliest before.
func (f filter) narrowing(entries []Entry, view string) Narrowing {
	var n Narrowing
	if f.Source != "" {
		n.Sets = append(n.Sets, NarrowSet{Field: NarrowSource, Values: []string{f.Source}})
	}
	if f.Participant != "" {
		n.Sets = append(n.Sets, locatorsWhere(entries, false, func(e Entry) bool { return e.names(f.Participant) }))
	}
	if view != "" {
		n.Sets = append(n.Sets, sourcesWhere(entries, false, func(e Entry) bool { return viewOf(e.Source, e.Locator) == view }))
	}
	for _, term := range f.fields {
		matches := func(e Entry) bool { return fieldMatches(term, e) }
		switch term.Field {
		case "participant", "tag", "collection", "type", "publication":
			n.Sets = append(n.Sets, locatorsWhere(entries, term.Negated, matches))
		case "source", "kind":
			n.Sets = append(n.Sets, sourcesWhere(entries, term.Negated, matches))
		case "after":
			n.After = max(n.After, term.Value)
		case "before":
			if n.Before == "" || term.Value < n.Before {
				n.Before = term.Value
			}
		}
	}
	return n
}

// locatorsWhere is the locators of the entries match keeps, negated or not:
// exactly the documents match keeps, or with negated the documents it does
// not.
func locatorsWhere(entries []Entry, negated bool, match func(Entry) bool) NarrowSet {
	set := NarrowSet{Field: NarrowLocator, Values: []string{}, Negated: negated}
	for _, e := range entries {
		if match(e) {
			set.Values = append(set.Values, e.Locator)
		}
	}
	return set
}

// sourcesWhere is the sources of the entries match keeps, or with negated
// the sources every one of whose entries match keeps: a source is a coarser
// cut than match, so the one keeps every document the other does and the
// other shuts out only sources wholly matched.
func sourcesWhere(entries []Entry, negated bool, match func(Entry) bool) NarrowSet {
	set := NarrowSet{Field: NarrowSource, Values: []string{}, Negated: negated}
	partly := map[string]bool{}
	for _, e := range entries {
		if match(e) != negated {
			partly[e.Source] = true
		}
	}
	for _, e := range entries {
		if match(e) && !slices.Contains(set.Values, e.Source) && (!negated || !partly[e.Source]) {
			set.Values = append(set.Values, e.Source)
		}
	}
	return set
}

// holding keeps the passages holding every phrase, in order, compared as
// folded: a phrase a reader quoted is one they require, and a search by
// meaning answers passages near it that hold none of its words.
func holding(phrases []string, passages []Passage) []Passage {
	if len(phrases) == 0 {
		return passages
	}
	var out []Passage
	for _, p := range passages {
		text := folded(p.Passage)
		if !slices.ContainsFunc(phrases, func(phrase string) bool { return !strings.Contains(text, folded(phrase)) }) {
			out = append(out, p)
		}
	}
	return out
}

// folded is s lowercased, each run of what is neither letter nor digit one
// space, and a space either side, so a phrase is found as words, as
// Meilisearch matches one, never as part of a longer word.
func folded(s string) string {
	var b strings.Builder
	b.WriteByte(' ')
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		case !strings.HasSuffix(b.String(), " "):
			b.WriteByte(' ')
		}
	}
	if !strings.HasSuffix(b.String(), " ") {
		b.WriteByte(' ')
	}
	return b.String()
}
