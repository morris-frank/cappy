package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/morris-frank/cappy/internal/gen/contract/consoleresult"
	"github.com/morris-frank/cappy/internal/gen/contract/intakesidecar"
	"github.com/morris-frank/cappy/internal/intake/adapter/favicon"
	"github.com/morris-frank/cappy/internal/intake/adapter/feed"
	"github.com/morris-frank/cappy/internal/intake/adapter/link"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

// feedServer serves testdata/feed's real RSS and Atom documents, the RSS
// items' links rewritten to land on it, and counts every article it is asked
// for: a feed nobody marked fulltext must cost the publisher no article read.
type feedServer struct {
	*httptest.Server
	data     string
	articles atomic.Int32
	pdf      atomic.Bool // every article a PDF instead of a page
}

func newFeedServer(t *testing.T, fulltext bool) *feedServer {
	t.Helper()
	fixtures := filepath.Join("..", "..", "testdata", "feed")
	rss, err := os.ReadFile(filepath.Join(fixtures, "seedworld.rss"))
	if err != nil {
		t.Fatal(err)
	}
	atom, err := os.ReadFile(filepath.Join(fixtures, "go-releases.atom"))
	if err != nil {
		t.Fatal(err)
	}
	s := &feedServer{data: t.TempDir()}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("%s %s: pull feeds writes to nothing", r.Method, r.URL.Path)
		}
		switch r.URL.Path {
		case "/feed":
			w.Header().Set("Content-Type", "application/rss+xml")
			_, _ = w.Write(bytes.ReplaceAll(rss, []byte("https://www.seedworld.com/"), []byte(s.URL+"/")))
		case "/releases.atom":
			w.Header().Set("Content-Type", "application/atom+xml")
			_, _ = w.Write(atom)
		default:
			s.articles.Add(1)
			if s.pdf.Load() {
				w.Header().Set("Content-Type", "application/pdf")
				_, _ = w.Write([]byte("%PDF-1.7\n" + r.URL.Path + "\n"))
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = fmt.Fprintf(w, "<html><head><title>Article</title></head><body><article><h1>Article</h1><p>%s is a long enough paragraph of the article's own text for a readability pass to keep it as the content of the page.</p></article></body></html>", r.URL.Path)
		}
	}))
	t.Cleanup(s.Close)
	config := fmt.Sprintf("[[feeds]]\nname = \"seedworld\"\nurl = %q\nfulltext = %t\n\n[[feeds]]\nname = \"go-releases\"\nurl = %q\n",
		s.URL+"/feed", fulltext, s.URL+"/releases.atom")
	if err := os.WriteFile(filepath.Join(s.data, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAPPY_DATA_DIR", s.data)
	t.Setenv(envCloudRunJob, "mario-intake-sweep") // a named source is captured on the hosted job only
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	// The real fetcher dials public addresses only; the fixture is loopback.
	previous := newLinkFetcher
	newLinkFetcher = func() *link.Client { return link.New(link.WithHTTPClient(s.Client())) }
	t.Cleanup(func() { newLinkFetcher = previous })
	// Every site's icon is asked of one loopback server holding a favicon.ico.
	icons := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/favicon.ico" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(append([]byte{0, 0, 1, 0}, make([]byte, 64)...))
	}))
	t.Cleanup(icons.Close)
	previousIcons := newIconReader
	newIconReader = func() *favicon.Client {
		return favicon.New(favicon.WithHTTPClient(&http.Client{Transport: toServer{icons}}))
	}
	t.Cleanup(func() { newIconReader = previousIcons })
	return s
}

// toServer sends every request to one test server, whatever host it names.
type toServer struct{ *httptest.Server }

func (s toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = "http", strings.TrimPrefix(s.URL, "http://")
	return http.DefaultTransport.RoundTrip(r)
}

