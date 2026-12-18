package app

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/web"
)

// The index is one list across every kind, newest first by the day each is
// listed under — a reference by when it was added — undated last in List's
// order; each row's mark and faint fact read off the record alone.
func TestTheIndexIsOneListNewestFirstAcrossEveryKind(t *testing.T) {
	meeting := Entry{Source: "teams", Title: "standup", Locator: "sha256:aa", Date: "2026-10-28", Participants: []string{"ada@acme.example", "bo@acme.example"}}
	paper := Entry{Source: "literature", Title: "rhizosphere", Locator: "literature/pubmed/1", Date: "2026-10-20", Citation: &Citation{Server: "bioRxiv"}}
	feed := Entry{Source: "feed", Title: "news", Locator: "feeds/Agri-Pulse/1", Date: "2026-10-31"}
	reference := Entry{Source: "zotero", Title: "reference", Locator: "zotero/items/1", Citation: &Citation{Title: "reference", Authors: []string{"Ackerley, Ruth"}, Added: day("2026-10-25")}}
	thread := Entry{Source: "slack", Title: "thread", Locator: "slack/channels/C04/1", ChannelName: "#field (C04)"}
	got := recent([]Entry{thread, paper, reference, meeting, feed})
	if want := []Entry{feed, meeting, reference, paper, thread}; !reflect.DeepEqual(got, want) {
		t.Errorf("recent = %v, want %v", titles(got), titles(want))
	}
	for _, c := range []struct {
		entry             Entry
		glyph, meta, date string
	}{
		{meeting, "meeting", "", "2026-10-28"}, // its count is RowPeople
		{paper, "literature", "bioRxiv", "2026-10-20"},
		{feed, "feed", "Agri-Pulse", "2026-10-31"},
		{reference, "zotero", "Ackerley, Ruth", "2026-10-25"},
		{thread, "slack", "#field", ""},
	} {
		if g, m, d := c.entry.Glyph(), c.entry.RowMeta(), c.entry.RowDate(); g != c.glyph || m != c.meta || d != c.date {
			t.Errorf("%s's row = %q %q %q, want %q %q %q", c.entry.Title, g, m, d, c.glyph, c.meta, c.date)
		}
	}
}

func titles(entries []Entry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Title)
	}
	return out
}

// listedCorpus holds more than it lists: Fetch and Search reach every
// document, List only the listed ones.
type listedCorpus struct {
	fakeCorpus
	listed []Entry
}

func (c *listedCorpus) List(context.Context) ([]Entry, error) { return c.listed, nil }

