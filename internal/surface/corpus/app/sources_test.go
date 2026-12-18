package app

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// The nav is Meetings, then one entry per source the reader holds — sessions,
// Zotero, literature and the feeds, HubSpot, then Slack — each with
// its glyph, its count and how fresh its newest document is: a paper without
// a Date by its publication day, a Zotero item by the day it was added.
func TestTheNavCountsEachTypeAndItsNewestDay(t *testing.T) {
	today := time.Date(2026, 10, 17, 15, 0, 0, 0, time.UTC)
	got := navOf([]Entry{
		{Source: "teams", Locator: "sha256:aa", Date: "2026-10-16"},
		{Source: "slack", Date: "2026-10-17"},
		{Source: "slack", Date: "2026-10-11"},
		{Source: "feed", Date: "2026-10-10"},
		{Source: "literature", Citation: &Citation{Published: "2026-10-16"}},
		{Source: "zotero", Date: "2019", Citation: &Citation{Added: today}},
		{Source: "link"},
		{Source: "hubspot", Date: "2026-10-17"},
		{Source: "sessions", Date: "2026-10-17"},
	}, true, "slack", today)
	want := []web.Link{
		{Label: "Meetings", Href: "meetings", Glyph: "meetings", Count: "1", Meta: "1d ago", Title: "1 you may read, newest 2026-10-16"},
		{Label: "Sessions", Href: "sessions", Glyph: "sessions", Count: "1", Meta: "today", Title: "1 you may read, newest 2026-10-17"},
		{Label: "Zotero", Href: "zotero", Glyph: "zotero", Count: "1", Meta: "today", Title: "1 you may read, newest 2026-10-17"},
		{Label: "Literature", Href: "literature", Glyph: "literature", Count: "1", Meta: "1d ago", Title: "1 you may read, newest 2026-10-16"},
		{Label: "Feeds", Href: "feeds", Glyph: "feed", Count: "1", Meta: "7d ago", Title: "1 you may read, newest 2026-10-10"},
		{Label: "HubSpot", Href: "hubspot", Glyph: "hubspot", Count: "1", Meta: "today", Title: "1 you may read, newest 2026-10-17"},
		{Label: "Slack", Href: "slack", Glyph: "slack", Count: "2", Meta: "today", Title: "2 you may read, newest 2026-10-17", Current: web.CurrentPage},
		{Label: "Links", Href: "link", Glyph: "link", Count: "1", Meta: "undated", Title: "1 you may read"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("nav =\n%+v\nwant\n%+v", got, want)
	}
}

// A source with no dated entry is drawn as undated, not as nothing (I2).
func TestFreshnessOfNoDayIsUndated(t *testing.T) {
	if got := freshness("", time.Now()); got != "undated" {
		t.Errorf(`freshness("") = %q, want "undated"`, got)
	}
}

// A List that did not answer counts nothing: every count is unknown, never 0.
func TestANavNothingWasListedForIsUnknownNotZero(t *testing.T) {
	for _, link := range navOf(nil, false, "front", time.Now()) {
		if link.Count != web.UnknownCount || link.Meta != "" {
			t.Errorf("an unlisted nav entry = %+v, want an unknown count", link)
		}
	}
}

// The nav counts only what List returned: a document the corpus holds but
// MayRead keeps from this reader adds to no count and no entry, and every
// type the index draws has its entry.
func TestTheNavCountsOnlyWhatTheReaderMayRead(t *testing.T) {
	today := time.Now().UTC().Format(time.DateOnly)
	corpus := &listedCorpus{
		fakeCorpus: fakeCorpus{docs: []Document{{Source: "hubspot", Title: "hidden deal", Locator: "hubspot/hidden"}}},
		listed: []Entry{
			{Source: "slack", Title: "listed thread", Locator: "slack/listed", Date: today},
			{Source: "sessions", Title: "a session", Locator: "sessions/1", Date: today},
		},
	}
	page := NewPage(NewAnswers(corpus, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	body := rec.Body.String()
	for _, want := range []string{`href="slack"`, `href="sessions"`, `href="meetings"`, ">listed thread<", ">a session<"} {
		if !strings.Contains(body, want) {
			t.Errorf("the index lacks %s:\n%s", want, body)
		}
	}
	if strings.Contains(body, `href="hubspot"`) || strings.Contains(body, "hidden deal") {
		t.Errorf("the index names a source the reader may not read:\n%s", body)
	}
}

// A reader with no meetings has nothing to date: Meetings counts 0 and says
// nothing of freshness, never "undated".
func TestANavEntryWithNothingInItIsNotUndated(t *testing.T) {
	links := navOf(nil, true, "front", time.Now())
	if links[0].Label != "Meetings" || links[0].Count != "0" || links[0].Meta != "" {
		t.Errorf("an empty Meetings entry = %+v, want count 0 and no meta", links[0])
	}
}