// A pass reads each publishing site's icon once and indexes it, beside each
// feed's own title; the loopback seedworld links name no public site, so
// only GitHub's icon is asked for.
func TestExecute_PullFeeds_RecordsEachSitesIcon(t *testing.T) {
	s := newFeedServer(t, false)
	s.pull(t)
	raw, err := os.ReadFile(filepath.Join(s.data, "favicons", "github.com.json"))
	if err != nil {
		t.Fatalf("github.com's icon: %v", err)
	}
	var icon favicon.Icon
	if err := json.Unmarshal(raw, &icon); err != nil || icon.MediaType != "image/x-icon" || !icon.Held() {
		t.Fatalf("icon = %+v, %v; want the favicon.ico read", icon, err)
	}
	data, err := dataStore()
	if err != nil {
		t.Fatal(err)
	}
	index, err := favicon.NewStore(data).Index(t.Context())
	if err != nil || !slices.Equal(index.Held, []string{"github.com"}) {
		t.Errorf("index = %+v, %v; want github.com held", index, err)
	}
	if want := map[string]string{"seedworld": "Seed World", "go-releases": "Release notes from go"}; !maps.Equal(index.Titles, want) {
		t.Errorf("Titles = %v, want each feed's own title", index.Titles)
	}
}

// The page is handed only a raster icon, whatever a record says it holds.
func TestThePageIsHandedOnlyARasterIcon(t *testing.T) {
	data := objectstoretest.NewMemory()
	w := favicon.NewWriter(data)
	for host, mediaType := range map[string]string{"a.org": "image/png", "b.org": "image/svg+xml"} {
		if err := w.PutIcon(t.Context(), favicon.Icon{Host: host, MediaType: mediaType, Data: []byte("x")}); err != nil {
			t.Fatal(err)
		}
	}
	icons := pageIcons{store: favicon.NewStore(data)}
	if _, found, err := icons.Icon(t.Context(), "a.org"); !found || err != nil {
		t.Errorf("a.org's PNG = %v, %v; want it", found, err)
	}
	if _, found, err := icons.Icon(t.Context(), "b.org"); found || err != nil {
		t.Errorf("b.org's SVG = %v, %v; want none", found, err)
	}
}

// A Google News item's publisher is its <source url>'s site, recorded by its
// locator since its link names news.google.com; an item whose link is on its
// publisher's site needs no record. The search's own title is its query, so
// it is not kept as the feed's name. The feed's own site, the aggregator's
// here, is its publication's, whose icon its badge draws.
func TestFeedSitesNameThePublisherNotTheAggregator(t *testing.T) {
	sites := newFeedSites()
	sites.add("watch-biochar", "https://news.google.com/rss/search?q=biochar", feed.Document{Title: `"biochar" - Google News`, Entries: []feed.Entry{
		{GUID: "CBMi", Link: "https://news.google.com/rss/articles/CBMi", Source: "https://www.agfundernews.com"},
		{GUID: "p1", Link: "https://bioengineer.org/a"},
	}})
	if want := map[string]string{"feeds/watch-biochar/CBMi": "agfundernews.com"}; !maps.Equal(sites.publishers, want) {
		t.Errorf("publishers = %v, want %v", sites.publishers, want)
	}
	if !sites.hosts["agfundernews.com"] || !sites.hosts["bioengineer.org"] || !sites.hosts["news.google.com"] {
		t.Errorf("hosts = %v, want both publishers and the feed's own site", sites.hosts)
	}
	if want := map[string]string{"watch-biochar": "news.google.com"}; !maps.Equal(sites.sites, want) {
		t.Errorf("sites = %v, want %v", sites.sites, want)
	}
	if len(sites.titles) != 0 {
		t.Errorf("titles = %v, want no search query kept as a name", sites.titles)
	}
}

func (s *feedServer) pull(t *testing.T) feedsResult {
	t.Helper()
	result, _ := s.pullLogged(t)
	return result
}

// pullLogged is pull, also handing back what the pass logged.
func (s *feedServer) pullLogged(t *testing.T) (feedsResult, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "feeds", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}
	var envelope consoleresult.ConsoleResult
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v; stdout = %s", err, stdout.String())
	}
	payload, _ := json.Marshal(envelope.Data)
	var result feedsResult
	if err := json.Unmarshal(payload, &result); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	return result, stderr.String()
}

