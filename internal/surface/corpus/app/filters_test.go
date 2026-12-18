package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	queryapp "github.com/morris-frank/cappy/internal/query/app"
)

// The Filter and Display menus are native details of links, so they work
// without script; page.js only keeps one open at a time and closes it on an
// outside click or Escape. The per-listing forms they replaced are gone.
func TestTheMenusAreDetailsOfLinksThatEscapeAndAnOutsideClickClose(t *testing.T) {
	script := servedScript(t)
	for _, want := range []string{
		`var popovers = "details.menu, details.syntax";`,
		`document.addEventListener("toggle", `, `other.open = false;`,
		`if (!open.contains(event.target)) {`,
		`var popover = document.querySelector("details.menu[open], details.syntax[open]");`, `popover.querySelector("summary").focus();`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("page.js lacks %q", want)
		}
	}
	source, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{`<form class="filters"`, "filter-show", "segmented", "listing-filters", "kept-filter", ".boxes"} {
		if strings.Contains(string(source), gone) {
			t.Errorf("page.html keeps the old filter forms' %q", gone)
		}
	}
	if strings.Contains(script, "form.filters") {
		t.Error("page.js keeps the old filter forms' script")
	}
}

// A popover opens over 120ms on the workbench's curve, rising 4px, under the
// deeper popover shadow; under reduced motion it only fades (R3).
func TestAPopoverRisesOver120msAndOnlyFadesUnderReducedMotion(t *testing.T) {
	source, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"@media (prefers-reduced-motion:no-preference){details[open]>.popover{animation:popover-in 120ms cubic-bezier(.2,0,0,1)}}",
		"@media (prefers-reduced-motion:reduce){details[open]>.popover{animation:popover-fade 120ms cubic-bezier(.2,0,0,1)}}",
		"@keyframes popover-in{from{opacity:0;transform:translateY(-4px)}}",
		"@keyframes popover-fade{from{opacity:0}}",
		"box-shadow:lch(0 0 0/.1) 0 0 0 .5px,lch(0 0 0/.08) 0 4px 8px -2px,lch(0 0 0/.14) 0 16px 32px -4px",
	} {
		if !strings.Contains(string(source), want) {
			t.Errorf("page.html lacks %q", want)
		}
	}
}

// With an item open the listing lane is narrow, so a row is its title, its
// count where it has one, and its date; and a session's minimap sits at the content lane's edge, its
// view box what that lane shows, not at the window's.
func TestANarrowListingDropsItsRowMetaAndTheMinimapSitsAtTheContentLane(t *testing.T) {
	source, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		".lanes-open .lane-list .row-meta:not(.row-count){display:none}",
		".lane-reader{position:relative}.lane-reader:has(>.lane-aside)>.minimap{right:calc(340px + var(--lane-gap) + 4px)}",
		"{.minimap{display:block;position:absolute;",
		// The bar keeps clear of the turns' timestamps.
		".lane-reader:has(>.minimap)>.lane-content{padding-right:40px}",
	} {
		if !strings.Contains(string(source), want) {
			t.Errorf("page.html lacks %q", want)
		}
	}
	if strings.Contains(string(source), ".minimap{display:block;position:fixed") {
		t.Error("the minimap is still fixed to the window's edge")
	}
	script := servedScript(t)
	for _, want := range []string{`(conversation.closest(".lane-reader") || document.body).appendChild(minimap);`, `var lane = conversation.closest(".lane-content");`} {
		if !strings.Contains(script, want) {
			t.Errorf("page.js lacks %q", want)
		}
	}
}

// servedScript is page.js as the page serves it.
func servedScript(t *testing.T) string {
	t.Helper()
	script := httptest.NewRecorder()
	NewPage(NewAnswers(rosteredCorpus{}, nil), nil).Handler().ServeHTTP(script, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/page.js", nil))
	return script.Body.String()
}

// A copy says what happened in words, to the eye and to a screen reader, a
// failure as well as a success; a posted form's button turns pending at once
// and the form posts once, the page taking seconds to answer.
func TestACopyAndAPostSayWhatHappened(t *testing.T) {
	script := servedScript(t)
	for _, want := range []string{
		`copyStatus.setAttribute("role", "status");`, `"Copied"`, `"Copy failed: select the text"`,
		`target.classList.add(kind);`,
		`form.method !== "post"`, `button.setAttribute("aria-disabled", "true");`, `event.preventDefault();`,
		`window.addEventListener("pageshow", `,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("page.js lacks %q", want)
		}
	}
	source, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`.copied::after{content:"Copied";`, `.copy-failed::after{content:"Copy failed";`} {
		if !strings.Contains(string(source), want) {
			t.Errorf("page.html lacks %q", want)
		}
	}
}

