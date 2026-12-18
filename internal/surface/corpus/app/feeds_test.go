package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func feedDoc(publication, guid, title, when string) Document {
	return Document{Source: "feed", Title: title, Locator: "feeds/" + publication + "/" + guid, Markdown: "---\ntype: note\ndate: " + when + "\nsourceKind: \"feed\"\n---\n<!-- mario:begin -->\n# " + title + "\n\nWords.\n<!-- mario:end -->\n"}
}

// The Filter menu's Publication values are links: one named shows only it,
// two named show both, and the listing's other parameters ride along.
func TestTheFeedFilterShowsOnlyThePublicationsNamed(t *testing.T) {
	docs := []Document{feedDoc("agfunder", "1", "Seed round", "2026-10-02"), feedDoc("nature", "2", "Soil carbon", "2026-10-01"), feedDoc("wur", "3", "Field day", "2026-09-30")}

	all := indexBody(t, "/feeds", docs...)
	for _, want := range []string{`aria-checked="false" href="feeds?feed=agfunder"`, `aria-checked="false" href="feeds?feed=nature"`, "Seed round", "Soil carbon", "Field day"} {
		if !strings.Contains(all, want) {
			t.Errorf("the unfiltered section lacks %q:\n%s", want, all)
		}
	}

	only := indexBody(t, "/feeds?feed=nature&source=feed", docs...)
	if !strings.Contains(only, "Soil carbon") || strings.Contains(only, "Seed round") || strings.Contains(only, "Field day") {
		t.Errorf("feed=nature shows more or less than nature:\n%s", only)
	}
	for _, want := range []string{`aria-checked="true" href="feeds?source=feed"`, `aria-checked="false" href="feeds?feed=nature,agfunder&amp;source=feed"`} {
		if !strings.Contains(only, want) {
			t.Errorf("the filtered menu lacks %q:\n%s", want, only)
		}
	}

	hidden := indexBody(t, "/feeds?feed=agfunder,wur", docs...)
	if strings.Contains(hidden, "Soil carbon") || !strings.Contains(hidden, "Seed round") || !strings.Contains(hidden, "Field day") {
		t.Errorf("leaving nature out does not hide only it:\n%s", hidden)
	}
}

// A filter that leaves nothing still draws its menu and chip, so it can be undone.
func TestAFeedFilterLeavingNothingKeepsItsForm(t *testing.T) {
	section := indexBody(t, "/feeds?feed=gone", feedDoc("nature", "2", "Soil carbon", "2026-10-01"))
	if !strings.Contains(section, `href="feeds?feed=gone,nature"`) || !strings.Contains(section, `<a class="chip-clear" href="feeds"`) || strings.Contains(section, "Soil carbon") {
		t.Errorf("the emptied section lost its menu or chip or kept the entry:\n%s", section)
	}
}

// The full listing is filtered as the index is.
func TestTheFeedsListingHonoursTheFeedFilter(t *testing.T) {
	body := indexBody(t, "/feeds?feed=nature", feedDoc("agfunder", "1", "Seed round", "2026-10-02"), feedDoc("nature", "2", "Soil carbon", "2026-10-01"))
	if !strings.Contains(body, "Soil carbon") || strings.Contains(body, "Seed round") {
		t.Errorf("the listing ignores the feed filter:\n%s", body)
	}
}

// The full listing's Display menu groups it: newest first, as List answers,
// or by publication, the groups by name; an order it does not know is refused.
func TestTheFeedsListingOrdersNewestFirstOrByPublication(t *testing.T) {
	docs := []Document{feedDoc("wur", "3", "Field day", "2026-10-03"), feedDoc("agfunder", "1", "Seed round", "2026-10-02"), feedDoc("wur", "4", "Open day", "2026-10-01")}

	newest := indexBody(t, "/feeds", docs...)
	for _, want := range []string{
		`<p class="menu-head">Grouping</p>`, `aria-checked="true" href="feeds"`, `aria-checked="false" href="feeds?group=publication"`,
	} {
		if !strings.Contains(newest, want) {
			t.Errorf("the listing's Display menu lacks %q:\n%s", want, newest)
		}
	}
	if !inOrder(newest, "Field day", "Seed round", "Open day") {
		t.Errorf("newest first is not List's order:\n%s", newest)
	}

	grouped := indexBody(t, "/feeds?group=publication", docs...)
	if !strings.Contains(grouped, `aria-checked="true" href="feeds?group=publication"`) || !inOrder(grouped, "<h2>agfunder", "Seed round", "<h2>wur", "Field day", "Open day") {
		t.Errorf("by publication is not grouped by name, newest first in each:\n%s", grouped)
	}

	rec := httptest.NewRecorder()
	NewPage(NewAnswers(&fakeCorpus{docs: docs}, nil), nil).Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/feeds?order=oldest", nil))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown order = %d, want 400", rec.Code)
	}
}

