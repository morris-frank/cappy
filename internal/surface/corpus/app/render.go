package app

import (
	"bytes"
	"html"
	"html/template"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"

	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/web"
	queryapp "github.com/morris-frank/cappy/internal/query/app"
)

var (
	markdown = goldmark.New(goldmark.WithExtensions(extension.GFM))
	// sanitize is the one thing that makes rendered markdown safe to draw: a
	// document is whatever its source said, so its HTML is never trusted, and
	// goldmark's own omission of raw HTML is not relied on.
	sanitize = bluemonday.UGCPolicy()
	// titleMarkup is what a title may draw of its own markup, as a paper's
	// feed writes a gene in italics: emphasis, sub- and superscript, nothing
	// else, any other tag's words kept as text.
	titleMarkup = bluemonday.NewPolicy().AllowElements("i", "em", "b", "strong", "sub", "sup")
)

// inlineTitle is title drawn with its own emphasis (titleMarkup), "A natural
// allele of <i>TaSCE1-A1</i>" in italics rather than as tags.
func inlineTitle(title string) template.HTML {
	return template.HTML(titleMarkup.Sanitize(title)) //nolint:gosec // sanitized by bluemonday on this line
}

// RowHeading, HeadingHTML: a row's, a hit's and a passage's title as drawn.
func (e Entry) RowHeading() template.HTML    { return inlineTitle(e.RowTitle()) }
func (h Hit) HeadingHTML() template.HTML     { return inlineTitle(h.Heading()) }
func (p Passage) HeadingHTML() template.HTML { return inlineTitle(p.Heading()) }

// renderMarkdown draws a document's markdown as sanitized HTML. The markdown
// stays the canonical form, which /download hands over; this is a reading,
// and its YAML frontmatter, the sidebar's to draw, is left out of it.
func renderMarkdown(source string) (template.HTML, error) {
	return convert(withoutFrontmatter(source))
}

func convert(body string) (template.HTML, error) {
	var out bytes.Buffer
	if err := markdown.Convert([]byte(body), &out); err != nil {
		return "", err
	}
	safe := sanitize.SanitizeBytes(bareLinks.ReplaceAllFunc(out.Bytes(), shortLink))
	return template.HTML(stampedHeadings.ReplaceAllFunc(safe, prettyStamp)), nil //nolint:gosec // sanitized by bluemonday a line above; prettyStamp writes only a parsed instant
}

// stampedHeadings are headings ending in a capture note's instant, "## Ada,
// 2026-06-20 07:15:02 UTC" (note.CaptureNote's), which the markdown keeps; a
// sender that is an address is drawn linked (GFM's linkify).
var stampedHeadings = regexp.MustCompile(`(<h[2-6][^>]*>(?:[^<]|<a [^>]*>[^<]*</a>)*, )(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d [A-Z]{2,5})(</h[2-6]>)`)

// prettyStamp draws a stamped heading's instant as the "date" partial does.
func prettyStamp(heading []byte) []byte {
	m := stampedHeadings.FindSubmatch(heading)
	at, err := time.Parse("2006-01-02 15:04:05 MST", string(m[2]))
	if err != nil {
		return heading
	}
	at = at.UTC()
	stamp := `<time class="num" datetime="` + at.Format(time.RFC3339) + `" title="` + at.Format("2006-01-02 15:04 UTC") + `">` + web.PrettyDate(at, true, time.Now()) + `</time>`
	return slices.Concat(m[1], []byte(stamp), m[3])
}

// speakerLines are a transcript turn's speaker, `**name** · start–end` or
// untimed `**name**` on a line of its own (note.go's turn grammar), as convert
// draws them, an address among them linked (GFM's linkify).
var (
	speakerLines = regexp.MustCompile(`<p><strong>((?:[^<]|<a [^>]*>[^<]*</a>)+)</strong>( · |\n)`)
	tags         = regexp.MustCompile(`<[^>]*>`)
)

// colourSpeakers draws each turn's speaker in the colour their name gives
// them (web.SpeakerColour), the same as on the attendee list.
func colourSpeakers(rendered template.HTML) template.HTML {
	return template.HTML(speakerLines.ReplaceAllStringFunc(string(rendered), func(line string) string { //nolint:gosec // sanitized by convert; adds only a colour formatted by web.SpeakerColour
		m := speakerLines.FindStringSubmatch(line)
		name := html.UnescapeString(tags.ReplaceAllString(m[1], ""))
		return `<p><strong class="speaker" style="color:` + string(web.SpeakerColour(name)) + `">` + m[1] + `</strong>` + m[2]
	}))
}