// A value is written comma-separated and read back whole, a comma or a
// percent within it escaped; an old URL's repeated parameter reads too.
func TestASelectionRoundTripsThroughItsParameter(t *testing.T) {
	prop := filterProperty{Param: "collection"}
	values := []string{"Yield risk, model", "100% clay", "plain"}
	q := url.Values{"collection": {joined(values)}}
	if got := selected(q, prop); !slices.Equal(got, values) {
		t.Errorf("selected(joined(%q)) = %q", values, got)
	}
	if got := selected(url.Values{"server": {"bioRxiv", "PubMed"}}, filterProperty{Param: "server"}); !slices.Equal(got, []string{"bioRxiv", "PubMed"}) {
		t.Errorf("an old repeated parameter reads %q", got)
	}
	if got := selected(url.Values{"participant": {"Frank, Maurice"}}, filterProperty{Param: "participant", Single: true}); !slices.Equal(got, []string{"Frank, Maurice"}) {
		t.Errorf("a single value is split: %q", got)
	}
}

// The Filter menu offers a property whose rows carry two values or more, or
// one selected, its values counted over the rows every other selection
// keeps, most first; a selection keeps only rows carrying one of its values.
func TestTheFilterMenuCountsEachValueUnderTheOtherSelections(t *testing.T) {
	rows := []Entry{
		{Source: "zotero", Locator: "z/1", Citation: &Citation{Tags: []string{"drought", "soil"}, ItemType: "journalArticle"}},
		{Source: "zotero", Locator: "z/2", Citation: &Citation{Tags: []string{"soil"}, ItemType: "book"}},
		{Source: "zotero", Locator: "z/3", Citation: &Citation{Tags: []string{"soil"}, ItemType: "journalArticle"}},
		{Source: "link", Locator: "l/1"},
	}
	props := (&Page{}).properties(nil)
	kept, facets := menu(rows, props, offered["library"], url.Values{"type": {"journalArticle"}})
	if got := locators(kept); !slices.Equal(got, []string{"z/1", "z/3"}) {
		t.Errorf("type=journalArticle keeps %v", got)
	}
	counts := map[string]string{}
	for _, f := range facets {
		var said []string
		for _, v := range f.Values {
			mark := ""
			if v.On {
				mark = "*"
			}
			said = append(said, v.Name+mark+":"+strconv.Itoa(v.Count))
		}
		counts[f.Param] = strings.Join(said, " ")
	}
	want := map[string]string{
		// Counted under type=journalArticle: z/1 and z/3.
		"tag": "soil:2 drought:1",
		// Counted under no type, its own selection skipped.
		"type": "journalArticle*:2 book:1",
	}
	for param, said := range want {
		if counts[param] != said {
			t.Errorf("%s counts %q, want %q", param, counts[param], said)
		}
	}
	// A property no row carries, and a source of one value, are not offered.
	for _, param := range []string{"collection", "source"} {
		if _, ok := counts[param]; ok {
			t.Errorf("%s is offered: %v", param, counts)
		}
	}
	_, facets = menu(rows, props, []string{"source"}, url.Values{})
	if len(facets) != 1 || len(facets[0].Values) != 2 {
		t.Errorf("source over both kinds offers %+v", facets)
	}
}

func locators(entries []Entry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Locator)
	}
	return out
}

