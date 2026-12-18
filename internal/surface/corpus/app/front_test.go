package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// summaryOf answers every reader the one summary it holds, shown or not, or
// fails as a store would.
type summaryOf struct {
	summary Summary
	shown   bool
	err     error
}

func (s summaryOf) Summary(context.Context) (Summary, bool, error) { return s.summary, s.shown, s.err }

// frontCorpus is a first page's worth of every kind: two meetings, a paper,
// a feed entry, a Zotero reference and an undated Slack thread.
var frontCorpus = []Entry{
	{Source: "teams", Title: "standup", Locator: "sha256:aa", Date: "2026-10-28", Participants: []string{"ada@acme.example"}},
	{Source: "onedrive", Title: "review", Locator: "sha256:bb", Date: "2026-10-14"},
	{Source: "literature", Title: "rhizosphere shifts", Locator: "literature/pubmed/1", Date: "2026-10-20"},
	{Source: "feed", Title: "biologicals rise", Locator: "feeds/Agri-Pulse/1", Date: "2026-10-31"},
	{Source: "zotero", Title: "compositional data", Locator: "zotero/items/1", Citation: &Citation{Title: "compositional data", Publication: "Frontiers"}},
	{Source: "slack", Title: "effect sizes", Locator: "slack/C04/1"},
}

func frontPage(listed []Entry, summaries Summaries) *Page {
	page := NewPage(NewAnswers(&listedCorpus{listed: listed}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))).WithTranscripts(noTranscripts{})
	if summaries != nil {
		page = page.WithSummaries(summaries)
	}
	return page
}

// A populated first page is the search and one list of everything the
// reader may read, newest first across every kind, each kind drawn by the
// one row; beside it the reader's summary and the transcript intake. No
// per-source section, calendar or catalogue is drawn.
func TestTheFrontPageIsOneListBesideTheSummaryAndIntake(t *testing.T) {
	summary := summaryOf{shown: true, summary: Summary{
		Text:        "The week centred on the north-site readout.",
		GeneratedAt: time.Date(2026, 11, 1, 6, 10, 0, 0, time.UTC),
		Inputs:      []Entry{{Title: "standup", Locator: "sha256:aa"}},
	}}
	rec := getAs(t, frontPage(frontCorpus, summary), "ada@acme.example", "/")
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / = %d", rec.Code)
	}
	if !inOrder(body,
		`<div class="lanes lanes-beside">`, `<form action="./" method="get" class="search" role="search">`,
		`<ul class="list"`, ">biologicals rise<", ">standup<", ">rhizosphere shifts<", ">review<", ">compositional data<", ">effect sizes<", `</ul>`,
		`<div class="lane-reader">`, `<section id="reading" class="card reading"`,
	) {
		t.Errorf("the front page is not the search and one list newest first, then its aside:\n%s", body)
	}
	if n := strings.Count(body, `<li><a class="row" href="./?open=`); n != len(frontCorpus) {
		t.Errorf("the front page draws %d rows, want %d", n, len(frontCorpus))
	}
	for _, gone := range []string{`id="meetings"`, `class="streams"`, `id="literature"`, `id="feeds"`, `id="zotero"`, `id="sources"`, "All literature", "<select"} {
		if strings.Contains(body, gone) {
			t.Errorf("the front page still draws %q", gone)
		}
	}
	for _, want := range []string{
		`name="query"`, `name="mode" value="meaning"`,
		`<h2 id="reading-title">Your summary</h2><span class="claim claim-inferred">`, `Yours alone`,
		"not any source's own summary", `generated <time class="num" datetime="2026-11-01T06:10:00Z" title="2026-11-01 06:10 UTC">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the front page lacks %q", want)
		}
	}
	if strings.Contains(body, "From the source") || strings.Contains(body, `class="card summary"`) {
		t.Error("the reader's summary is drawn as a source's")
	}
}

// Every listing draws the one row: the whole row the link, a mark first, the
// title, one faint fact and the day in its own column, then its pick, and
// nothing else — no rule, byline, excerpt, arrow or second link.
func TestEveryListingDrawsTheOneRow(t *testing.T) {
	page := frontPage(frontCorpus, nil)
	for target, want := range map[string]string{
		"/":           `<li><a class="row" href="./?open=feeds%2FAgri-Pulse%2F1"><span class="row-lead" title="feed"><svg class="icon`,
		"/literature": `<span class="row-title">rhizosphere shifts</span><span class="row-date"><time class="num" datetime="2026-10-20" title="2026-10-20">`,
		"/feeds":      `<span class="row-title">biologicals rise</span><span class="row-meta"><span class="publication">Agri-Pulse</span></span><span class="row-date">`,
		"/library":    `<span class="row-title">compositional data</span>`,
		"/slack":      `<span class="row-title">effect sizes</span><span class="row-date">undated</span></a><input class="pick" type="checkbox"`,
		"/undated":    `Nothing here you may read.`,
	} {
		rec := getAs(t, page, "ada@acme.example", target)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("GET %s = %d, lacking %s:\n%s", target, rec.Code, want, body)
		}
		_, list, _ := strings.Cut(body, `<ul class="list"`)
		list, _, _ = strings.Cut(list, "</ul>")
		for _, gone := range []string{`class="excerpt`, `class="byline"`, "→", `class="slots"`, `<a class="ext"`} {
			if strings.Contains(list, gone) {
				t.Errorf("GET %s draws %q in its list", target, gone)
			}
		}
	}
	css := getAs(t, page, "ada@acme.example", "/").Body.String()
	for _, rule := range []string{".row{display:flex;align-items:center;gap:12px;height:36px;", ".list{list-style:none;margin:0 -10px;padding:0}", "border-radius:var(--radius-container);box-shadow:var(--elevation-card)", ".row:hover,.row:focus-visible{background:var(--surface-hover)"} {
		if !strings.Contains(css, rule) {
			t.Errorf("the sheet lacks %q", rule)
		}
	}
}