// bareLinks are links whose words are their address, a bare URL in a body.
var bareLinks = regexp.MustCompile(`<a href="(https?://[^"]+)">(https?://[^<]+)</a>`)

// shortLink draws a bare link's words as shortURL does, its address kept.
func shortLink(link []byte) []byte {
	m := bareLinks.FindSubmatch(link)
	href := html.UnescapeString(string(m[1]))
	if href != html.UnescapeString(string(m[2])) {
		return link
	}
	return []byte(`<a href="` + string(m[1]) + `">` + html.EscapeString(shortURL(href)) + `</a>`)
}

// withoutFrontmatter is source after a leading "---" block; one never closed
// is not frontmatter, so source is drawn whole rather than lose its words.
func withoutFrontmatter(source string) string {
	first, rest, ok := strings.Cut(source, "\n")
	if !ok || strings.TrimSpace(first) != "---" {
		return source
	}
	for at := 0; at < len(rest); {
		line, after, _ := strings.Cut(rest[at:], "\n")
		if strings.TrimSpace(line) == "---" {
			return rest[len(rest)-len(after):]
		}
		at += len(line) + 1
	}
	return source
}

// field is one thing a document says about itself beside its words, as its
// frontmatter or the list under its title states it: Items a list's values
// one by one, Value them joined. Facets are the values a reader can follow to
// the listing filtered by each (facetsOf).
type field struct {
	Name, Value string
	Items       []string
	Facets      []facet
	// names are the Slack members a note's participants are drawn by (slackFacets).
	names map[string]string
}

// facet is one value of a field drawn as a link to its listing, filtered by it.
type facet struct{ Label, Href string }

// property is one row of a document's Record aside, every kind's in the one
// order propertyOrder sets. Field is a frontmatter field's row, drawn as the
// field says; any other row the page draws from what a meeting, session or
// feed entry holds, as Draw names, from Value, linked to Href where set.
type property struct {
	Key, Label, Draw, Value, Href, Title string
	Field                                *field
}

// propertyOrder is every kind's aside in one order, by key, in groups: the
// source, the date, the people, where it lives, the facets it is filed
// under, its measures, its identifiers, then what a reader can do with it.
// A key it does not name falls after all of them, in the document's order.
// A session's own rows are the one exception, in sessionProperties' order.
var propertyOrder = []string{
	"source", "via", "sourceKind", "state",
	"date", "occurredAt",
	"participants", "authors", "owner",
	"repository", "channel", "publication", "server", "collections", "link", "sourceUrl", "url",
	"agent", "model", "itemType", "topic", "tags",
	"turns", "size", "threadHeld",
	"doi", "isbn", "issn", "pmid", "zotero", "session", "locator",
	"citation",
}

// properties is rows and a row for each of fields, in propertyOrder.
func properties(rows []property, fields []field) []property {
	for i := range fields {
		rows = append(rows, property{Key: fields[i].Name, Label: fields[i].Label(), Field: &fields[i]})
	}
	rank := func(p property) int {
		if i := slices.Index(propertyOrder, p.Key); i >= 0 {
			return i
		}
		return len(propertyOrder)
	}
	slices.SortStableFunc(rows, func(a, b property) int { return rank(a) - rank(b) })
	return rows
}

// githubTree is where repository's branch is browsed on GitHub, "" where
// repository names no GitHub repository: a github.com URL or SSH remote, or
// a bare "org/repo". A bare directory name, as most sessions record, names
// no remote, and none is guessed.
func githubTree(repository, branch string) string {
	repo := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(repository), "/"), ".git")
	for _, prefix := range []string{"https://github.com/", "http://github.com/", "ssh://git@github.com/", "github.com/", "git@github.com:"} {
		if rest, ok := strings.CutPrefix(repo, prefix); ok {
			repo = rest
			break
		}
	}
	org, name, ok := strings.Cut(repo, "/")
	if !ok || org == "" || name == "" || strings.ContainsAny(org, ":.~ ") || strings.ContainsAny(name, "/:~ ") {
		return ""
	}
	href := "https://github.com/" + url.PathEscape(org) + "/" + url.PathEscape(name)
	if branch == "" {
		return href
	}
	segments := strings.Split(branch, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return href + "/tree/" + strings.Join(segments, "/")
}

