package app

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// isoDay is an ISO day as words a reader sees, never inside a tag.
var isoDay = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)

// Every value of a kind is drawn one way wherever it appears: a row's and an
// aside's dates never as ISO strings, a source by its catalogue label, a
// feed's publication as its badge linking its listing, a bare link in a body
// by its short address, and an id as its chip.
func TestEveryEntityIsDrawnOneWay(t *testing.T) {
	message := Document{Source: "hubspot", Title: "Space station", Locator: "conversations/threads/1/messages/2", Markdown: "---\n" +
		"title: \"Space station\"\ndate: 2026-11-23\noccurredAt: 2026-11-23T01:32:40Z\nsourceKind: \"hubspot\"\n---\n# Space station\n\nSee https://www.example.org/a/very/long/path/to/the/report.pdf now.\n"}
	entry := linkedFeedDoc("agfunder", "1", "Seed round", "2026-10-02", "https://www.agfundernews.com/seed")
	entry.Markdown = strings.Replace(entry.Markdown, "date: 2026-10-02\n", "date: 2026-10-02\noccurredAt: 2026-10-02T05:01:57Z\n", 1)

	reader := showBody(t, message)
	aside := between(reader, `<aside class="lane lane-aside show-side"`, "</aside>")
	if day := isoDay.FindString(visible(aside)); day != "" {
		t.Errorf("the aside prints the ISO day %q:\n%s", day, aside)
	}
	if !strings.Contains(aside, "</svg>HubSpot</span>") || strings.Contains(visible(aside), "hubspot") {
		t.Errorf("the reader's source row is not its catalogue label:\n%s", aside)
	}
	article := between(reader, `<article class="card prose">`, "</article>")
	if want := `<a href="https://www.example.org/a/very/long/path/to/the/report.pdf" rel="nofollow">example.org/…/report.pdf</a>`; !strings.Contains(article, want) {
		t.Errorf("the body's bare link is not its short address, want %q:\n%s", want, article)
	}

	feed := iconBody(t, "/show?locator="+url.QueryEscape(entry.Locator), entry)
	if want := `<dt>Publication</dt><dd><a href="/feeds?feed=agfunder"><span class="publication"><img class="favicon" src="icon?host=agfundernews.com"`; !strings.Contains(feed, want) {
		t.Errorf("the feed entry's aside lacks its publication badge %q:\n%s", want, feed)
	}
	if day := isoDay.FindString(visible(between(feed, `<aside class="lane lane-aside show-side"`, "</aside>"))); day != "" {
		t.Errorf("the feed entry's aside prints the ISO day %q", day)
	}

	for _, target := range []string{"/", "/feeds", "/hubspot"} {
		rows := between(iconBody(t, target, message, entry), `<ul class="list"`, "</ul>")
		if rows == "" {
			t.Fatalf("GET %s draws no rows", target)
		}
		if day := isoDay.FindString(visible(rows)); day != "" {
			t.Errorf("GET %s's rows print the ISO day %q:\n%s", target, day, rows)
		}
	}

	session := showBody(t, sessionDoc())
	if !strings.Contains(session, `<dt>Session</dt><dd><span class="copy id"`) || isoDay.MatchString(visible(between(session, `<aside class="lane lane-aside show-side"`, "</aside>"))) {
		t.Errorf("the session's aside draws no id chip, or an ISO day:\n%s", session)
	}
}
