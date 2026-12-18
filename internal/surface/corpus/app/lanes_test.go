package app

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// openRow is the listing lane's row drawn open, its title.
var openRow = regexp.MustCompile(`<a class="row[^"]*" href="[^"]*" aria-current="true">.*?<span class="row-title">([^<]*)</span>`)

func lanesPage(docs ...Document) *Page {
	return NewPage(NewAnswers(&fakeCorpus{docs: docs}, nil), slog.New(slog.DiscardHandler))
}

// A row opens its item beside the listing: the URL names the listing's state
// and the item, its row is drawn open, the reader lies in the lane beside,
// and its close is the listing as it was (L1). An item nobody may open is the
// show route's 404.
func TestARowOpensItsItemBesideTheListing(t *testing.T) {
	paper := Document{Source: "literature", Title: "phage", Locator: "literature/doi/1", Markdown: "# phage\n\nsoil phage\n", Citation: &Citation{Server: "PubMed"}}
	other := Document{Source: "literature", Title: "biochar", Locator: "literature/doi/2", Markdown: "# biochar\n", Citation: &Citation{Server: "PubMed"}}
	page := lanesPage(paper, other)
	listing := getAs(t, page, "", "/literature?server=PubMed").Body.String()
	if !strings.Contains(listing, `href="literature?server=PubMed&amp;open=literature%2Fdoi%2F1"`) || strings.Contains(listing, `class="lane-reader"`) {
		t.Errorf("the listing's row does not open its item beside it, or a reader is drawn with none open:\n%s", listing)
	}
	body := getAs(t, page, "", "/literature?server=PubMed&open=literature%2Fdoi%2F1").Body.String()
	if m := openRow.FindStringSubmatch(body); m == nil || m[1] != "phage" || strings.Count(body, `aria-current="true"`) != 1 {
		t.Errorf("the open row is not phage's alone:\n%s", body)
	}
	if !inOrder(body, `<div class="lanes lanes-beside lanes-open">`, `<section class="lane lane-list"`, `<div class="lane-reader">`, `<a class="lane-close chrome" href="literature?server=PubMed"`, "soil phage") {
		t.Errorf("the item is not drawn beside its listing with the way back to it:\n%s", body)
	}
	if rec := getAs(t, page, "", "/literature?open=literature%2Fdoi%2F9"); rec.Code != http.StatusNotFound {
		t.Errorf("an item that is not there = %d, want 404", rec.Code)
	}
}

// /show draws the same page: the item open in its own listing, on the page of
// it that holds the item, and a meeting in its month's agenda (L2, L3).
func TestShowDrawsTheItemInItsOwnListing(t *testing.T) {
	var docs []Document
	for i := range listingPage + 5 {
		docs = append(docs, Document{Source: "literature", Title: fmt.Sprintf("paper %03d", i), Locator: fmt.Sprintf("literature/doi/%03d", i), Markdown: "words\n"})
	}
	page := lanesPage(docs...)
	for _, i := range []int{0, listingPage + 4} {
		locator := fmt.Sprintf("literature/doi/%03d", i)
		body := getAs(t, page, "", "/show?locator="+url.QueryEscape(locator)).Body.String()
		if m := openRow.FindStringSubmatch(body); m == nil || m[1] != fmt.Sprintf("paper %03d", i) || !strings.Contains(body, `<h1 id="lane-title">Literature</h1>`) {
			t.Errorf("/show of %s is not open in the page of Literature holding it:\n%s", locator, body)
		}
	}
	standup := meeting("standup", "sha256:aa", "teams", "2026-10-01", "ada@acme.example")
	body := getAs(t, NewPage(NewAnswers(rosteredCorpus{docs: []Document{standup}}, nil), slog.New(slog.DiscardHandler)), "ada@acme.example", "/show?locator=sha256:aa").Body.String()
	if m := openRow.FindStringSubmatch(body); m == nil || m[1] != "standup" || !inOrder(body, "October 2026", `<div class="cal-agenda">`, `<a class="lane-close chrome" href="meetings?month=2026-10"`) {
		t.Errorf("a meeting is not open in its month's agenda:\n%s", body)
	}
}

// The front page and Meetings are the same lanes: the listing first, the
// summary or the grid beside it while nothing is open (L3).
func TestTheFrontPageAndMeetingsAreLanes(t *testing.T) {
	page := dashboardPage(nil)
	for target, beside := range map[string]string{
		"/":                                     "",
		"/meetings?month=2026-10":               "",
		"/meetings?month=2026-10&calendar=grid": `<div class="lane-reader"><section class="lane lane-content"><div class="card cal cal-month">`,
	} {
		body := getAs(t, page, "ada@acme.example", target).Body.String()
		if !strings.Contains(body, `<div class="lanes`) || !strings.Contains(body, `<section class="lane lane-list"`) || beside != "" && !strings.Contains(body, beside) {
			t.Errorf("%s is not the lanes:\n%s", target, body)
		}
	}
}