func (s *feedServer) sidecars(t *testing.T, kind string) []intakesidecar.IntakeSidecar {
	t.Helper()
	paths, _ := filepath.Glob(filepath.Join(s.data, "intake", kind, "*.intake.json"))
	var out []intakesidecar.IntakeSidecar
	for _, path := range paths {
		raw, _ := os.ReadFile(path)
		var sidecar intakesidecar.IntakeSidecar
		if err := json.Unmarshal(raw, &sidecar); err != nil {
			t.Fatal(err)
		}
		out = append(out, sidecar)
	}
	return out
}

// A first pass takes custody of every entry of both documents as the entry
// the feed stated, a second captures nothing new, and a feed not marked
// fulltext has no article read.
func TestExecute_PullFeeds_CapturesEachEntryOnceAndNoArticle(t *testing.T) {
	s := newFeedServer(t, false)

	first := s.pull(t)
	if got := first.newEntries(); got != 4 {
		t.Errorf("first pass = %+v, want 4 new entries", first)
	}
	entries := s.sidecars(t, "feed")
	if len(entries) != 4 {
		t.Fatalf("feed sidecars = %d, want one per entry", len(entries))
	}
	for _, sidecar := range entries {
		if sidecar.Artifact.Kind != "entry" || sidecar.Artifact.MediaType != "application/json" {
			t.Errorf("artifact = %+v, want the entry as JSON", sidecar.Artifact)
		}
		if !strings.HasPrefix(sidecar.Source.Locator, "feeds/seedworld/") && !strings.HasPrefix(sidecar.Source.Locator, "feeds/go-releases/") {
			t.Errorf("locator = %q, want feeds/<name>/<guid>", sidecar.Source.Locator)
		}
		if sidecar.Association == nil || sidecar.Association.Title == nil || sidecar.Association.OccurredAt == nil || sidecar.Association.Summary == nil {
			t.Errorf("%s: association = %+v, want the entry's title, date and summary", sidecar.Source.Locator, sidecar.Association)
		}
	}
	if n := s.articles.Load(); n != 0 {
		t.Errorf("articles read = %d, want none: no feed is fulltext", n)
	}
	if links := s.sidecars(t, "link"); len(links) != 0 {
		t.Errorf("link captures = %d, want none", len(links))
	}

	second := s.pull(t)
	if got := second.newEntries(); got != 0 {
		t.Errorf("second pass = %+v, want nothing new", second)
	}
	if again := s.sidecars(t, "feed"); len(again) != 4 {
		t.Errorf("feed sidecars after a second pass = %d, want the same 4", len(again))
	}
}

// fulltext = true copies each new entry's article through the link path, as
// a link capture of its own, and a second pass copies none again.
func TestExecute_PullFeeds_CopiesArticlesOnlyForAFulltextFeed(t *testing.T) {
	s := newFeedServer(t, true)

	first := s.pull(t)
	if n := s.articles.Load(); n != 2 {
		t.Errorf("articles read = %d, want the RSS feed's 2 and none of the Atom feed's", n)
	}
	if got := first.articles(); got != 2 {
		t.Errorf("result = %+v, want 2 articles copied", first)
	}
	links := s.sidecars(t, "link")
	if len(links) != 2 {
		t.Fatalf("link captures = %d, want one per article", len(links))
	}
	for _, sidecar := range links {
		if !strings.HasPrefix(sidecar.Source.Locator, s.URL+"/") {
			t.Errorf("link locator = %q, want the entry's link", sidecar.Source.Locator)
		}
	}

	s.pull(t)
	if n := s.articles.Load(); n != 2 {
		t.Errorf("articles read after a second pass = %d, want still 2", n)
	}
}

// A fulltext feed's article that is a PDF is converted by Mistral OCR.
func TestExecute_PullFeeds_ConvertsALinkedPDFThroughMistralOCR(t *testing.T) {
	s := newFeedServer(t, true)
	s.pdf.Store(true)
	t.Setenv(envConverter, "")
	ocrConverts(t, "# Paper\n")

	if got := s.pull(t).articles(); got != 2 {
		t.Errorf("articles copied = %d, want 2", got)
	}
	for _, link := range s.sidecars(t, "link") {
		hash := strings.TrimPrefix(link.Artifact.ContentHash, "sha256:")
		md, err := os.ReadFile(filepath.Join(s.data, "extractions", "sha256-"+hash+".md"))
		if err != nil || projectionBody(t, md) != "# Paper\n" {
			t.Errorf("%s: projection = %q, %v, want the OCR's markdown", link.Source.Locator, md, err)
		}
	}
}