// Each listing's Filter menu offers its own properties, each value a link
// toggling it in a URL that writes only what is not the default; a chip per
// active property clears it, keeping the listing's other state and the item
// open beside it (X1); an old repeated parameter still filters.
func TestEachListingsFilterIsALinkAndItsChipKeepsTheRest(t *testing.T) {
	docs := []Document{
		{Source: "literature", Title: "phage", Locator: "literature/doi/1", Markdown: "# phage\n", Metadata: &Metadata{Date: "2026-10-02"}},
		{Source: "literature", Title: "biochar", Locator: "literature/doi/2", Markdown: "# biochar\n", Metadata: &Metadata{Date: "2026-10-01"}},
	}
	listed := []Entry{
		{Source: "literature", Title: "phage", Locator: "literature/doi/1", Date: "2026-10-02", Citation: &Citation{Server: "bioRxiv"}},
		{Source: "literature", Title: "biochar", Locator: "literature/doi/2", Date: "2026-10-01", Citation: &Citation{Server: "PubMed"}},
		{Source: "literature", Title: "nitrate", Locator: "literature/doi/3", Date: "2026-09-01", Citation: &Citation{Server: "PubMed"}},
	}
	all := listingOf(t, "/literature", listed...)
	for _, want := range []string{
		`<details class="menu"><summary class="menu-button" aria-haspopup="menu" title="Filter">`,
		`<a class="menu-item" role="menuitemcheckbox" aria-checked="false" href="literature?server=PubMed"><span class="menu-tick" aria-hidden="true"></span><span class="menu-word">PubMed</span><span class="num">2</span></a>`,
		`href="literature?server=bioRxiv"`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("/literature lacks %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, `class="filter-chips"`) {
		t.Errorf("/literature with nothing selected draws a chip")
	}
	two := listingOf(t, "/literature?server=PubMed,bioRxiv&page=1", listed...)
	if !strings.Contains(two, `aria-checked="true" href="literature?server=bioRxiv"`) || !strings.Contains(two, `aria-checked="true" href="literature?server=PubMed"`) {
		t.Errorf("a selected value does not link to the listing without it, page dropped:\n%s", two)
	}
	old := listingOf(t, "/literature?server=PubMed&server=nothing", listed...)
	if strings.Contains(old, ">phage<") || !strings.Contains(old, ">biochar<") {
		t.Errorf("an old repeated server= does not filter:\n%s", old)
	}

	page := NewPage(NewAnswers(&listedDocs{fakeCorpus: fakeCorpus{docs: docs}, listed: listed}, nil), nil)
	body := getAs(t, page, "", "/literature?server=PubMed&query=soil+after:2026-01-01&open=literature%2Fdoi%2F2").Body.String()
	want := [][2]string{
		{"Server: PubMed", "literature?open=literature%2Fdoi%2F2&amp;query=soil&#43;after%3A2026-01-01"},
		{"After: 2026-01-01", "literature?open=literature%2Fdoi%2F2&amp;query=soil&amp;server=PubMed"},
	}
	if got := chipsOf(body); !slices.Equal(got, want) {
		t.Errorf("the chips are\n%q\nwant\n%q", got, want)
	}
	if !regexp.MustCompile(`<span class="vh">Filter</span> <span class="num">1</span>`).MatchString(body) {
		t.Errorf("the Filter button does not count its one property:\n%s", body)
	}
}

// listedDocs lists listed and fetches docs, so a listing can open an item.
type listedDocs struct {
	fakeCorpus
	listed []Entry
}

func (l *listedDocs) List(_ context.Context) ([]Entry, error) { return l.listed, nil }

// The Display menu orders the sessions and groups the feeds and the inbox,
// each choice a link that writes only a non-default; an old feeds URL's
// order=publication is its grouping, and an order a listing lacks is refused.
func TestTheDisplayMenuOrdersAndGroups(t *testing.T) {
	feeds := []Entry{
		{Source: "feed", Title: "Seed round", Locator: "feeds/agfunder/1", Date: "2026-10-02"},
		{Source: "feed", Title: "Field day", Locator: "feeds/wur/1", Date: "2026-10-01"},
	}
	for _, target := range []string{"/feeds?group=publication", "/feeds?order=publication"} {
		body := listingOf(t, target, feeds...)
		if !inOrder(body, `title="Display"`, `<p class="menu-head">Grouping</p>`, `aria-checked="false" href="feeds"`, `<span class="menu-word">No grouping</span>`, `aria-checked="true" href="feeds?group=publication"`, "<h2>agfunder", "Seed round", "<h2>wur", "Field day") {
			t.Errorf("%s is not grouped by publication with the way back:\n%s", target, body)
		}
	}
	sessions := listingOf(t, "/sessions?order=turns", Entry{Source: "sessions", Title: "a", Locator: "sessions/a"})
	for _, want := range []string{`<p class="menu-head">Ordering</p>`, `aria-checked="false" href="sessions"`, `aria-checked="true" href="sessions?order=turns"`, `href="sessions?order=size"`} {
		if !strings.Contains(sessions, want) {
			t.Errorf("/sessions?order=turns lacks %q:\n%s", want, sessions)
		}
	}
	page := NewPage(NewAnswers(&listedCorpus{listed: feeds}, nil), nil)
	for _, target := range []string{"/feeds?order=turns", "/literature?group=channel"} {
		if rec := getAs(t, page, "", target); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", target, rec.Code)
		}
	}
}

