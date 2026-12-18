package app

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

// A listing holds its section's entries alone: a named section by kind, the
// undated meetings by their missing date, a source's by its name but never
// a meeting it also files.
func TestAListingSelectsItsSection(t *testing.T) {
	listed := []Entry{
		{Source: "slack", Title: "a thread", Locator: "slack/1", Date: "2026-11-02"},
		{Source: "hubspot", Title: "an invoice", Locator: "conversations/threads/1/messages/1", Date: "2026-11-01"},
		{Source: "literature", Title: "a preprint", Locator: "literature/1", Date: "2026-11-03"},
		{Source: "slack", Title: "a dated huddle", Locator: "sha256:aa", Date: "2026-11-04"},
		{Source: "teams", Title: "an undated standup", Locator: "sha256:bb"},
	}
	for _, c := range []struct {
		target   string
		has, not []string
	}{
		{"/inbox", []string{">a thread<", ">an invoice<"}, []string{">a preprint<", ">a dated huddle<", ">an undated standup<"}},
		{"/undated", []string{">an undated standup<"}, []string{">a dated huddle<", ">a thread<"}},
		{"/slack", []string{">a thread<"}, []string{">a dated huddle<", ">an invoice<"}},
	} {
		body := listingOf(t, c.target, listed...)
		for _, want := range c.has {
			if !strings.Contains(body, want) {
				t.Errorf("%s lacks %q:\n%s", c.target, want, body)
			}
		}
		for _, unwanted := range c.not {
			if strings.Contains(body, unwanted) {
				t.Errorf("%s holds %q:\n%s", c.target, unwanted, body)
			}
		}
	}
}

// Each order a listing offers draws its entries in it: sessions by most
// turns or largest, an uncounted session last; feeds by publication.
func TestAListingDrawsEachOrder(t *testing.T) {
	sessions := []Entry{
		{Source: "sessions", Title: "uncounted", Locator: "claude-code/u", Date: "2026-11-05"},
		{Source: "sessions", Title: "chatty", Locator: "claude-code/c", Date: "2026-11-01", Session: &SessionFacts{Turns: 90, Bytes: 10}},
		{Source: "sessions", Title: "bulky", Locator: "claude-code/b", Date: "2026-11-02", Session: &SessionFacts{Turns: 5, Bytes: 900}},
	}
	if body := listingOf(t, "/sessions", sessions...); !inOrder(body, ">uncounted<", ">bulky<", ">chatty<") {
		t.Errorf("the sessions are not newest first:\n%s", body)
	}
	if body := listingOf(t, "/sessions?order=turns", sessions...); !inOrder(body, ">chatty<", ">bulky<", ">uncounted<") {
		t.Errorf("order=turns is not most turns first:\n%s", body)
	}
	if body := listingOf(t, "/sessions?order=size", sessions...); !inOrder(body, ">bulky<", ">chatty<", ">uncounted<") {
		t.Errorf("order=size is not largest first:\n%s", body)
	}
	feeds := []Entry{
		{Source: "feed", Title: "wur news", Locator: "feeds/wur/1", Date: "2026-11-03"},
		{Source: "feed", Title: "agfunder news", Locator: "feeds/agfunder/1", Date: "2026-11-01"},
	}
	if body := listingOf(t, "/feeds?order=feed", feeds...); !inOrder(body, ">agfunder news<", ">wur news<") {
		t.Errorf("order=feed is not by publication:\n%s", body)
	}
}