// inOrder is whether each of words appears in body after the one before it.
func inOrder(body string, words ...string) bool {
	at := 0
	for _, word := range words {
		i := strings.Index(body[at:], word)
		if i < 0 {
			return false
		}
		at += i + len(word)
	}
	return true
}

// fakeIcons holds two icons, agfundernews.com's and news.google.com's, names
// them the sites of agfunder's and watch-soil's feeds, wur's being one whose
// icon is not held, and holds agfunder's feed title.
type fakeIcons struct{}

func (fakeIcons) Index(context.Context) (IconIndex, error) {
	return IconIndex{
		Sites:  map[string]string{"watch-soil": "news.google.com", "agfunder": "agfundernews.com", "wur": "wur.nl"},
		Held:   map[string]bool{"agfundernews.com": true, "news.google.com": true},
		Titles: map[string]string{"agfunder": "AgFunderNews"},
	}, nil
}

func (fakeIcons) Icon(_ context.Context, host string) (Icon, bool, error) {
	if host != "agfundernews.com" {
		return Icon{}, false, nil
	}
	return Icon{MediaType: "image/png", Data: []byte("\x89PNG")}, true, nil
}

func iconBody(t *testing.T, target string, docs ...Document) string {
	t.Helper()
	page := NewPage(NewAnswers(&fakeCorpus{docs: docs}, nil), nil).WithIcons(fakeIcons{})
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", target, rec.Code)
	}
	return rec.Body.String()
}

func linkedFeedDoc(publication, guid, title, when, sourceURL string) Document {
	d := feedDoc(publication, guid, title, when)
	d.Markdown = strings.Replace(d.Markdown, "sourceKind:", "sourceUrl: \""+sourceURL+"\"\nsourceKind:", 1)
	return d
}

// A feed entry's row starts with the feed's mark, as every row starts with
// its source's, and its publication badge carries its publication's one
// icon, from this server: its feed's own site's, never the site an entry
// links to, so every row of one publication draws the same. A publication's
// checkbox draws the same badge; a site whose icon is not held draws none. A
// badge names its feed by the title the feed gave itself, else by its name.
func TestAFeedEntryDrawsItsPublicationsIcon(t *testing.T) {
	const img = `<img class="favicon" src="icon?host=agfundernews.com" alt="" width="16" height="16">`
	const google = `<img class="favicon" src="icon?host=news.google.com" alt="" width="16" height="16">`
	docs := []Document{
		linkedFeedDoc("watch-soil", "g1", "Biochar trial", "2026-10-03", "https://www.agfundernews.com/biochar"),
		linkedFeedDoc("watch-soil", "g2", "Peptide trial", "2026-10-03", "https://bioengineer.org/peptide"),
		linkedFeedDoc("agfunder", "1", "Seed round", "2026-10-02", "https://www.agfundernews.com/seed"),
		linkedFeedDoc("wur", "2", "Field day", "2026-10-01", "https://wur.nl/field"),
	}
	for target, icons := range map[string]int{"/": 3, "/feeds": 5} {
		body := iconBody(t, target, docs...)
		for _, want := range []string{
			`<span class="row-title">Biochar trial</span><span class="row-meta"><span class="publication">` + google + `watch-soil</span></span>`,
			`<span class="row-title">Peptide trial</span><span class="row-meta"><span class="publication">` + google + `watch-soil</span></span>`,
			`<span class="row-title">Seed round</span><span class="row-meta"><span class="publication">` + img + `AgFunderNews</span></span>`,
			`<span class="row-title">Field day</span><span class="row-meta"><span class="publication">wur</span></span>`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("GET %s lacks %q:\n%s", target, want, body)
			}
		}
		if strings.Contains(body, `<span class="row-lead" title="feed"><img`) {
			t.Errorf("GET %s leads a row with a favicon, not the source's glyph", target)
		}
		if got := strings.Count(body, `class="favicon"`); got != icons {
			t.Errorf("GET %s draws %d icons, want %d", target, got, icons)
		}
	}
	feeds := iconBody(t, "/feeds", docs...)
	for _, want := range []string{`<span class="menu-word"><span class="publication">` + img + `AgFunderNews</span></span>`, `<span class="menu-word"><span class="publication">` + google + `watch-soil</span></span>`, `<span class="menu-word"><span class="publication">wur</span></span>`} {
		if !strings.Contains(feeds, want) {
			t.Errorf("/feeds lacks %q", want)
		}
	}
}