// A search within a listing narrower than its sources names the index its
// documents, so the index spends its cap on the listing alone (X2); a
// listing as wide as its sources, or too large to name, is sent as them.
func TestAListingsSearchNamesItsDocumentsWhereCheap(t *testing.T) {
	entries := []Entry{{Source: "slack", Locator: "s/1"}, {Source: "slack", Locator: "s/2"}, {Source: "hubspot", Locator: "h/1"}}
	if got := scopeSet(entries[:1], entries); got.Field != NarrowLocator || !slices.Equal(got.Values, []string{"s/1"}) {
		t.Errorf("a channel's search narrows by %+v, want its one document", got)
	}
	if got := scopeSet(entries, entries); got.Field != NarrowSource {
		t.Errorf("a whole listing's search narrows by %+v, want its sources", got)
	}
	var many []Entry
	for i := range scopeLocators + 2 {
		many = append(many, Entry{Source: "slack", Locator: "s/" + strings.Repeat("x", i)})
	}
	if got := scopeSet(many[:scopeLocators+1], many); got.Field != NarrowSource {
		t.Errorf("a listing past scopeLocators is named one by one")
	}
}

// toolRow is a page's lane head and its tool row, up to the rows under it.
func toolRow(t *testing.T, body string) (head, row string) {
	t.Helper()
	_, rest, ok := strings.Cut(body, `<div class="lane-head">`)
	head, rest, _ = strings.Cut(rest, `<div class="lane-tools">`)
	row, _, _ = strings.Cut(rest, `<div class="lane-body">`)
	if !ok || strings.Count(body, `class="lane-tools"`) != 1 {
		t.Fatalf("not one tool row:\n%s", body)
	}
	return head, row
}

// With an item open the listing lane is 22rem, and its tool row stays one
// line: the search, filling what the count left for the head, the Filter
// menu with the ? beside it, and the Display menu, the menus as icons, their words for
// a screen reader and a tooltip, never wrapping to a second row; the
// meetings' head is their month and their steps as round icons.
func TestTheToolRowIsOneLineBesideAnOpenItem(t *testing.T) {
	session := sessionDoc()
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{session, codexDoc()}}, nil), nil)
	body := getAs(t, page, "", "/sessions?open="+url.QueryEscape(session.Locator)).Body.String()
	if !strings.Contains(body, `<div class="lanes lanes-beside lanes-open">`) {
		t.Fatalf("/sessions with an item open is not in lanes:\n%s", body)
	}
	head, row := toolRow(t, body)
	if strings.Contains(head, "<form") || strings.Contains(head, `class="menu"`) {
		t.Errorf("the lane head holds a tool:\n%s", head)
	}
	if !inOrder(row, `<span class="lane-count">`, `<div class="lane-tool-set"><form`, `class="search"`,
		`<summary class="menu-button" aria-haspopup="menu" title="Filter">`, `<span class="vh">Filter</span>`,
		`<summary class="menu-button" aria-haspopup="menu" title="Display">`, `<span class="vh">Display</span>`) {
		t.Errorf("the tool row is not the count, the search and two icon menus:\n%s", row)
	}
	if !inOrder(row, `<div class="ask">`, `class="mode-toggle"`, `</div><input type="hidden" name="mode"`, `</form>`, `title="Filter">`, `title="Display">`, `</details><details class="syntax"><summary class="tool"`, `</details></div></div>`) {
		t.Errorf("the ? is not the rightmost tool, after the Display menu:\n%s", row)
	}
	if !strings.Contains(head, `<span class="lane-sub lane-sub-count num">2</span>`) {
		t.Errorf("the head holds no count for the narrow lane:\n%s", head)
	}
	for _, want := range []string{
		".lane-tool-set{flex:1;min-width:0;display:flex;align-items:center;justify-content:flex-end;gap:2px}.lane-tool-set>.search{margin-right:6px}",
		// The ? is the bare character, no ring.
		".syntax>summary{list-style:none;display:inline-flex;align-items:center;justify-content:center;width:28px;height:28px;box-sizing:border-box;border:0;",
		".lane-sub-count,.lanes-beside .lane-tools .lane-count{display:none}.lanes-beside .lane-sub-count{display:inline}",
		".lanes-beside .search{flex:1 1 auto}",
		".lane-head .steps{flex:none;flex-wrap:nowrap;gap:4px}",
		".lane-head .step{width:28px;height:28px;border:0;border-radius:50%",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page's style lacks %q", want)
		}
	}
	for _, gone := range []string{"flex-basis:11rem", ".lanes-beside .search:not(:focus-within) .syntax"} {
		if strings.Contains(body, gone) {
			t.Errorf("the narrow lane still squeezes the search or hides its ?: %q", gone)
		}
	}
	if regexp.MustCompile(`\.lane-(tool-set|head)\{[^}]*flex-wrap:wrap`).MatchString(body) {
		t.Errorf("the tool row or the lane head wraps to a second row")
	}

	meetings := getAs(t, dashboardPage(nil), "ada@acme.example", "/meetings?month=2026-10").Body.String()
	head, row = toolRow(t, meetings)
	if !inOrder(head, `<h1 id="lane-title">Meetings</h1><span class="lane-sub cal-label">October 2026</span>`, `aria-label="Previous month"`, `aria-label="Today"`, `aria-label="Next month"`) {
		t.Errorf("the meetings' head is not their month, previous, Today, next:\n%s", head)
	}
	if strings.Contains(row, "October 2026") || strings.Contains(head, "control-secondary") {
		t.Errorf("the meetings' month is in the tool row, or Today is not an icon:\n%s%s", head, row)
	}
}