// The index, and the inbox's listing behind its catalogue entry, draw what List returned
// and nothing else, however much more the corpus could fetch.
func TestNoSectionListsAnEntryListDidNotReturn(t *testing.T) {
	listed := []Entry{
		{Source: "teams", Title: "listed meeting", Locator: "sha256:listed", Date: "2026-10-01"},
		{Source: "slack", Title: "listed thread", Locator: "slack/listed", Excerpt: "listed words"},
	}
	corpus := &listedCorpus{
		fakeCorpus: fakeCorpus{docs: []Document{
			{Source: "teams", Title: "hidden meeting", Locator: "sha256:hidden"},
			{Source: "literature", Title: "hidden paper", Locator: "literature/hidden"},
			{Source: "slack", Title: "hidden thread", Locator: "slack/hidden"},
		}},
		listed: listed,
	}
	page := NewPage(NewAnswers(corpus, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	get := func(target string) string {
		rec := httptest.NewRecorder()
		page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", target, rec.Code)
		}
		return rec.Body.String()
	}
	body, inbox := get("/"), get("/inbox?source=slack")
	if !strings.Contains(body, "listed meeting") || !strings.Contains(body, "listed thread") {
		t.Errorf("the index omits the meeting or the thread, which List returned:\n%s", body)
	}
	if !strings.Contains(inbox, "listed thread") {
		t.Errorf("the inbox's listing omits the thread List returned:\n%s", inbox)
	}
	for _, doc := range corpus.docs {
		if strings.Contains(body+inbox, doc.Title) || strings.Contains(body+inbox, doc.Locator) {
			t.Errorf("a page draws %q, which List did not return", doc.Title)
		}
	}
	for _, empty := range []string{`id="literature"`, `id="feeds"`, `id="zotero"`, `id="captures"`, "Your summary"} {
		if strings.Contains(body, empty) {
			t.Errorf("the index draws %s though nothing readable fills it", empty)
		}
	}
}

// searchPage answers GET target against a corpus holding a meeting, a paper,
// a feed entry, two library documents and an inbox conversation, each
// matching "soil".
func searchPage(t *testing.T, target string) *httptest.ResponseRecorder {
	t.Helper()
	corpus := &fakeCorpus{docs: []Document{
		{Source: "teams", Title: "meeting-hit", Locator: "sha256:aa", Markdown: "soil"},
		{Source: "literature", Title: "paper-hit", Locator: "literature/pubmed/1", Markdown: "soil"},
		{Source: "slack", Title: "slack-hit", Locator: "slack/channels/C1/messages/1", Markdown: "soil"},
		{Source: "feed", Title: "feed-hit", Locator: "feed/x/1", Markdown: "soil"},
		{Source: "zotero", Title: "zotero-hit", Locator: "zotero/items/1", Markdown: "soil"},
	}}
	page := NewPage(NewAnswers(corpus, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
	return rec
}

// Each view narrows a search to what its section would list, and nothing else.
func TestEachViewNarrowsASearchToItsTab(t *testing.T) {
	titles := []string{"meeting-hit", "paper-hit", "slack-hit", "feed-hit", "zotero-hit"}
	for view, want := range map[string][]string{
		"":           titles,
		"meetings":   {"meeting-hit"},
		"literature": {"paper-hit"},
		"feeds":      {"feed-hit"},
		"library":    {"zotero-hit"},
		"inbox":      {"slack-hit"},
	} {
		rec := searchPage(t, "/?query=soil&view="+view)
		if rec.Code != http.StatusOK {
			t.Fatalf("view %q = %d", view, rec.Code)
		}
		var got []string
		for _, title := range titles {
			if strings.Contains(rec.Body.String(), ">"+title+"<") {
				got = append(got, title)
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("view %q draws %v, want %v", view, got, want)
		}
	}
	if rec := searchPage(t, "/?query=soil&view=everything"); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown view = %d, want 400", rec.Code)
	}
}

// A narrowed search is a subset of the unnarrowed one, in its order: narrow
// can only remove a hit Search returned.
func TestANarrowedSearchNeverYieldsAHitTheUnfilteredLacked(t *testing.T) {
	all := []Hit{
		{Source: "slack", Locator: "slack/1"},
		{Source: "teams", Locator: "sha256:aa"},
		{Source: "literature", Locator: "literature/pubmed/1"},
		{Source: "literature", Locator: "sha256:bb"},
		{Source: "feed", Locator: "feed/1"},
	}
	for _, view := range views {
		narrowed := narrow(all, view)
		rest := all
		for _, hit := range narrowed {
			i := slices.IndexFunc(rest, func(h Hit) bool { return h.Locator == hit.Locator && h.Source == hit.Source })
			if i < 0 {
				t.Errorf("view %q yields %+v, absent from or out of order in the unfiltered search", view, hit)
				break
			}
			rest = rest[i+1:]
		}
	}
	if got := narrow(all, ""); !reflect.DeepEqual(got, all) {
		t.Errorf("no view = %+v, want every hit", got)
	}
}

// A conversation's listing carries the day its note's frontmatter states and
// its first paragraph of words, never the day cappy took custody nor okf's
// fence.
func TestAConversationsEntryCarriesItsStatedDayAndExcerpt(t *testing.T) {
	paper := Document{Source: "literature", Locator: "literature/pubmed/1", Markdown: "---\ntype: note\ndate: 2026-09-30\nsourceKind: \"literature\"\nmarioNote: \"x\"\n---\n<!-- mario:begin -->\n# Rhizosphere\n\nRoot exudates\nshape the community. " + strings.Repeat("a", 300) + "\n<!-- mario:end -->\n"}
	entry := paper.Entry()
	if entry.Date != "2026-09-30" || !strings.HasPrefix(entry.Excerpt, "Root exudates shape the community. ") || len([]rune(entry.Excerpt)) != maxExcerpt+1 {
		t.Errorf("entry = %+v, want the stated day and a shortened first paragraph", entry)
	}
	custody := Document{Source: "feed", Markdown: "---\ntype: note\ncapturedAt: 2026-10-01T09:00:00Z\n---\n<!-- mario:begin -->\n# News\n\n_no words_\n<!-- mario:end -->\n"}
	if entry := custody.Entry(); entry.Date != "" || entry.Excerpt != "" {
		t.Errorf("entry = %+v, want neither a custody day nor a note as its words", entry)
	}
}

// Each listing draws every one of its kind, under the filter.
func TestEachListingDrawsEveryOne(t *testing.T) {
	var listed []Entry
	for _, source := range []string{"literature", "feed", "zotero"} {
		for i := range 7 {
			title := fmt.Sprintf("%s item %d", source, i)
			listed = append(listed, Entry{Source: source, Title: title, Locator: fmt.Sprintf("%s/%d", source, i), Citation: &Citation{Title: title, Authors: []string{"Ackerley, Ruth"}}})
		}
	}
	page := NewPage(NewAnswers(&listedCorpus{listed: listed}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	for route, source := range map[string]string{"/literature": "literature", "/feeds": "feed", "/library": "zotero"} {
		var every []string
		for i := range 7 {
			every = append(every, fmt.Sprintf("%s item %d", source, i))
		}
		if got := drawn(getAs(t, page, "", route).Body.String(), every...); !slices.Equal(got, every) {
			t.Errorf("GET %s draws %v, want all seven", route, got)
		}
	}
	if got := drawn(getAs(t, page, "", "/literature?source=feed").Body.String(), "literature item 0", "feed item 0"); len(got) != 0 {
		t.Errorf("a filtered listing draws %v, which its filter removes", got)
	}
}

// The undated listing is the meetings the calendar could not place, and only
// the ones the reader attended: a listing applies MayRead as the index does.
func TestTheUndatedListingIsTheReadersOwn(t *testing.T) {
	corpus := rosteredCorpus{docs: append(slices.Clone(dashboard.docs),
		meeting("ada undated", "sha256:dd", "teams", "", "ada@acme.example"),
		meeting("cy undated", "sha256:ee", "teams", "", "cy@acme.example"))}
	page := NewPage(NewAnswers(corpus, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	body := getAs(t, page, "ada@acme.example", "/undated").Body.String()
	if got := drawn(body, "ada undated", "cy undated", "standup", "review"); !slices.Equal(got, []string{"ada undated"}) {
		t.Errorf("ada's undated listing draws %v, want ada undated alone", got)
	}
}

// A calendar card is a time, or that there is none, and a title, its date's
// claim its mark and word, a held recording awaiting its transcript a pending
// state and no claim, and never
// repeats the date its day already says.
func TestACalendarChipIsATimeAndATitleStyledByItsDate(t *testing.T) {
	listed := []Entry{
		{Source: "teams", Title: "2026-10-01 standup", Locator: "sha256:aa", Date: "2026-10-01", Time: "09:30", DateClaim: "measured"},
		{Source: "teams", Title: "2026-10-02 planning", Locator: "sha256:bb", Date: "2026-10-02", DateClaim: "derived"},
		{Source: "teams", Title: "2026-10-03 review", Locator: "sha256:cc", Date: "2026-10-03", DateClaim: "measured", NeedsTranscript: true},
	}
	page := NewPage(NewAnswers(&listedCorpus{listed: listed}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	body := getAs(t, page, "", "/meetings?month=2026-10&calendar=grid").Body.String()
	for _, want := range []string{
		`<a class="event slots event-measured" href="meetings?calendar=grid&amp;month=2026-10&amp;open=sha256%3Aaa"><span class="when slot-when"><span class="num">09:30</span></span><span class="event-title slot-title">standup</span></a>`,
		`<a class="event slots event-untimed event-derived" href="meetings?calendar=grid&amp;month=2026-10&amp;open=sha256%3Abb"><span class="when slot-when"><span class="claim claim-derived"><span class="claim-glyph" aria-hidden="true"></span>computed</span>date only</span><span class="event-title slot-title">planning</span></a>`,
		`<a class="event slots event-untimed event-pending" href="meetings?calendar=grid&amp;month=2026-10&amp;open=sha256%3Acc"><span class="when slot-when">date only</span><span class="event-title slot-title">review</span><span class="slot-label"><span class="state-pending">Needs transcript</span></span></a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the calendar has no %s", want)
		}
	}
}

// An excerpt is the document's words, never its frontmatter.
func TestAnExcerptSkipsFrontmatter(t *testing.T) {
	if got := excerpt("---\nmarioClaim: derived\nmarioInputs: [a]\n---\n\n# Title\n\nThe words."); got != "The words." {
		t.Errorf("excerpt = %q, want the words", got)
	}
}

// An excerpt reads okf's fences as paragraph breaks, joins a paragraph's
// lines, passes over headings, lists and italic notes, and stops at the first
// paragraph of words, shortened: what Entry lists, read paragraph by paragraph.
func TestAnExcerptIsTheFirstParagraphOfWords(t *testing.T) {
	long := strings.Repeat("word ", 100)
	for _, c := range []struct{ markdown, want string }{
		{"# Title\n" + okf.BeginFence + "\n- a list\n_a note_\n\nfirst\nline  two\n\nsecond", "first line two"},
		{"intro" + okf.BeginFence + "\nfenced words\n" + okf.EndFence + "\n", "intro fenced words"},
		{"# Title\n\n\n\n   \n\n---\n\nlast", "last"},
		{"words" + okf.EndFence, "words" + okf.EndFence},
		{long, strings.TrimSpace(long[:maxExcerpt]) + "…"},
		{"# only a heading\n", ""},
	} {
		if got := excerpt(c.markdown); got != c.want {
			t.Errorf("excerpt(%q) = %q, want %q", c.markdown, got, c.want)
		}
	}
}

// The calendar marks the day it is drawn on and links the week or month
// holding it under the same filter, and a card counts the attendees its list
// names; a grid not holding today marks no day.
func TestTheCalendarMarksTodayAndCountsAttendees(t *testing.T) {
	today := time.Date(2026, 10, 7, 15, 0, 0, 0, time.UTC)
	week := newWeekCalendar("./", []Entry{{Title: "standup", Locator: "sha256:aa", Date: "2026-10-07", Participants: []string{"ada@acme.example", "bo@acme.example"}}}, today, filter{Source: "teams"}, agenda)
	week.at(today, filter{Source: "teams"})
	var marked []string
	for _, day := range week.Weeks[0] {
		if day.Today {
			marked = append(marked, day.Date)
		}
	}
	if !slices.Equal(marked, []string{"2026-10-07"}) || week.Today != "./?source=teams&week=2026-10-07" || week.Weeks[0][2].Events[0].People != 2 {
		t.Errorf("the week marks %v, links today at %q, counts %d attendees", marked, week.Today, week.Weeks[0][2].Events[0].People)
	}
	month := newCalendar("./", nil, time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), filter{}, agenda)
	month.at(today, filter{})
	for _, w := range month.Weeks {
		for _, day := range w {
			if day.Today {
				t.Errorf("August marks %s as today", day.Date)
			}
		}
	}
	if month.Today != "./?month=2026-10" {
		t.Errorf("the month links today at %q", month.Today)
	}
}

// A month's agenda lists its days newest first, so the latest is on top, and
// keeps each day's meetings as they were placed, its most recent last.
func TestAMonthsAgendaListsItsNewestDayFirst(t *testing.T) {
	month := newCalendar("./", []Entry{
		{Title: "kickoff", Locator: "sha256:aa", Date: "2026-10-02"},
		{Title: "standup", Locator: "sha256:bb", Date: "2026-10-14", Time: "09:00"},
		{Title: "review", Locator: "sha256:cc", Date: "2026-10-14", Time: "16:00"},
		{Title: "retro", Locator: "sha256:dd", Date: "2026-10-27"},
	}, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), filter{}, agenda)
	var days, titles []string
	for _, day := range month.Agenda() {
		days = append(days, day.Date)
		for _, e := range day.Events {
			titles = append(titles, e.Title)
		}
	}
	if !slices.Equal(days, []string{"2026-10-27", "2026-10-14", "2026-10-02"}) || !slices.Equal(titles, []string{"retro", "standup", "review", "kickoff"}) {
		t.Errorf("the agenda lists days %v and meetings %v", days, titles)
	}
}

// The shared frame's rail marks where the reader is: a listing its own and
// the corpus its section, a document its section's, a meeting Meetings', the
// front page nothing — told no worker, its switcher would hold only itself,
// so none is drawn — and offers sessions only where the page has them.
func TestTheNavMarksTheCurrentStream(t *testing.T) {
	docs := []Document{
		{Source: "feed", Title: "Seed round", Locator: "feeds/agfunder/1", Markdown: "# Seed round\n"},
		meeting("standup", "sha256:aa", "teams", "2026-10-01"),
	}
	for target, want := range map[string]string{
		"/feeds":                         `<a href="feeds" aria-current="page"`,
		"/show?locator=feeds/agfunder/1": `<a href="feeds" aria-current="page"`,
		"/show?locator=sha256:aa":        `<a href="meetings" aria-current="page"`,
		"/meetings":                      `<a href="meetings" aria-current="page"`,
		"/":                              "",
	} {
		body := indexBody(t, target, docs...)
		_, rail, _ := strings.Cut(body, `<div class="shell-rail">`)
		rail, _, _ = strings.Cut(rail, "</nav>")
		pages := map[bool]int{true: 0, false: 1}[want == ""]
		if !strings.Contains(rail, want) || strings.Count(rail, `aria-current="page"`) != pages || strings.Contains(rail, "Agent sessions</a>") ||
			strings.Contains(rail, "shell-switcher") {
			t.Errorf("%s does not mark %s alone, offers sessions or draws a switcher (S1):\n%s", target, want, rail)
		}
	}
	if body := indexBody(t, "/show?locator=feeds/agfunder/1", docs...); !strings.Contains(body, `<a class="lane-close chrome" href="feeds`) {
		t.Errorf("a feed entry does not lead back to the feeds:\n%s", body)
	}
}

// messageDoc is a captured message's note as note.CaptureNote writes it: a
// subject heading, the locator where the source gave none, then the message
// under its sender and instant.
func messageDoc(source, locator, subject, channel, sender, words string, participants ...string) Document {
	front := "---\ntype: note\ntitle: \"" + subject + "\"\ndate: 2026-11-20\nsourceKind: \"" + source + "\"\nlocator: \"" + locator + "\"\n"
	if len(participants) > 0 {
		front += "participants:\n"
		for _, p := range participants {
			front += "  - \"" + p + "\"\n"
		}
	}
	if channel != "" {
		front += "channel: \"" + channel + "\"\n"
	}
	body := "<!-- mario:begin -->\n# " + subject + "\n\n## " + sender + ", 2026-11-20 08:50:12 UTC\n\n" + words + "\n<!-- mario:end -->\n"
	return Document{Source: source, Title: "2026-11-20 08:50 " + subject, Locator: locator, Markdown: front + "---\n" + body}
}

// A HubSpot listing names each message's sender beside its subject: the
// name its note's heading gives, the address where HubSpot held no name.
func TestAHubSpotRowNamesItsSender(t *testing.T) {
	named := messageDoc("hubspot", "conversations/threads/1/messages/a", "Bewirtschaftungshistorie", "", "Ivo Bramble", "Hallo.", "Ivo Bramble", "Acme Support")
	bare := messageDoc("hubspot", "conversations/threads/2/messages/b", "Probenahme", "", "j.weber@example.de", "Moin.", "j.weber@example.de")
	body := indexBody(t, "/hubspot", named, bare)
	for _, want := range []string{
		`Bewirtschaftungshistorie</span><span class="row-meta">Ivo Bramble</span>`,
		`Probenahme</span><span class="row-meta">j.weber@example.de</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET /hubspot lacks %q:\n%s", want, body)
		}
	}
	// The index holds a lead, not the words: the sender survives it.
	if got := (Document{Source: "hubspot", Title: named.Title, Locator: named.Locator, Markdown: Lead(named.Markdown)}).Entry().From; got != "Ivo Bramble" {
		t.Errorf("a lead's sender = %q, want Ivo Bramble", got)
	}
}

// A Slack message has no subject, so its note is titled by its locator: its
// row draws the message's first words instead, and its channel and sender
// as the row's fact, never the locator.
func TestASlackRowIsTitledByItsFirstWordsNeverItsLocator(t *testing.T) {
	const locator = "slack/channels/C0B9Z0PB5SM/messages/1795164652.780879"
	long := "The nitrogen plots on field four came back with a yield drag we did not expect, and the soil cores from the east block look compacted below twenty centimetres."
	doc := messageDoc("slack", locator, locator, "#trials (C0B9Z0PB5SM)", "Alan Turing (U0ALAN)", long, "Alan Turing")
	body := indexBody(t, "/slack", doc)
	want := `<span class="row-title">The nitrogen plots on field four came back with a yield drag we did not expect, and the…</span><span class="row-meta">#trials · Alan Turing</span>`
	if !strings.Contains(body, want) {
		t.Errorf("GET /slack lacks %q:\n%s", want, body)
	}
	if strings.Contains(body, `<span class="row-title">2026-11-20`) || strings.Contains(body, ">"+locator+"<") {
		t.Errorf("GET /slack draws the locator as a title:\n%s", body)
	}
}

// A message that is a bare address is titled by its short address, and a
// long last segment, a Google News article's, is cut rather than wrapped.
func TestARowTitledByABareAddressDrawsItShort(t *testing.T) {
	const locator = "slack/channels/C0B9Z0PB5SM/messages/1795164652.780880"
	doc := messageDoc("slack", locator, locator, "#trials (C0B9Z0PB5SM)", "Alan Turing (U0ALAN)", "https://taa-international.org/wp-content/uploads/2025/03/annual-report.pdf#page=64", "Alan Turing")
	body := indexBody(t, "/slack", doc)
	if want := `<span class="row-title">taa-international.org/…/annual-report.pdf</span>`; !strings.Contains(body, want) {
		t.Errorf("GET /slack lacks %q:\n%s", want, body)
	}
	long := "https://news.google.com/rss/articles/CBMiswFBVV95cUxQeXJxN2VlN1R2c0JqZ0xNWmZHb0RnN0dTbGhfS0VjZ3Z2ZWZ0d2N3dGhOR3k?oc=5"
	if got, want := shortURL(long), "news.google.com/…/CBMiswFBVV95cUxQeXJx…"; got != want {
		t.Errorf("shortURL() = %q, want %q", got, want)
	}
}

// A meeting titled only by its day keeps that title, drawn as every date is;
// one titled by its day and a name loses the day.
func TestAMeetingTitledByItsDayDrawsItAsADate(t *testing.T) {
	day := meeting("2026-11-20", "sha256:aa", "teams", "2026-11-20").Entry().RowTitle()
	if want := web.PrettyDate(time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), false, time.Now()); day != want {
		t.Errorf("a day-titled meeting's RowTitle() = %q, want %q", day, want)
	}
	if got := meeting("2026-11-23 Acme++", "sha256:bb", "teams", "2026-11-23").Entry().RowTitle(); got != "Acme++" {
		t.Errorf("a dated meeting's RowTitle() = %q, want %q", got, "Acme++")
	}
}

// A reader's participants are each a link to their source's listing,
// filtered by that participant, which then lists the message.
func TestAMessagesParticipantsLinkToTheirListingFiltered(t *testing.T) {
	doc := messageDoc("hubspot", "conversations/threads/3/messages/c", "Trial design", "", "Percy Kettleby", "Hi.", "Percy Kettleby", "Bram Featherstone")
	other := messageDoc("hubspot", "conversations/threads/4/messages/d", "Invoice", "", "Someone Else", "Hi.", "Someone Else")
	show := showBody(t, doc)
	want := `<dt>Participants</dt><dd><a href="/hubspot?participant=Percy%20Kettleby">Percy Kettleby</a>; <a href="/hubspot?participant=Bram%20Featherstone">Bram Featherstone</a></dd>`
	if !strings.Contains(show, want) {
		t.Errorf("the reader lacks %q:\n%s", want, show)
	}
	listed := indexBody(t, "/hubspot?participant=Bram%20Featherstone", doc, other)
	if !strings.Contains(listed, "Trial design") || strings.Contains(listed, "Invoice") {
		t.Errorf("the filtered listing shows more or less than Bram's message:\n%s", listed)
	}
}

// A Slack row's first words read as Slack draws them: a mention by the name
// the note holds for it, else "@member", never an id, a link by its label, never markup.
func TestASlackRowsTitleDrawsNoSlackMarkup(t *testing.T) {
	const locator = "slack/channels/C0B9Z0PB5SM/messages/1795164652.780880"
	words := "<@U0ALAN> see <https://example.org/plan|the plan> with <@U0BOB> in <#C0B9Z0PB5SM|trials> &amp; <https://example.org/raw>"
	doc := messageDoc("slack", locator, locator, "#trials (C0B9Z0PB5SM)", "Alan Turing (U0ALAN)", words, "Alan Turing")
	body := indexBody(t, "/slack", doc)
	want := `<span class="row-title">@Alan Turing see the plan with @member in #trials &amp; https://example.org/raw</span>`
	if !strings.Contains(body, want) {
		t.Errorf("GET /slack lacks %q:\n%s", want, body)
	}
}

// A HubSpot message whose subject holds no word, "————", is titled by its
// first words; one whose index lead holds no sender heading still names the
// sender its capture's participants give.
func TestAHubSpotRowWithARuledSubjectIsTitledByItsWords(t *testing.T) {
	doc := messageDoc("hubspot", "conversations/threads/5/messages/e", "————", "", "no source named the sender", "Wir brauchen die Proben bis Freitag.")
	doc.Title, doc.From = "————", "Ivo Bramble" // the subject alone, as conversationDocument titles it
	body := indexBody(t, "/hubspot", doc)
	want := `<span class="row-title">Wir brauchen die Proben bis Freitag.</span><span class="row-meta">Ivo Bramble</span>`
	if !strings.Contains(body, want) {
		t.Errorf("GET /hubspot lacks %q:\n%s", want, body)
	}
}

// A HubSpot message with no subject whose body opens on a signature's rules
// ("————–"), as live rows did, is titled by the words after them.
func TestAHubSpotRowWhoseBodyOpensOnRulesIsTitledByItsWords(t *testing.T) {
	const locator = "conversations/threads/6/messages/f"
	doc := messageDoc("hubspot", locator, locator, "", "Bram Featherstone", "————–\n\nMit freundlichen Grüßen\nDr. Bram Featherstone")
	doc.Markdown = Lead(doc.Markdown) // as the serve index holds it
	body := indexBody(t, "/hubspot", doc)
	want := `<span class="row-title">Mit freundlichen Grüßen Dr. Bram Featherstone</span>`
	if !strings.Contains(body, want) {
		t.Errorf("GET /hubspot lacks %q:\n%s", want, body)
	}
}

// A Slack row whose excerpt was cut inside a link drops the half link
// rather than drawing "<https://…".
func TestASlackRowCutInsideALinkDrawsNoHalfLink(t *testing.T) {
	const locator = "slack/channels/C0B9Z0PB5SM/messages/1795164652.780881"
	link := func(id string) string {
		return "<https://linear.app/acmecorp/issue/" + id + "/order-ngs-cleanup-and-size-select-beads|" + id + ">"
	}
	words := "Created " + link("SVC-1147") + ", " + link("SVC-1148") + ", " + link("SVC-1149") + ", " + link("SVC-1150")
	doc := messageDoc("slack", locator, locator, "#trials (C0B9Z0PB5SM)", "Alan Turing (U0ALAN)", words, "Alan Turing")
	body := indexBody(t, "/slack", doc)
	want := `<span class="row-title">Created SVC-1147, SVC-1148…</span>` // cut inside the third link
	if !strings.Contains(body, want) {
		t.Errorf("GET /slack lacks %q:\n%s", want, body)
	}
}

// A HubSpot message is quoted by meaning as Slack's is: its sender heading
// a name and a pretty moment, never an ISO instant, and titled as its row,
// never "Untitled message" (E2, E3).
func TestAHubSpotPassageIsQuotedAsItsRow(t *testing.T) {
	const locator = "conversations/threads/9/messages/7"
	doc := messageDoc("hubspot", locator, locator, "", "Oliver J", "Peptide trial offer attached.")
	passage := "# " + locator + "\n\n## Oliver J, 2026-10-07 07:42:41 UTC\n\nPeptide trial offer attached."
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{doc}}, nil).WithSemantic(fakeSemantic{passages: []Passage{{Source: "hubspot", Title: doc.Title, Locator: locator, Passage: passage, Distance: 0.28534}}}), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	body := getAs(t, page, "", "/?mode=meaning&query=peptide").Body.String()
	text := visible(body)
	for _, absent := range []string{"Untitled message", "07:42:41", "UTC", locator} {
		if strings.Contains(text, absent) {
			t.Errorf("the hit draws %q:\n%s", absent, body)
		}
	}
	if !strings.Contains(body, `<span class="row-title">Peptide trial offer attached.</span>`) || !strings.Contains(text, "Oliver J (Oct 7") || strings.Contains(text, "distance") {
		t.Errorf("the hit is not titled, quoted and measured as its row:\n%s", body)
	}
}

// A meeting's row is titled without the day its date slot draws, on the
// front page as on /meetings (E2).
func TestAMeetingRowIsTitledWithoutItsDay(t *testing.T) {
	doc := meeting("2026-10-01 Oliver x Bram Deck workshop", "sha256:aa", "teams", "2026-10-01")
	body := indexBody(t, "/", doc)
	if !strings.Contains(body, `<span class="row-title">Oliver x Bram Deck workshop</span>`) {
		t.Errorf("the front page row keeps its day:\n%s", body)
	}
}

// Newest first never ranks an issue dated ahead of today above what arrived
// today: a future day counts as today, and List's order breaks the tie.
func TestRecentCountsAFutureDayAsToday(t *testing.T) {
	today := time.Now().UTC().Format(time.DateOnly)
	got := recent([]Entry{{Locator: "today", Date: today}, {Locator: "ahead", Date: "2999-12-31"}, {Locator: "old", Date: "2001-01-01"}, {Locator: "undated"}})
	var order []string
	for _, e := range got {
		order = append(order, e.Locator)
	}
	if want := []string{"today", "ahead", "old", "undated"}; !slices.Equal(order, want) {
		t.Errorf("recent() = %v, want %v", order, want)
	}
}

// A meeting's reader heading is its row's title: the day its listing and
// aside already draw is not repeated before it.
func TestAMeetingsHeadingDropsItsDay(t *testing.T) {
	doc := meeting("2026-10-01 Oliver x Bram Deck workshop", "sha256:aa", "teams", "2026-10-01")
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{doc}}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))).WithHides(noHides{})
	body := getAs(t, page, "ada@acme.example", "/show?locator=sha256:aa").Body.String()
	if !strings.Contains(body, `<div class="doc-head"><h1>Oliver x Bram Deck workshop</h1>`) {
		t.Errorf("the meeting's heading keeps its day:\n%s", body)
	}
}