// Each grouping a listing offers heads its paged entries by their value, an
// old feeds URL's order=publication included.
func TestAListingDrawsEachGrouping(t *testing.T) {
	for _, c := range []struct {
		target string
		listed []Entry
		order  []string
	}{
		{"/feeds?group=publication", []Entry{
			{Source: "feed", Title: "wur news", Locator: "feeds/wur/1", Date: "2026-11-03"},
			{Source: "feed", Title: "agfunder news", Locator: "feeds/agfunder/1", Date: "2026-11-01"},
		}, []string{"<h2>agfunder", ">agfunder news<", "<h2>wur", ">wur news<"}},
		{"/feeds?order=publication", []Entry{
			{Source: "feed", Title: "wur news", Locator: "feeds/wur/1", Date: "2026-11-03"},
			{Source: "feed", Title: "agfunder news", Locator: "feeds/agfunder/1", Date: "2026-11-01"},
		}, []string{"<h2>agfunder", ">agfunder news<", "<h2>wur", ">wur news<"}},
		{"/inbox?group=channel", []Entry{
			{Source: "slack", Title: "lab batch", Locator: "slack/channels/C0LAB/messages/1", Date: "2026-11-02", ChannelName: "#lab (C0LAB)"},
			{Source: "slack", Title: "trial plots", Locator: "slack/channels/C0TRIALS/messages/2", Date: "2026-11-01", ChannelName: "#trials (C0TRIALS)"},
		}, []string{"<h2>#lab", ">lab batch<", "<h2>#trials", ">trial plots<"}},
		{"/literature?group=server", []Entry{
			{Source: "literature", Title: "a preprint", Locator: "literature/1", Date: "2026-11-02", Citation: &Citation{Title: "a preprint", Server: "bioRxiv"}},
			{Source: "literature", Title: "a paper", Locator: "literature/2", Date: "2026-11-01"},
		}, []string{"<h2>Server not named", ">a paper<", "<h2>bioRxiv", ">a preprint<"}},
		{"/library?group=source", []Entry{
			{Source: "link", Title: "an explainer", Locator: "link/1", Date: "2026-11-02"},
			{Source: "zotero", Title: "a reference", Locator: "zotero/groups/1/items/A", Date: "2026-11-01", Citation: &Citation{Title: "a reference"}},
		}, []string{"<h2>" + (Entry{Source: "link"}).SourceLabel(), ">an explainer<", "<h2>" + (Entry{Source: "zotero"}).SourceLabel(), ">a reference<"}},
		{"/zotero?group=type", []Entry{
			{Source: "zotero", Title: "a book", Locator: "zotero/groups/1/items/B", Date: "2026-11-02", Citation: &Citation{Title: "a book", ItemType: "book"}},
			{Source: "zotero", Title: "an article", Locator: "zotero/groups/1/items/A", Date: "2026-11-01", Citation: &Citation{Title: "an article", ItemType: "journalArticle"}},
		}, []string{"<h2>book", ">a book<", "<h2>journalArticle", ">an article<"}},
	} {
		if body := listingOf(t, c.target, c.listed...); !inOrder(body, c.order...) {
			t.Errorf("%s is not grouped as %q:\n%s", c.target, c.order, body)
		}
	}
}

// A mode, an order, a grouping or a page the listing does not know is
// refused; a known mode is drawn.
func TestAListingRefusesWhatItDoesNotKnow(t *testing.T) {
	page := NewPage(NewAnswers(&listedCorpus{listed: []Entry{{Source: "slack", Title: "a thread", Locator: "slack/1"}}}, nil), slog.New(slog.DiscardHandler))
	for target, want := range map[string]int{
		"/inbox?mode=exact":   http.StatusOK,
		"/inbox?mode=meaning": http.StatusOK,
		"/inbox?mode=fuzzy":   http.StatusBadRequest,
		"/inbox?order=oldest": http.StatusBadRequest,
		"/inbox?group=server": http.StatusBadRequest,
		"/inbox?page=0":       http.StatusBadRequest,
		"/feeds?order=turns":  http.StatusBadRequest,
	} {
		if rec := getAs(t, page, "", target); rec.Code != want {
			t.Errorf("%s = %d, want %d: %s", target, rec.Code, want, rec.Body)
		}
	}
	if body := getAs(t, page, "", "/inbox?mode=fuzzy").Body.String(); !strings.Contains(body, "a mode is exact or meaning: fuzzy") {
		t.Errorf("a refused mode does not say why: %s", body)
	}
}

// A deep link to an entry past the first page, with no page asked, lands on
// the page that holds it; a page asked is kept.
func TestADeepLinkLandsOnTheEntrysPage(t *testing.T) {
	var listed []Entry
	for i := range listingPage + 50 {
		listed = append(listed, Entry{Source: "slack", Title: fmt.Sprintf("message %03d", i), Locator: fmt.Sprintf("slack/%03d", i), Date: day("2026-11-01").AddDate(0, 0, -i).Format("2006-01-02")})
	}
	deep := listed[listingPage+20]
	corpus := &listedCorpus{fakeCorpus: fakeCorpus{docs: []Document{{Source: deep.Source, Title: deep.Title, Locator: deep.Locator}}}, listed: listed}
	page := NewPage(NewAnswers(corpus, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))

	for _, target := range []string{"/inbox?open=" + deep.Locator, "/show?locator=" + deep.Locator} {
		body := getAs(t, page, "", target).Body.String()
		if !strings.Contains(body, ">message 249<") || strings.Contains(body, ">message 000<") {
			t.Errorf("%s does not land on the second page:\n%s", target, body)
		}
	}
	if body := getAs(t, page, "", "/inbox?page=1&open="+deep.Locator).Body.String(); !strings.Contains(body, ">message 000<") || strings.Contains(body, ">message 249<") {
		t.Errorf("a page asked is not kept:\n%s", body)
	}
}