// The sessions offer their agent, model, repository and owner; HubSpot its
// participants and senders; Slack its participants by name, never an id.
func TestSessionsHubSpotAndSlackOfferTheirProperties(t *testing.T) {
	sessions := indexBody(t, "/sessions", sessionDoc(), codexDoc())
	for _, want := range []string{
		`<span class="menu-word">Agent</span>`, `href="sessions?agent=Claude&#43;Code"`, `<span class="menu-word">ChatGPT Codex</span>`,
		`<span class="menu-word">Model</span>`, `<span class="menu-word">Claude Opus 5.5</span>`,
		`<span class="menu-word">Repository</span>`, `href="sessions?repository=vault"`,
		`<span class="menu-word">Participant</span>`, `href="sessions?participant=ada%40acme.example"`,
	} {
		if !strings.Contains(sessions, want) {
			t.Errorf("/sessions lacks %q:\n%s", want, sessions)
		}
	}
	if one := indexBody(t, "/sessions?agent=Claude+Code", sessionDoc(), codexDoc()); !strings.Contains(one, ">Nitrate panel review<") || strings.Contains(one, ">Vault sync<") {
		t.Errorf("?agent= does not keep the one agent's sessions:\n%s", one)
	}

	hubspot := listingOf(t, "/hubspot",
		Entry{Source: "hubspot", Title: "Offer", Locator: "hubspot/1", Participants: []string{"Bo"}, From: "Bo"},
		Entry{Source: "hubspot", Title: "Reply", Locator: "hubspot/2", Participants: []string{"Ada"}, From: "Ada"})
	for _, want := range []string{`<span class="menu-word">Participant</span>`, `<span class="menu-word">Sender</span>`, `href="hubspot?sender=Bo"`} {
		if !strings.Contains(hubspot, want) {
			t.Errorf("/hubspot lacks %q:\n%s", want, hubspot)
		}
	}

	slack := listingOf(t, "/slack",
		Entry{Source: "slack", Title: "a", Locator: "slack/channels/C1/messages/1", Participants: []string{"U0ADA123"}, From: "Ada Lovelace (U0ADA123)"},
		Entry{Source: "slack", Title: "b", Locator: "slack/channels/C1/messages/2", Participants: []string{"U0ALAN42"}})
	if !strings.Contains(slack, `href="slack?participant=U0ADA123"><span class="menu-tick" aria-hidden="true"></span><span class="menu-word">Ada Lovelace</span>`) {
		t.Errorf("/slack does not offer a participant by name:\n%s", slack)
	}
	if ids := slackIDText.FindAllString(visible(slack), -1); ids != nil {
		t.Errorf("/slack draws Slack ids %q", ids)
	}
}

