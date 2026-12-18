package feed_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/feed"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "feed", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Seed World's real RSS 2.0, trimmed to two items: the RSS elements are read,
// the namespaced ones beside them (atom:link, media:title) are not mistaken
// for them, and dc:creator is the author WordPress writes.
func TestParseReadsAnRSSDocument(t *testing.T) {
	doc, err := feed.Parse(fixture(t, "seedworld.rss"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	entries := doc.Entries
	if doc.Title != "Seed World" {
		t.Errorf("Title = %q, want the channel's title", doc.Title)
	}
	if len(entries) != 2 {
		t.Fatalf("Parse() = %d entries, want 2", len(entries))
	}
	got := entries[0]
	if got.GUID != "https://www.seedworld.com/?p=127708" {
		t.Errorf("GUID = %q, want the item's guid", got.GUID)
	}
	if got.Title != "Euroseeds Urges Focus on Variety Performance in Organic Breeding Rules" {
		t.Errorf("Title = %q", got.Title)
	}
	if got.Link != "https://www.seedworld.com/europe/2026/10/02/organic-breeding-rules-variety-choice/" {
		t.Errorf("Link = %q", got.Link)
	}
	if want := time.Date(2026, 10, 2, 15, 4, 5, 0, time.UTC); !got.Published.Equal(want) {
		t.Errorf("Published = %v, want %v", got.Published, want)
	}
	if got.Author != "Seed World Staff" {
		t.Errorf("Author = %q, want dc:creator", got.Author)
	}
	if !slices.Contains(got.Categories, "Organics") || len(got.Categories) != 6 {
		t.Errorf("Categories = %v, want the item's six", got.Categories)
	}
	if got.Summary == "" {
		t.Error("Summary is empty, want the item's description")
	}
}

// A summary is the feed's own words without its markup: Seed World's CDATA
// HTML and GitHub's entity-escaped Atom content read as plain text.
func TestPlainSummaryIsTheFeedsWordsWithoutMarkup(t *testing.T) {
	rssDoc, err := feed.Parse(fixture(t, "seedworld.rss"))
	if err != nil {
		t.Fatal(err)
	}
	got := rssDoc.Entries[0].PlainSummary()
	if want := "Euroseeds is urging EU policymakers to keep organic breeding rules focused on variety performance, warning that additional breeding-process requirements could raise costs, reduce genetic access and limit farmers’ variety choice. The post Euroseeds Urges Focus on Variety Performance in Organic Breeding Rules appeared first on Seed World."; got != want {
		t.Errorf("PlainSummary() = %q, want %q", got, want)
	}
	atomDoc, err := feed.Parse(fixture(t, "go-releases.atom"))
	if err != nil {
		t.Fatal(err)
	}
	if got := atomDoc.Entries[0].PlainSummary(); !strings.HasPrefix(got, "Change-Id: I14348d1dc655281274a8731f077ae62725175397") || strings.ContainsAny(got, "<>\n") {
		t.Errorf("PlainSummary() = %q, want the content's text on one line", got)
	}
}

// GitHub's real Atom, trimmed to two entries: an entry with no <published>
// is dated by <updated>, and its summary is its content where it has no
// <summary>.
func TestParseReadsAnAtomDocument(t *testing.T) {
	doc, err := feed.Parse(fixture(t, "go-releases.atom"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	entries := doc.Entries
	if doc.Title != "Release notes from go" {
		t.Errorf("Title = %q, want the feed's title", doc.Title)
	}
	if len(entries) != 2 {
		t.Fatalf("Parse() = %d entries, want 2", len(entries))
	}
	got := entries[0]
	if got.GUID != "tag:github.com,2008:Repository/23096959/go1.27.1" {
		t.Errorf("GUID = %q, want the entry's id", got.GUID)
	}
	if got.Link != "https://github.com/golang/go/releases/tag/go1.27.1" {
		t.Errorf("Link = %q, want the alternate link", got.Link)
	}
	if want := time.Date(2026, 9, 1, 19, 52, 53, 0, time.UTC); !got.Published.Equal(want) {
		t.Errorf("Published = %v, want %v", got.Published, want)
	}
	if got.Author != "gopherbot" || got.Summary == "" {
		t.Errorf("Author = %q, Summary = %q; want the author's name and the content", got.Author, got.Summary)
	}
}

// Nature Microbiology's real RSS 1.0, trimmed to two items: an item is
// named by its rdf:about, dated by a bare dc:date, and summarised by its
// content:encoded where it carries no <description>.
func TestParseReadsAnRDFDocument(t *testing.T) {
	doc, err := feed.Parse(fixture(t, "nature-microbiology.rdf"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	entries := doc.Entries
	if doc.Title != "Nature Microbiology" {
		t.Errorf("Title = %q, want the channel's title", doc.Title)
	}
	if len(entries) != 2 {
		t.Fatalf("Parse() = %d entries, want 2", len(entries))
	}
	got := entries[1]
	if got.GUID != "https://www.nature.com/articles/s41564-026-02501-5" || got.Link != got.GUID {
		t.Errorf("GUID = %q, Link = %q; want the item's rdf:about and link", got.GUID, got.Link)
	}
	if got.Title != "A conserved GTPase complex gates exocytosis for defence and parasitism across alveolates" {
		t.Errorf("Title = %q", got.Title)
	}
	if want := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC); !got.Published.Equal(want) {
		t.Errorf("Published = %v, want %v", got.Published, want)
	}
	if !strings.HasPrefix(got.Author, "Marta Mendonça Cova, Lucas Morley") {
		t.Errorf("Author = %q, want the dc:creators", got.Author)
	}
	if !strings.Contains(got.Summary, "Toxoplasma") {
		t.Errorf("Summary = %q, want the content:encoded", got.Summary)
	}
}

func TestParseRefusesWhatIsNoFeed(t *testing.T) {
	if _, err := feed.Parse([]byte(`<html><body>sign in</body></html>`)); !errors.Is(err, feed.ErrNotAFeed) {
		t.Errorf("Parse(html) error = %v, want ErrNotAFeed", err)
	}
}

// A watermark covers what a pass captured, and the next document's entries
// are new only past it: a later date, or the same date under a GUID it does
// not hold, or an undated entry it has not seen.
func TestWatermarkPassesOnlyNewEntries(t *testing.T) {
	at := time.Date(2026, 10, 2, 15, 0, 0, 0, time.UTC)
	first := []feed.Entry{
		{GUID: "a", Published: at.Add(-time.Hour)},
		{GUID: "b", Published: at},
		{GUID: "undated"},
	}
	var w feed.Watermark
	if got := w.New(first); len(got) != 3 {
		t.Fatalf("a first pass passed %d entries, want all 3", len(got))
	}
	w = w.Advance(first)
	if got := w.New(first); len(got) != 0 {
		t.Fatalf("a second pass over the same document passed %v, want none", got)
	}
	second := append(first, feed.Entry{GUID: "c", Published: at}, feed.Entry{GUID: "d", Published: at.Add(time.Minute)}, feed.Entry{GUID: "also-undated"})
	var guids []string
	for _, e := range w.New(second) {
		guids = append(guids, e.GUID)
	}
	if want := []string{"c", "d", "also-undated"}; !slices.Equal(guids, want) {
		t.Errorf("New() = %v, want %v", guids, want)
	}
	w = w.Advance(second)
	if got := w.New(second); len(got) != 0 {
		t.Errorf("after advancing, New() = %v, want none", got)
	}
}

// The client reads a document over GET and refuses a non-2xx rather than
// parsing an error page.
func TestClientFetchesAndRefuses(t *testing.T) {
	rss := fixture(t, "seedworld.rss")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("%s: a feed is only read", r.Method)
		}
		if r.URL.Path == "/gone" {
			http.Error(w, "gone", http.StatusGone)
			return
		}
		_, _ = w.Write(rss)
	}))
	defer srv.Close()

	client := feed.New(feed.WithHTTPClient(srv.Client()))
	doc, err := client.Fetch(context.Background(), srv.URL+"/feed")
	if err != nil || len(doc.Entries) != 2 {
		t.Fatalf("Fetch() = %d entries, %v; want 2", len(doc.Entries), err)
	}
	if _, err := client.Fetch(context.Background(), srv.URL+"/gone"); !errors.Is(err, feed.ErrRefused) {
		t.Errorf("Fetch(410) error = %v, want ErrRefused", err)
	}
}

// Google News items link to news.google.com and name the site that published
// them in <source url>, which is kept as the item stated it.
func TestParseKeepsAnRSSItemsSource(t *testing.T) {
	doc, err := feed.Parse([]byte(`<rss version="2.0"><channel><item><title>Biochar trial - AgFunderNews</title>` +
		`<link>https://news.google.com/rss/articles/CBMi</link><guid>CBMi</guid>` +
		`<source url="https://agfundernews.com">AgFunderNews</source></item><item><title>Bare</title><link>https://example.org/a</link></item></channel></rss>`))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	entries := doc.Entries
	if doc.Title != "" {
		t.Errorf("Title = %q, want none where the channel names none, not an item's", doc.Title)
	}
	if entries[0].Source != "https://agfundernews.com" {
		t.Errorf("Source = %q, want the item's source url", entries[0].Source)
	}
	if entries[1].Source != "" {
		t.Errorf("Source = %q, want none where the item names none", entries[1].Source)
	}
}

// Nine Google News searches back to back drew a 429: reads of one host wait
// the pace between them.
func TestClientPacesReadsOfOneHost(t *testing.T) {
	rss := fixture(t, "seedworld.rss")
	answer := roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(rss)), Header: http.Header{}}, nil
	})
	const pace = 150 * time.Millisecond
	client := feed.New(feed.WithHTTPClient(&http.Client{Transport: answer}), feed.WithPace(pace))
	start := time.Now()
	for _, path := range []string{"/a", "/b", "/c"} {
		if _, err := client.Fetch(context.Background(), "https://news.example"+path); err != nil {
			t.Fatalf("Fetch(%s) error = %v", path, err)
		}
	}
	if took := time.Since(start); took < 2*pace {
		t.Errorf("three reads of one host took %v, want at least %v", took, 2*pace)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
