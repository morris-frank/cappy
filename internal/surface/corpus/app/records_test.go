package app

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// Every row in a listing links only to the document it is, held and the
// reader's to read, opened beside the listing: nothing in a list leaves cappy
// or nests a second link.
func TestEveryRowLinksOnlyItsDocument(t *testing.T) {
	paper := Entry{Source: "literature", Title: "Phage", Locator: "literature/doi/10.1/p", Citation: &Citation{Server: "bioRxiv"}}
	feed := Entry{Source: "feed", Title: "news", Locator: "feeds/x/1", SourceURL: "https://example.com/1"}
	slack := Entry{Source: "slack", Title: "plots", Locator: "slack/channels/C0/messages/1", Held: 2}
	for target, entry := range map[string]Entry{"/literature": paper, "/feeds": feed, "/inbox": slack, "/": slack} {
		_, list, _ := strings.Cut(listingOf(t, target, entry), `<ul class="list"`)
		list, _, _ = strings.Cut(list, "</ul>")
		links := regexp.MustCompile(`href="([^"]*)"`).FindAllStringSubmatch(list, -1)
		if len(links) != 1 || !strings.HasSuffix(links[0][1], "?open="+url.QueryEscape(entry.Locator)) {
			t.Errorf("%s's row links %v, want its document alone", target, links)
		}
	}
}

// Each listing reads without its script: every record is in the HTML the
// server sends, nothing waits hidden for a script to show it, and every
// control is a native details menu of plain links.
func TestEachListingReadsWithoutJavaScript(t *testing.T) {
	listed := []Entry{
		{Source: "literature", Title: "Phage", Locator: "literature/doi/10.1/p", Citation: &Citation{Server: "bioRxiv"}},
		{Source: "literature", Title: "Biochar", Locator: "literature/doi/10.1/b", Citation: &Citation{Server: "PubMed"}},
		{Source: "feed", Title: "Registrations", Locator: "feeds/agri-pulse/1"},
		{Source: "zotero", Title: "zotero/1", Locator: "zotero/1", Citation: &Citation{Title: "Assembly", Authors: []string{"Ackerley, Ruth"}}},
		{Source: "link", Title: "Explainer", Locator: "link/1"},
		{Source: "slack", Title: "plots", Locator: "slack/channels/C0/messages/1"},
	}
	for target, title := range map[string]string{"/literature": "Phage", "/feeds": "Registrations", "/feeds?order=publication": "Registrations", "/library": "Assembly", "/inbox": "plots"} {
		body := listingOf(t, target, listed...)
		if !strings.Contains(body, `<span class="row-title">`+title+`</span>`) {
			t.Errorf("%s does not send %s in its HTML:\n%s", target, title, body)
		}
		for _, hidden := range []string{" hidden", "display:none", "<template", "<noscript"} {
			if strings.Contains(body[strings.Index(body, "<main"):], hidden) {
				t.Errorf("%s hides something until a script runs (%q)", target, hidden)
			}
		}
		menus := regexp.MustCompile(`(?s)<details class="menu">.*?</div></details>`).FindAllString(body, -1)
		if len(menus) == 0 {
			t.Errorf("%s keeps no control:\n%s", target, body)
		}
		for _, menu := range menus {
			if !strings.Contains(menu, `<a class="menu-item"`) || strings.Contains(menu, "<button") {
				t.Errorf("%s has a menu whose choices are not links:\n%s", target, menu)
			}
		}
	}
}