// The front keeps its Filter menu while it searches, its selection keeping
// the hits.
func TestTheFrontFiltersItsHits(t *testing.T) {
	docs := []Document{{Source: "slack", Title: "trial", Locator: "slack/channels/C1/messages/1", Markdown: "nitrogen on plot 4"}, {Source: "hubspot", Title: "plots", Locator: "conversations/threads/1/messages/1", Markdown: "nitrogen in hubspot"}}
	all := indexBody(t, "/?query=nitrogen", docs...)
	if !strings.Contains(all, `title="Filter"`) || !strings.Contains(all, `source=hubspot"`) {
		t.Errorf("the front's search draws no Filter menu:\n%s", all)
	}
	hubspot := indexBody(t, "/?query=nitrogen&source=hubspot", docs...)
	if !strings.Contains(hubspot, `>plots<`) || strings.Contains(hubspot, `>trial<`) {
		t.Errorf("the front's Filter does not keep its hits:\n%s", hubspot)
	}
}

// The feeds order newest or by publication, order=feed: order=publication
// stays an old URL's grouping.
func TestTheFeedsOrderByPublication(t *testing.T) {
	feeds := []Entry{
		{Source: "feed", Title: "Seed round", Locator: "feeds/wur/1", Date: "2026-10-02"},
		{Source: "feed", Title: "Field day", Locator: "feeds/agfunder/1", Date: "2026-10-01"},
	}
	body := listingOf(t, "/feeds?order=feed", feeds...)
	if !inOrder(body, `<p class="menu-head">Ordering</p>`, `href="feeds"`, `aria-checked="true" href="feeds?order=feed"`, `<p class="menu-head">Grouping</p>`, "Field day", "Seed round") {
		t.Errorf("/feeds?order=feed is not ordered by publication:\n%s", body)
	}
}

// A publication is cut on one line with an ellipsis, in a row's meta and a
// menu value alike, the count beside it kept.
func TestAPublicationTruncatesWithAnEllipsis(t *testing.T) {
	body := listingOf(t, "/feeds")
	for _, want := range []string{
		".publication{display:inline-block;max-width:100%;overflow:hidden;text-overflow:ellipsis;white-space:nowrap",
		".menu-word{flex:1;min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}.menu-item .num{flex:none",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page's style lacks %q", want)
		}
	}
}

// The corpus spends a wide window on its lanes rather than centring them in
// a gutter, and a proposal whose title wraps keeps its assignee and its
// Linear button on the title's first line.
func TestTheLanesUseTheWindowAndAProposalsControlsStayOnItsFirstLine(t *testing.T) {
	source, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".shell{max-width:none}", ".rows>li.proposal{flex-direction:row;align-items:baseline;"} {
		if !strings.Contains(string(source), want) {
			t.Errorf("page.html lacks %q", want)
		}
	}
}

// One person is one Participant: an address in any case, and a name a
// meeting's attendee list pairs with exactly that address, are offered as
// the address under its paired name, so the front mixes their meetings,
// conversations and sessions; a name paired with two addresses stays its own.
func TestAPersonIsOneParticipantByAddressAndPairedName(t *testing.T) {
	listed := []Entry{
		{Source: "teams", Title: "Trial review", Locator: "sha256:aa", Date: "2026-11-20", Participants: []string{"Julia.Weber@acme.example"}, Names: map[string]string{"julia.weber@acme.example": "Julia Weber", "sam@a.com": "Sam", "sam@b.com": "Sam"}, Others: []string{"Sam"}},
		{Source: "jamie", Title: "Standup", Locator: "sha256:bb", Date: "2026-11-21", Others: []string{"Julia Weber"}},
		{Source: "sessions", Title: "Panel check", Locator: "claude-code/1", Date: "2026-11-22", Participants: []string{"julia.weber@acme.example"}},
	}
	front := listingOf(t, "/", listed...)
	if n := strings.Count(front, `<span class="menu-word">Julia Weber</span>`); n != 1 {
		t.Errorf("the front offers Julia Weber %d times, want once:\n%s", n, front)
	}
	if strings.Contains(front, `>julia.weber@acme.example<`) || strings.Contains(front, `>Julia.Weber@acme.example<`) {
		t.Errorf("the front offers Julia's address beside her name:\n%s", front)
	}
	if !strings.Contains(front, `<span class="menu-word">Sam</span>`) {
		t.Errorf("a name two addresses share is not kept as written:\n%s", front)
	}
	one := listingOf(t, "/?participant=julia.weber%40acme.example", listed...)
	for _, title := range []string{">Trial review<", ">Standup<", ">Panel check<"} {
		if !strings.Contains(one, title) {
			t.Errorf("?participant= of Julia's address lacks %s:\n%s", title, one)
		}
	}
}