// A search keeps its listing: the form sends to the listing's own path with
// its parameters, the hits are the listing's alone, and a hit opens beside
// them (S2). The line is one row: no fieldset of modes, no eyebrow, no
// syntax row under it (S1).
func TestASearchKeepsItsListing(t *testing.T) {
	paper := Document{Source: "literature", Title: "phage", Locator: "literature/doi/1", Markdown: "# phage\n\nsoil phage\n", Citation: &Citation{Server: "PubMed"}}
	thread := Document{Source: "slack", Title: "plots", Locator: "slack/channels/C0/messages/1", Markdown: "soil plots\n"}
	body := getAs(t, lanesPage(paper, thread), "", "/literature?server=PubMed&query=soil").Body.String()
	for _, want := range []string{
		`<form action="literature" method="get" class="search" role="search">`,
		`<input type="hidden" name="server" value="PubMed">`,
		`href="literature?query=soil&amp;server=PubMed&amp;open=literature%2Fdoi%2F1"`,
		`<span class="num">1</span> hits for “soil”`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("a search on Literature lacks %s:\n%s", want, body)
		}
	}
	for _, gone := range []string{">plots<", `<fieldset class="mode">`, "Search by exact words", `class="segmented"`, `<a class="back chrome"`, `<summary>Query syntax</summary>`} {
		if strings.Contains(body, gone) {
			t.Errorf("a search on Literature draws %q", gone)
		}
	}
}

// A lane opening eases over 350ms, and only the lanes move: the root is not
// captured, so no whole page cross-fades, and each lane's old content is gone
// at once, never ghosted over the new; reduced motion has no transition.
func TestOnlyTheLanesTransition(t *testing.T) {
	body := getAs(t, lanesPage(), "", "/").Body.String()
	_, motion, ok := strings.Cut(body, "@media (prefers-reduced-motion:no-preference){\n@view-transition{navigation:auto}")
	motion, _, _ = strings.Cut(motion, "\n}\n")
	if !ok {
		t.Fatalf("the cross-document transition is not under no-preference:\n%s", body)
	}
	for _, want := range []string{
		":root{view-transition-name:none}",
		".lane-list{view-transition-name:lane-list}.lane-content{view-transition-name:lane-content}.lane-aside{view-transition-name:lane-aside}",
		"::view-transition-group(*){animation-duration:350ms;",
		"::view-transition-old(*){animation:none;opacity:0}",
		"::view-transition-new(*){animation:none;",
	} {
		if !strings.Contains(motion, want) {
			t.Errorf("the transition lacks %q:\n%s", want, motion)
		}
	}
	if strings.Contains(motion, "(root)") || strings.Contains(motion, "lane-reader") || strings.Count(body, "@view-transition") != 1 {
		t.Errorf("the root or the whole reader lane transitions:\n%s", motion)
	}
}

// The listing lane is headed by its source and count on a row of its own;
// the front, no source, draws no visible heading. With an item open the
// rail's counts and ages fade and fold and the rail narrows, by the open
// lanes alone, so closing the item brings them back. A row's publication is
// muted, never the link's blue, and its date follows its words.
func TestTheListingLaneIsHeadedAndTheRailYieldsToAnOpenItem(t *testing.T) {
	paper := Document{Source: "literature", Title: "phage", Locator: "literature/doi/1", Markdown: "# phage\n", Citation: &Citation{Server: "PubMed"}}
	page := lanesPage(paper)
	front := getAs(t, page, "", "/").Body.String()
	if !strings.Contains(front, `<h1 id="lane-title" class="vh">Everything</h1>`) || strings.Contains(front, `<h1 id="lane-title">Everything</h1>`) {
		t.Errorf("the front draws a visible Everything heading:\n%s", front)
	}
	body := getAs(t, page, "", "/literature?open=literature%2Fdoi%2F1").Body.String()
	if !inOrder(body, `<section class="lane lane-list" aria-labelledby="lane-title"><div class="lane-head"><h1 id="lane-title">Literature</h1>`, `lane-sub-count num">1</span>`, `<div class="lane-tools">`) {
		t.Errorf("the listing lane is not headed by its source and count:\n%s", body)
	}
	for _, want := range []string{
		"padding:0 16px;border-bottom:1px solid var(--rule)}",
		".shell:has(.lanes-open){grid-template-columns:150px minmax(0,1fr)}",
		".shell:has(.lanes-open) :is(.shell-count,.shell-meta){opacity:0;",
		".publication{color:var(--muted)}",
		".row-date{flex:none;margin-left:auto;",
		".mode-toggle[aria-pressed=true]{color:var(--brand-text)}",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page's style lacks %q", want)
		}
	}
	if strings.Contains(body, "width:6.5em") || strings.Contains(body, "mode-toggle[aria-pressed=true]{background") || strings.Contains(body, "mode-toggle[aria-pressed=true]::after") || !strings.Contains(body, `<svg class="icon icon-meaning"`) {
		t.Errorf("the date keeps its wide column, or the pressed toggle a ground or a dot, or the meaning toggle not its own glyph")
	}
}