// The index draws frontRows a page, the next page a link carrying the filter;
// a page past the end draws none and a page that is no number is refused.
func TestTheIndexPagesItsList(t *testing.T) {
	var listed []Entry
	for i := range frontRows + 3 {
		listed = append(listed, Entry{Source: "slack", Title: fmt.Sprint("thread ", i), Locator: fmt.Sprint("slack/", i), Date: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -i).Format(time.DateOnly)})
	}
	page := frontPage(listed, nil)
	first := getAs(t, page, "ada@acme.example", "/?source=slack").Body.String()
	if n := strings.Count(first, `class="row"`); n != frontRows || !strings.Contains(first, `<a class="more" href="./?page=2&amp;source=slack">More</a>`) {
		t.Errorf("the first page draws %d rows, want %d and a link to the second:\n%s", n, frontRows, first)
	}
	second := getAs(t, page, "ada@acme.example", "/?source=slack&page=2").Body.String()
	if n := strings.Count(second, `class="row"`); n != 3 || strings.Contains(second, `class="more"`) || !strings.Contains(second, ">thread 52<") {
		t.Errorf("the second page draws %d rows, want the last 3 and no more", n)
	}
	if rec := getAs(t, page, "ada@acme.example", "/?page=0"); rec.Code != http.StatusBadRequest {
		t.Errorf("page 0 = %d, want 400", rec.Code)
	}
}