// facetFields are the frontmatter keys a cited item's page links, each to
// the filter field matching it (fieldMatches).
var facetFields = map[string]string{"tags": "tag", "collections": "collection", "itemType": "type", "publication": "publication"}

// facetsOf links each of fields' filterable values to listing, the page that
// lists the document's source, filtered by that value.
func facetsOf(fields []field, listing string) {
	for i, f := range fields {
		filterField, ok := facetFields[f.Name]
		if !ok {
			continue
		}
		values := f.Items
		if values == nil {
			values = []string{f.Value}
		}
		for _, v := range values {
			label := v
			if f.Name == "itemType" {
				label = humanType(v)
			}
			query := queryapp.Term{Field: filterField, Value: v}.String()
			fields[i].Facets = append(fields[i].Facets, facet{Label: label, Href: "/" + listing + "?" + url.Values{"query": {query}}.Encode()})
		}
	}
}

// humanType is a Zotero item type in words, "journalArticle" as "Journal article".
func humanType(itemType string) string {
	var b strings.Builder
	for i, r := range itemType {
		switch {
		case i == 0:
			b.WriteRune(unicode.ToUpper(r))
		case unicode.IsUpper(r):
			b.WriteByte(' ')
			b.WriteRune(unicode.ToLower(r))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// fieldLabels are the frontmatter keys an aside names otherwise than by
// splitting their camel case (Label).
var fieldLabels = map[string]string{
	"occurredAt": "Date", "sourceUrl": "Link", "url": "Link", "itemType": "Type",
	"doi": "DOI", "isbn": "ISBN", "issn": "ISSN", "pmid": "PMID", "threadHeld": "Messages held",
}

// Label is the field's name as an aside heads it: "occurredAt" as "Date",
// any other key split at its capitals and capitalised, "dateAdded" as "Date
// added". The name itself is what the markdown keeps.
func (f field) Label() string {
	if label, ok := fieldLabels[f.Name]; ok {
		return label
	}
	runes := []rune(f.Name)
	var b strings.Builder
	for i, r := range runes {
		switch {
		case i == 0:
			r = unicode.ToUpper(r)
		case unicode.IsUpper(r) && unicode.IsLower(runes[i-1]):
			b.WriteByte(' ')
			if i+1 == len(runes) || !unicode.IsUpper(runes[i+1]) {
				r = unicode.ToLower(r)
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Notes are a notes field's values, each its markdown drawn as sanitized
// HTML; one the converter refuses is drawn as its words.
func (f field) Notes() []template.HTML {
	values := f.Items
	if values == nil {
		values = []string{f.Value}
	}
	out := make([]template.HTML, 0, len(values))
	for _, note := range values {
		rendered, err := convert(note)
		if err != nil {
			rendered = template.HTML(template.HTMLEscapeString(note)) //nolint:gosec // escaped on this line
		}
		out = append(out, rendered)
	}
	return out
}

// Short is a link field's address as a reader scans it (shortURL).
func (f field) Short() string { return shortURL(f.Value) }

// shortURL is an address as a reader scans it, wherever one is drawn: its
// host, without "www.", and its path, only the last segment of a long one,
// itself cut to its first words where it is long (a Google News article's
// is two hundred characters). The whole address is the link's title.
func shortURL(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return address
	}
	short := strings.TrimSuffix(strings.TrimPrefix(u.Host, "www.")+u.Path, "/")
	if len([]rune(short)) <= 32 {
		return short
	}
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	last := []rune(segments[len(segments)-1])
	if len(last) > 24 {
		last = append(last[:20:20], '…')
	}
	return strings.TrimPrefix(u.Host, "www.") + "/…/" + string(last)
}

// bareURL reports whether text is one http(s) address and nothing else.
func bareURL(text string) bool {
	u, err := url.Parse(text)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && !strings.ContainsAny(text, " \t\n")
}

// Identifier is a field naming one thing exactly, drawn to copy, never to
// follow: a DOI is the DOI itself, not a link to a resolver.
func (f field) Identifier() bool {
	switch f.Name {
	case "doi", "zotero", "session", "citation":
		return true
	}
	return false
}

// People is a capture note's participants, each a name its listing filters
// by (Entry.Participants) and the name it is drawn as (slackPerson), nil for
// any other field, once each in the order first listed: a HubSpot note lists
// a sender once per message it sent.
func (f field) People() []facet {
	if f.Name != "participants" {
		return nil
	}
	var people []facet
	for _, p := range strings.Split(f.Value, "; ") {
		if !slices.ContainsFunc(people, func(seen facet) bool { return seen.Href == p }) {
			people = append(people, facet{Label: slackPerson(p, f.names), Href: p})
		}
	}
	return people
}

// Link is a field whose value is an address to follow.
func (f field) Link() bool {
	return strings.HasPrefix(f.Value, "https://") || strings.HasPrefix(f.Value, "http://")
}

// Dated is a field whose value is an RFC 3339 instant or a day, drawn as
// the "date" partial draws one; any other value is drawn as written.
func (f field) Dated() bool {
	_, instant := time.Parse(time.RFC3339, f.Value)
	_, day := time.Parse(time.DateOnly, f.Value)
	return instant == nil || day == nil
}

// split is a document's markdown as its page draws it: the body without the
// frontmatter, the title heading the page already names, or the list of
// fields under it, and those fields, for the sidebar. The markdown itself is
// untouched; /download and the copy button hand it over whole.
func split(source string) (string, []field) {
	var fields []field
	body := withoutFrontmatter(source)
	if body != source {
		fields = frontmatter(source[:len(source)-len(body)])
	}
	lines := strings.Split(strings.TrimLeft(body, "\n"), "\n")
	if len(lines) > 0 && lines[0] != "" && okf.TrimFence(lines[0]) == "" {
		lines = lines[1:]
	}
	if len(lines) > 0 && strings.HasPrefix(lines[0], "# ") {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 {
		match := headerField.FindStringSubmatch(lines[0])
		if match == nil {
			break
		}
		fields = append(fields, field{Name: match[1], Value: match[2]})
		lines = lines[1:]
	}
	return strings.Join(lines, "\n"), fields
}

// cutSummary is a meeting body's "## Summary" section, which its note writes
// first and only where the source carried one, and the transcript after it:
// the section ends at the first turn's "**speaker**" line, or the note's
// saying it holds no transcript.
func cutSummary(body string) (summary, rest string) {
	after, ok := strings.CutPrefix(body, "## Summary\n")
	if !ok {
		return "", body
	}
	if at := afterSummary.FindStringIndex(after); at != nil {
		return after[:at[0]], after[at[0]:]
	}
	return after, ""
}

var afterSummary = regexp.MustCompile(`(?m)^(?:\*\*[^*\n]+\*\*(?: · \S+)?$|No transcript captured |This meeting was imported )`)

var headerField = regexp.MustCompile(`^- \*\*([^*]+):\*\* (.+)$`)

// frontmatter reads the flat YAML a document's frontmatter holds: a value per
// key, JSON-quoted or bare, or a list of them, joined, for every key sidebarKey
// allows.
func frontmatter(block string) []field {
	var fields []field
	for _, line := range strings.Split(block, "\n") {
		if item, ok := strings.CutPrefix(line, "  - "); ok && len(fields) > 0 {
			last := &fields[len(fields)-1]
			if last.Name == "" {
				continue
			}
			if last.Value != "" {
				last.Value += "; "
			}
			last.Value += unquote(item)
			last.Items = append(last.Items, unquote(item))
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(name, " ") {
			continue
		}
		if !sidebarKey(name) {
			// Nameless, so a list under it joins no field and it is dropped.
			fields = append(fields, field{})
			continue
		}
		fields = append(fields, field{Name: name, Value: unquote(strings.TrimSpace(value))})
	}
	return slices.DeleteFunc(fields, func(f field) bool { return f.Name == "" || f.Value == "" })
}

// sidebarKey reports whether a frontmatter key is the sidebar's to draw: not the
// title the page already names, the locator (drawn from the document itself as
// its id chip, not from what a note says it is), nor the
// keys every publish note carries — its type, provenance and seal — which say
// what kind of note this is and nothing about the document.
func sidebarKey(key string) bool {
	switch key {
	case "title", "locator", "type", "modified":
		// Modified is a reference record's last edit, a technicality beside
		// its Date; the download keeps it.
		return false
	}
	return !strings.HasPrefix(key, "mario") && !strings.HasPrefix(key, "cappy")
}

func unquote(value string) string {
	if unquoted, err := strconv.Unquote(value); err == nil {
		return unquoted
	}
	return value
}

// mathSpan is one TeX span an article's markdown holds, $…$ inline or $$…$$
// displayed.
type mathSpan struct {
	TeX     string
	Display bool
}

// convertWithMath is convert with each TeX span kept out of the markdown,
// which would read its backslashes, underscores and asterisks as its own, and
// drawn as its source in a span of class "math" for page.js to typeset; ok is
// whether there was any. A span is never read inside code.
func convertWithMath(body string) (rendered template.HTML, ok bool, err error) {
	held, spans := holdMath(body)
	if rendered, err = convert(held); err != nil || len(spans) == 0 {
		return rendered, false, err
	}
	out := string(rendered)
	for i, m := range spans {
		class := "math"
		if m.Display {
			class = "math math-display"
		}
		// The converter writes "&gt;" in TeX as markdown reads it, ">", and
		// page.js hands KaTeX the span's text, so it is decoded once here.
		tex := template.HTMLEscapeString(html.UnescapeString(m.TeX))
		out = strings.Replace(out, mathMark(i), `<span class="`+class+`">`+tex+`</span>`, 1)
	}
	return template.HTML(out), true, nil //nolint:gosec // convert's sanitized HTML, and each span's TeX escaped two lines above
}

// mathMark is the placeholder the i'th span stands as through the markdown:
// letters and digits alone, which no markdown rule reads.
func mathMark(i int) string { return "MARIOMATH" + strconv.Itoa(i) + "X" }

// holdMath is body with each TeX span outside code replaced by its mark: a
// $$ line to the next $$ line, $$…$$ within a line, and $…$ whose opening $ is
// followed by and closing $ preceded by a non-space, and not followed by a
// digit, so "$5 and $10" is two prices.
func holdMath(body string) (string, []mathSpan) {
	var spans []mathSpan
	hold := func(tex string, display bool) string {
		spans = append(spans, mathSpan{TeX: tex, Display: display})
		return mathMark(len(spans) - 1)
	}
	lines := strings.Split(body, "\n")
	var out []string
	fenced := false
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fenced = !fenced
		case fenced:
		case trimmed == "$$":
			end := slices.IndexFunc(lines[i+1:], func(l string) bool { return strings.TrimSpace(l) == "$$" })
			if end >= 0 {
				out = append(out, hold(strings.Join(lines[i+1:i+1+end], "\n"), true))
				i += end + 1
				continue
			}
		default:
			line = holdInline(line, hold)
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n"), spans
}

// holdInline is line with its $$…$$ and $…$ spans held, skipping code spans.
func holdInline(line string, hold func(string, bool) string) string {
	var b strings.Builder
	for i := 0; i < len(line); {
		switch c := line[i]; {
		case c == '`':
			run := i
			for run < len(line) && line[run] == '`' {
				run++
			}
			fence := line[i:run]
			end := strings.Index(line[run:], fence)
			if end < 0 {
				b.WriteString(line[i:])
				return b.String()
			}
			b.WriteString(line[i : run+end+len(fence)])
			i = run + end + len(fence)
		case c == '\\' && i+1 < len(line):
			b.WriteString(line[i : i+2])
			i += 2
		case strings.HasPrefix(line[i:], "$$"):
			end := strings.Index(line[i+2:], "$$")
			if end <= 0 {
				b.WriteString("$$")
				i += 2
				continue
			}
			b.WriteString(hold(line[i+2:i+2+end], true))
			i += 2 + end + 2
		case c == '$':
			end := closingDollar(line, i+1)
			if end < 0 {
				b.WriteByte(c)
				i++
				continue
			}
			b.WriteString(hold(line[i+1:end], false))
			i = end + 1
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// closingDollar is the index of the $ closing an inline span opened just
// before from, -1 where none does.
func closingDollar(line string, from int) int {
	if from >= len(line) || line[from] == ' ' || line[from] == '\t' {
		return -1
	}
	for j := from + 1; j < len(line); j++ {
		switch line[j] {
		case '\\':
			j++
		case '$':
			if line[j-1] == ' ' || line[j-1] == '\t' || j+1 < len(line) && line[j+1] >= '0' && line[j+1] <= '9' {
				continue
			}
			return j
		}
	}
	return -1
}