// /icon answers a held icon's bytes as its type, never sniffed and cached a
// day, and anything else 404, as a page without icons does.
func TestTheIconRouteServesOnlyAHeldIcon(t *testing.T) {
	handler := NewPage(NewAnswers(&fakeCorpus{}, nil), nil).WithIcons(fakeIcons{}).Handler()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/icon?host=agfundernews.com", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "\x89PNG" {
		t.Fatalf("GET /icon = %d %q", rec.Code, rec.Body.String())
	}
	for header, want := range map[string]string{
		"Content-Type":            "image/png",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "default-src 'none'",
		"Cache-Control":           "private, max-age=86400",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	for _, target := range []string{"/icon?host=wur.nl", "/icon?host=..%2fconfig.toml", "/icon"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
	}
	rec = httptest.NewRecorder()
	NewPage(NewAnswers(&fakeCorpus{}, nil), nil).Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/icon?host=agfundernews.com", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /icon without icons = %d, want 404", rec.Code)
	}
}

type fakeTopics map[string]TopicSorting

func (f fakeTopics) Topics(context.Context) (map[string]TopicSorting, error) { return f, nil }

// /feeds narrows by the topic a model sorted each entry under, counting
// each: an entry sorted under none and one not yet sorted are apart, the
// legend marking the topics a model's inference.
func TestTheFeedsListingNarrowsByTopic(t *testing.T) {
	docs := []Document{feedDoc("agfunder", "1", "Peptide trial", "2026-10-02"), feedDoc("agfunder", "2", "Tractor sales", "2026-10-01"), feedDoc("wur", "3", "Field day", "2026-09-30")}
	topics := fakeTopics{"feeds/agfunder/1": {Topic: "biocontrol", Model: "typesafe/jev-1.14"}, "feeds/agfunder/2": {Model: "typesafe/jev-1.14"}}
	list := []Topic{{Name: "biocontrol", Label: "Biocontrol & antifungal peptides", Icon: "✚", Colour: "ok"}, {Name: "market", Label: "Market & deals", Icon: "¤", Colour: "warn"}}
	get := func(target string) string {
		page := NewPage(NewAnswers(&fakeCorpus{docs: docs}, nil), nil).WithTopics(topics, list)
		return getAs(t, page, "", target).Body.String()
	}
	all := get("/feeds")
	for _, want := range []string{
		`<span class="menu-word">Topic <span class="claim claim-inferred">`,
		`href="feeds?topic=biocontrol"><span class="menu-tick" aria-hidden="true"></span><span class="topic-icon topic-ok" aria-hidden="true">✚</span><span class="menu-word">Biocontrol &amp; antifungal peptides</span><span class="num">1</span>`,
		`href="feeds?topic=none"><span class="menu-tick" aria-hidden="true"></span><span class="menu-word">None</span><span class="num">1</span>`,
		`href="feeds?topic=unsorted"><span class="menu-tick" aria-hidden="true"></span><span class="menu-word">Not yet sorted</span><span class="num">1</span>`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("/feeds lacks %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, `topic=market`) {
		t.Error("/feeds offers a topic holding nothing")
	}
	if only := get("/feeds?topic=biocontrol"); !strings.Contains(only, "Peptide trial") || strings.Contains(only, "Tractor sales") || strings.Contains(only, "Field day") {
		t.Errorf("topic=biocontrol shows more or less than its one entry:\n%s", only)
	}
	if none := get("/feeds?topic=none"); !strings.Contains(none, "Tractor sales") || strings.Contains(none, "Field day") {
		t.Errorf("topic=none mixes in the unsorted:\n%s", none)
	}
}

// Each topic colour is a rule of the page's sheet drawn only from tokens the
// sheet defines, a topic's chip its colour's ground under its ink.
func TestEachTopicColourIsARuleOverTheSheetsTokens(t *testing.T) {
	sheet, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	defined := string(corpusTokens) + string(sheet)
	for _, colour := range topicColours {
		rule := regexp.MustCompile(`\.topic-` + colour + `\{([^}]*)\}`).FindSubmatch(sheet)
		if rule == nil {
			t.Errorf("the sheet draws no .topic-%s", colour)
			continue
		}
		vars := regexp.MustCompile(`var\(--([a-z-]+)\)`).FindAllSubmatch(rule[1], -1)
		if len(vars) != 2 {
			t.Errorf(".topic-%s reads %d tokens, want its ground and its ink", colour, len(vars))
		}
		for _, v := range vars {
			if !strings.Contains(defined, "--"+string(v[1])+":") {
				t.Errorf(".topic-%s reads --%s, which the sheet never defines", colour, v[1])
			}
		}
	}
	if IsTopicColour("lime") || !IsTopicColour("ok") {
		t.Error("IsTopicColour admits a colour the sheet does not draw, or refuses one it does")
	}
}