// A name written as its paired address is still found when typed.
func TestATypedNameFindsTheParticipantWrittenAsAnAddress(t *testing.T) {
	listed := samePeople([]Entry{
		{Source: "teams", Locator: "sha256:aa", Names: map[string]string{"julia@acme.example": "Julia Weber"}},
		{Source: "jamie", Locator: "sha256:bb", Others: []string{"Julia Weber"}},
	})
	term := queryapp.Term{Field: "participant", Value: "Julia Weber"}
	if !fieldMatches(term, listed[1]) {
		t.Errorf("participant:%q does not find %+v", term.Value, listed[1])
	}
}

// Obvious spellings of one person collapse to one Participant though no list
// pairs them: a full name's case, accents and "Surname, Given" order, a name
// with two addresses, a surname cut short, a bare first name or an
// address's local part that only one known person carries. Two possible
// people stay as written.
func TestObviousSpellingsOfAPersonAreOneParticipant(t *testing.T) {
	listed := samePeople([]Entry{
		{
			Source: "teams", Locator: "sha256:01", Participants: []string{"quentin@a.com", "bruno@a.com", "max@a.com"},
			Names: map[string]string{"quentin@a.com": "Quentin Ferry", "bruno@a.com": "Bruno Steinkraus", "max@a.com": "Max Green", "melvin.huber@k.com": "Huber III, Melvin (KW-BER)"},
		},
		{
			Source: "teams", Locator: "sha256:02", Participants: []string{"quentin@b.ai", "bruno@b.ai"},
			Names: map[string]string{"quentin@b.ai": "Quentin Ferry", "bruno@b.ai": "Bruno St"},
		},
		{
			Source: "jamie", Locator: "sha256:03", Participants: []string{"traian@a.com", "julia.jehn@a.com"},
			Others: []string{"quentin ferry", "Quentin", "Bruno", "Traian Popescu", "Julia Jehn", "Franziska Böwer", "Melvin Huber"},
		},
		{Source: "jamie", Locator: "sha256:04", Others: []string{"Franziska Bower", "Traian", "Max", "Max Mustermann", "Lukas"}},
	})
	var all []string
	for _, e := range listed {
		all = append(all, e.Participants...)
		all = append(all, e.Others...)
	}
	for _, want := range []string{"quentin@a.com", "bruno@a.com", "traian@a.com", "julia.jehn@a.com", "Franziska Böwer", "melvin.huber@k.com", "Max", "Lukas", "Max Mustermann", "max@a.com"} {
		if !slices.Contains(all, want) {
			t.Errorf("no participant is written %q: %q", want, all)
		}
	}
	for _, gone := range []string{"quentin@b.ai", "bruno@b.ai", "quentin ferry", "Quentin", "Bruno", "Traian Popescu", "Traian", "Julia Jehn", "Franziska Bower", "Melvin Huber"} {
		if slices.Contains(all, gone) {
			t.Errorf("%q is still its own participant: %q", gone, all)
		}
	}
	if !fieldMatches(queryapp.Term{Field: "participant", Value: "Traian Popescu"}, listed[2]) {
		t.Errorf("a typed spelling no longer finds its person: %+v", listed[2])
	}
	if !fieldMatches(queryapp.Term{Field: "participant", Value: "quentin@b.ai"}, listed[0]) {
		t.Errorf("one address of a person does not find the meeting under the other: %+v", listed[0])
	}
	front := listingOf(t, "/", listed...)
	if !strings.Contains(front, `<span class="menu-word">Traian Popescu</span>`) {
		t.Errorf("an address only a name's spelling joins is not offered under that name:\n%s", front)
	}
}