// With nothing the reader may read the first page is the search and one line
// saying so — no empty list or count.
func TestAnEmptyFrontPageSaysNothingIsReadableAndCountsNothing(t *testing.T) {
	body := getAs(t, frontPage(nil, summaryOf{}), "ada@acme.example", "/").Body.String()
	for _, want := range []string{`class="search"`, "Nothing here you may read.", `<button class="search-submit" aria-label="Search"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the empty front page lacks %q", want)
		}
	}
	for _, gone := range []string{`id="reading"`, `class="list"`, `class="num">0<`, "Add missing meeting"} {
		if strings.Contains(body, gone) {
			t.Errorf("the empty front page draws %q", gone)
		}
	}
}

// A reader nobody verified sees what is public and is offered no summary and
// no transcript intake.
func TestThePublicFrontPageDrawsOnlyWhatIsPublic(t *testing.T) {
	public := []Entry{frontCorpus[2], frontCorpus[3]}
	body := getAs(t, frontPage(public, summaryOf{}), "", "/").Body.String()
	if got := drawn(body, "standup", "rhizosphere shifts", "biologicals rise", "effect sizes"); !slices.Equal(got, []string{"rhizosphere shifts", "biologicals rise"}) {
		t.Errorf("the public front page draws %v", got)
	}
	for _, gone := range []string{`id="reading"`, "Add missing meeting", "Nothing here you may read"} {
		if strings.Contains(body, gone) {
			t.Errorf("the public front page draws %q", gone)
		}
	}
}

// A summary that could not be read leaves the page whole and draws no
// summary; one stored with no generation time is drawn with none invented.
func TestADegradedFrontPageOmitsWhatCouldNotBeRead(t *testing.T) {
	rec := getAs(t, frontPage(frontCorpus, summaryOf{err: errors.New("bucket down")}), "ada@acme.example", "/")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, `id="reading"`) || strings.Contains(body, "bucket down") {
		t.Errorf("an unread summary: status %d, or drawn or its error shown", rec.Code)
	}
	if !inOrder(body, `class="search"`, `<ul class="list"`, ">standup<") {
		t.Error("an unread summary takes the rest of the page with it")
	}

	undated := summaryOf{shown: true, summary: Summary{Text: "A reading.", Inputs: []Entry{{Title: "standup", Locator: "sha256:aa"}}}}
	body = getAs(t, frontPage(frontCorpus, undated), "ada@acme.example", "/").Body.String()
	if !strings.Contains(body, `id="reading"`) || strings.Contains(body, "generated <span") || strings.Contains(body, "0001-01-01") {
		t.Error("a summary with no generation time is not drawn, or is drawn with an invented one")
	}
}

// On a phone every link standing alone and every control is a 44px target,
// as the shared --control is there: the month's steps, the switches, a
// section's "All …", a source, a row's title, a hit's download, a tag, the
// copy controls, and the menus' buttons, rows and chips' ×. None keeps
// a fixed height under it.
func TestEveryStandaloneTargetIsTheControlHeightOnAPhone(t *testing.T) {
	body := getAs(t, frontPage(frontCorpus, summaryOf{}), "ada@acme.example", "/").Body.String()
	for _, rule := range []string{
		"@media (max-width:640px){.switch,.section-head a,.action,.tag,.sources a,.row-title a,a.row-title,.meta>a:only-child{display:inline-flex;align-items:center;min-height:var(--control)}" +
			".copy{min-height:var(--control)}}",
		"@media (max-width:640px){.menu-button,.menu-item{min-height:var(--control)}.chip-clear{min-width:var(--control);min-height:var(--control);margin:-10px -2px}}",
	} {
		if !strings.Contains(body, rule) {
			t.Errorf("the sheet lacks %q", rule)
		}
	}
	if strings.Contains(body, "min-height:32px") {
		t.Error("a target keeps a fixed 32px under the phone's 44px")
	}
}

// Every control hovers to the
// surface tint, never a second accent hue; a step is a control's size and
// radius (S7, C2).
func TestControlsShowStateOnTheAccentSurfaceAndHoverOnTheTint(t *testing.T) {
	css := getAs(t, frontPage(nil, nil), "ada@acme.example", "/").Body.String()
	for _, rule := range []string{
		".menu-item:hover,.menu-item:focus-visible{background:var(--surface-hover);",
		".step{width:var(--control);height:var(--control);box-sizing:border-box;border:1px solid var(--line);border-radius:var(--radius);",
		".step:hover{background:var(--surface-hover)}",
		".action:hover{background:var(--surface-hover);",
		".control-secondary:hover{background:var(--surface-hover);",
	} {
		if !strings.Contains(css, rule) {
			t.Errorf("the sheet lacks %q", rule)
		}
	}
}

// A chosen menu value is told by more than its tint (WCAG 1.4.11, R2-1): its
// tick fills, a ring for an order or grouping and a square for a filter value.
func TestAChosenMenuValueIsAFilledTickNotATint(t *testing.T) {
	css := getAs(t, frontPage(nil, nil), "ada@acme.example", "/").Body.String()
	for _, rule := range []string{
		"[aria-checked=true]>.menu-tick{border:4px solid var(--brand-text)}",
		"[role=menuitemcheckbox][aria-checked=true]>.menu-tick{border-width:6px}",
	} {
		if !strings.Contains(css, rule) {
			t.Errorf("the sheet lacks %q", rule)
		}
	}
}

// A front page with no summary draws no aside and no two-column grid, so the
// one list takes the canvas; an undated row says so in its date column.
func TestAFrontPageWithoutASummaryIsTheListAlone(t *testing.T) {
	body := getAs(t, frontPage(frontCorpus, summaryOf{}), "ada@acme.example", "/").Body.String()
	for _, gone := range []string{`<aside`, `class="cols"`} {
		if strings.Contains(body, gone) {
			t.Errorf("the front page without a summary draws %q", gone)
		}
	}
	if !strings.Contains(body, `<span class="row-title">effect sizes</span><span class="row-date">undated</span>`) {
		t.Errorf("an undated row is not drawn as undated:\n%s", body)
	}
}

// Every nav page has exactly one h1.
func TestEveryNavPageHasOneH1(t *testing.T) {
	for _, target := range []string{"/", "/meetings", "/feeds"} {
		body := getAs(t, dashboardPage(nil), "ada@acme.example", target).Body.String()
		if n := strings.Count(body, "<h1"); n != 1 {
			t.Errorf("GET %s draws %d h1, want 1", target, n)
		}
	}
}