// With no OpenRouter key, a linked PDF is held unprojected, the pass does not
// fail, and one line says why.
func TestExecute_PullFeeds_HoldsALinkedPDFUnprojectedWithoutAConverterKey(t *testing.T) {
	s := newFeedServer(t, true)
	s.pdf.Store(true)
	t.Setenv(envConverter, "")
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("HOME", t.TempDir())

	result, logged := s.pullLogged(t)
	if got := result.articles(); got != 2 {
		t.Errorf("articles copied = %d, want 2", got)
	}
	if links := s.sidecars(t, "link"); len(links) != 2 {
		t.Errorf("link captures = %d, want both PDFs held", len(links))
	}
	if matches, _ := filepath.Glob(filepath.Join(s.data, "extractions", "*")); len(matches) != 0 {
		t.Errorf("projections = %v, want none without a converter", matches)
	}
	if n := strings.Count(logged, "needs OpenRouter's key"); n != 2 {
		t.Errorf("stderr = %q, want one line per article naming why", logged)
	}
}

// A refused feed fails its own row and keeps its watermark; the other feed
// is still read.
func TestExecute_PullFeeds_ARefusedFeedFailsAlone(t *testing.T) {
	s := newFeedServer(t, false)
	broken := strings.Replace(mustRead(t, filepath.Join(s.data, "config.toml")), "/releases.atom", "/gone", 1)
	if err := os.WriteFile(filepath.Join(s.data, "config.toml"), []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	t.Setenv("CAPPY_PROFILE", "job")
	code := execute([]string{"capture", "pull", "feeds"}, &stdout, &stderr)
	if code != exitCapabilityFailure {
		t.Errorf("execute() = %d, want 1 under a job with one feed of two lost; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "go-releases") {
		t.Errorf("stderr = %q, want the lost feed named", stderr.String())
	}
	if got := len(s.sidecars(t, "feed")); got != 2 {
		t.Errorf("feed sidecars = %d, want the RSS feed's 2", got)
	}
	if _, err := os.Stat(filepath.Join(s.data, feedWatermarkKey("go-releases"))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the failed feed's watermark = %v, want none written", err)
	}
}

// With no [[feeds]] listed the sweep's row consulted nothing, which is not
// a feed failing.
func TestASweepWithNoFeedsSkipsIt(t *testing.T) {
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	var stdout, stderr bytes.Buffer
	if _, err := sweepFeeds(t.Context(), newRootCmd(), &stdout, &stderr); !errors.Is(err, errNotConsulted) {
		t.Fatalf("sweepFeeds() = %v, want not consulted", err)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A pass fails as its first feed did when every feed was lost, is counted
// when only some were, and succeeds when none was.
func TestFeedsOutcome(t *testing.T) {
	first := errors.New("go-releases: 404")
	for _, tc := range []struct {
		name   string
		failed []string
		feeds  int
		want   string
	}{
		{"none lost", nil, 2, ""},
		{"all lost", []string{"go-releases", "blog"}, 2, first.Error()},
		{"one of one lost", []string{"go-releases"}, 1, first.Error()},
		{"some lost", []string{"go-releases"}, 3, "1 of 3 feeds failed (go-releases)"},
		{"two of three lost", []string{"go-releases", "blog"}, 3, "2 of 3 feeds failed (go-releases, blog)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := feedsOutcome(tc.failed, tc.feeds, first)
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tc.want {
				t.Errorf("feedsOutcome() = %q, want %q", got, tc.want)
			}
			if tc.want == first.Error() && !errors.Is(err, first) {
				t.Errorf("feedsOutcome() = %v, want the first feed's error itself", err)
			}
		})
	}
}
