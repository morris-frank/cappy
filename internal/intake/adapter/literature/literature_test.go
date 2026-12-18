package literature_test

import (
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

	"github.com/morris-frank/cappy/internal/intake/adapter/literature"
)

// fixtures is testdata/literature, every file a real answer from the service
// it stands in for.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "literature", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// server answers the four services' paths from testdata/literature, refuses
// anything but a GET, and counts what it was asked.
type server struct {
	*httptest.Server
	asked []string
}

func newServer(t *testing.T) *server {
	t.Helper()
	s := &server{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("%s %s, want GET only", r.Method, r.URL)
			http.Error(w, "GET only", http.StatusMethodNotAllowed)
			return
		}
		s.asked = append(s.asked, r.URL.Path)
		query := r.URL.Query()
		switch {
		case r.URL.Path == "/entrez/eutils/esearch.fcgi":
			if query.Get("datetype") != "edat" || query.Get("mindate") == "" || query.Get("maxdate") == "" {
				t.Errorf("esearch %s, want datetype=edat between mindate and maxdate", r.URL.RawQuery)
			}
			switch query.Get("term") {
			case "soil microbiome maize":
				_, _ = w.Write(fixture(t, "esearch-soil-microbiome-maize.json"))
			case "ethylene rhizosphere multifunctionality OR 42688251[uid]":
				_, _ = w.Write(fixture(t, "esearch-ethylene-rhizosphere.json"))
			default:
				t.Errorf("esearch for %q, which no fixture answers", query.Get("term"))
				http.NotFound(w, r)
			}
		case r.URL.Path == "/entrez/eutils/efetch.fcgi":
			// One response holding every fixture article: the client keeps
			// only what it asked for.
			_, _ = w.Write(fixture(t, "efetch.xml"))
		case r.URL.Path == "/europepmc/webservices/rest/search":
			pmid := strings.TrimSuffix(strings.TrimPrefix(query.Get("query"), "EXT_ID:"), " AND SRC:MED")
			_, _ = w.Write(fixture(t, "europepmc-"+pmid+".json"))
		case r.URL.Path == "/europepmc/webservices/rest/PMC13533974/fullTextXML":
			_, _ = w.Write(fixture(t, "fulltext-PMC13533974.xml"))
		case strings.HasPrefix(r.URL.Path, "/details/biorxiv/"):
			if query.Get("category") != "microbiology" {
				t.Errorf("details %s, want category=microbiology", r.URL)
			}
			_, _ = w.Write(fixture(t, "biorxiv-details-microbiology.json"))
		case strings.HasPrefix(r.URL.Path, "/content/early/"):
			// bioRxiv's JATS is the same format Europe PMC serves.
			_, _ = w.Write(fixture(t, "fulltext-PMC13533974.xml"))
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func newClient(s *server) *literature.Client {
	return literature.NewClient("", literature.WithBaseURL(s.URL), literature.WithPace(0))
}

var (
	from = time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	to   = time.Date(2026, 9, 3, 0, 0, 0, 0, time.UTC)
)

func TestCollectReadsAPubMedQueryAsOneRecordPerArticle(t *testing.T) {
	s := newServer(t)
	papers, err := newClient(s).Collect(t.Context(), literature.Query{Name: "maize", Source: literature.SourcePubMed, Term: "soil microbiome maize"}, from, to)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var dois []string
	for _, p := range papers {
		dois = append(dois, p.DOI)
		if p.Kind != literature.KindPubMed || p.MediaType != "application/xml" {
			t.Errorf("%s: kind %q %q, want PubMed's XML", p.DOI, p.Kind, p.MediaType)
		}
		if !strings.HasPrefix(string(p.Record), "<PubmedArticle>") || !strings.Contains(string(p.Record), "<AbstractText>") {
			t.Errorf("%s: record %.40q, want the PubmedArticle element with its abstract", p.DOI, p.Record)
		}
		if strings.Contains(string(p.Record), "42688251") {
			t.Errorf("%s: record holds an article nobody asked for", p.DOI)
		}
	}
	if want := []string{"10.1016/j.jes.2026.03.064", "10.1021/acs.jafc.6c05425"}; !slices.Equal(dois, want) {
		t.Errorf("DOIs = %v, want %v", dois, want)
	}
	if got := papers[1].Locator(); got != "literature/doi/10.1021/acs.jafc.6c05425" {
		t.Errorf("Locator() = %q, want the paper by its DOI", got)
	}
	if got := papers[1].Association().Title; got != "Ethylene Affects Soil Multifunctionality in Maize Rhizosphere by Driving Sensitive Microbial Communities." {
		t.Errorf("Title = %q", got)
	}
}

func TestCollectFiltersBioRxivByCategoryAndKeyword(t *testing.T) {
	s := newServer(t)
	papers, err := newClient(s).Collect(t.Context(), literature.Query{Name: "phage", Source: literature.SourceBioRxiv, Category: "microbiology", Keywords: []string{"Soil"}}, from, to)
	if err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if len(papers) != 1 || papers[0].DOI != "10.64898/2026.08.24.746745" {
		t.Fatalf("papers = %+v, want the one microbiology preprint that names soil", papers)
	}
	p := papers[0]
	if p.Kind != literature.KindBioRxiv || p.MediaType != "application/json" || !strings.Contains(string(p.Record), `"abstract"`) {
		t.Errorf("paper = %s %s %.60q, want bioRxiv's own JSON record with its abstract", p.Kind, p.MediaType, p.Record)
	}
}

// A paper's summary is its abstract as the source wrote it, a structured
// PubMed abstract's sections each under its label, and its markup dropped.
func TestAPapersSummaryIsItsAbstract(t *testing.T) {
	s := newServer(t)
	client := newClient(s)
	papers, err := client.Collect(t.Context(), literature.Query{Name: "eth", Source: literature.SourcePubMed, Term: "ethylene rhizosphere multifunctionality OR 42688251[uid]"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	summaries := map[string]string{}
	for _, p := range papers {
		summaries[p.PMID] = p.Association().Summary
	}
	if got := summaries["42677665"]; !strings.HasPrefix(got, "Ethylene modulates plant fitness") || !strings.Contains(got, "and α diversity") {
		t.Errorf("plain abstract = %.80q…, want AbstractText with its entities read", got)
	}
	structured := summaries["42688251"]
	if !strings.HasPrefix(structured, "BACKGROUND: Atractylodes lancea is an economically valuable") || !strings.Contains(structured, "\n\nCONCLUSIONS: This study revealed") || strings.Contains(structured, "<i>") {
		t.Errorf("structured abstract = %q, want each labelled section as plain text", structured)
	}

	preprints, err := client.Collect(t.Context(), literature.Query{Name: "phage", Source: literature.SourceBioRxiv, Category: "microbiology", Keywords: []string{"Soil"}}, from, to)
	if err != nil || len(preprints) != 1 {
		t.Fatalf("Collect() = %d, %v", len(preprints), err)
	}
	if got := preprints[0].Association().Summary; got == "" || !strings.Contains(strings.ToLower(got), "soil") {
		t.Errorf("preprint summary = %q, want bioRxiv's abstract", got)
	}
}

// A held record's abstract is the one its paper was captured with, so a
// capture held before Association.Summary recorded it reads the same words.
func TestAHeldRecordsAbstractIsThePapersAtCapture(t *testing.T) {
	s := newServer(t)
	client := newClient(s)
	pubmed, err := client.Collect(t.Context(), literature.Query{Name: "eth", Source: literature.SourcePubMed, Term: "ethylene rhizosphere multifunctionality OR 42688251[uid]"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	biorxiv, err := client.Collect(t.Context(), literature.Query{Name: "phage", Source: literature.SourceBioRxiv, Category: "microbiology", Keywords: []string{"Soil"}}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range append(pubmed, biorxiv...) {
		got, err := literature.Abstract(p.Kind, p.Record)
		if err != nil || got == "" || got != p.Abstract {
			t.Errorf("Abstract(%s, %s) = %.60q, %v; want %.60q", p.Kind, p.Key(), got, err, p.Abstract)
		}
	}
	if got, err := literature.Abstract(literature.KindFullText, []byte("<article/>")); got != "" || err != nil {
		t.Errorf("Abstract(fulltext) = %q, %v; want none", got, err)
	}
}

func TestFullTextIsOpenAccessAndLicensedOnly(t *testing.T) {
	s := newServer(t)
	client := newClient(s)
	papers, err := client.Collect(t.Context(), literature.Query{Name: "eth", Source: literature.SourcePubMed, Term: "ethylene rhizosphere multifunctionality OR 42688251[uid]"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	byPMID := map[string]literature.Paper{}
	for _, p := range papers {
		byPMID[p.PMID] = p
	}

	text, err := client.FullText(t.Context(), byPMID["42688251"])
	if err != nil {
		t.Fatalf("FullText(open access, cc by) error = %v", err)
	}
	defer func() { _ = text.Body.Close() }()
	body, _ := io.ReadAll(text.Body)
	if text.License != "cc by" || !strings.Contains(string(body), "<article ") {
		t.Errorf("FullText = %q, %.40q; want cc by and the JATS article", text.License, body)
	}

	if _, err := client.FullText(t.Context(), byPMID["42677665"]); !errors.Is(err, literature.ErrNotOpen) {
		t.Errorf("FullText(not open access) error = %v, want ErrNotOpen", err)
	}
}

func TestFullTextCopiesABioRxivNonCommercialLicence(t *testing.T) {
	s := newServer(t)
	client := newClient(s)
	papers, err := client.Collect(t.Context(), literature.Query{Name: "all", Source: literature.SourceBioRxiv, Category: "microbiology"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	fetched := map[string]bool{}
	for _, p := range papers {
		text, err := client.FullText(t.Context(), p)
		switch {
		case errors.Is(err, literature.ErrNotOpen):
		case err != nil:
			t.Fatalf("FullText(%s) error = %v", p.DOI, err)
		default:
			_ = text.Body.Close()
			fetched[text.License] = true
		}
	}
	for _, licence := range []string{"cc by", "cc0", "cc by nc nd", "cc no"} {
		if !fetched[licence] {
			t.Errorf("fetched licences = %v, want %q among them", fetched, licence)
		}
	}
}

func TestQueryValidate(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query literature.Query
		ok    bool
	}{
		{"pubmed", literature.Query{Name: "maize", Source: "pubmed", Term: "maize"}, true},
		{"biorxiv", literature.Query{Name: "phage", Source: "biorxiv", Category: "microbiology"}, true},
		{"biorxiv by keyword", literature.Query{Name: "soil", Source: "biorxiv", Keywords: []string{"soil"}}, true},
		{"no name", literature.Query{Source: "pubmed", Term: "maize"}, false},
		{"a name no key holds", literature.Query{Name: "a/b", Source: "pubmed", Term: "maize"}, false},
		{"unknown source", literature.Query{Name: "x", Source: "arxiv", Term: "maize"}, false},
		{"pubmed without a query", literature.Query{Name: "x", Source: "pubmed"}, false},
		{"pubmed with keywords", literature.Query{Name: "x", Source: "pubmed", Term: "maize", Keywords: []string{"soil"}}, false},
		{"biorxiv with neither", literature.Query{Name: "x", Source: "biorxiv"}, false},
		{"biorxiv with a query", literature.Query{Name: "x", Source: "biorxiv", Term: "soil", Category: "microbiology"}, false},
	} {
		if err := tc.query.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: Validate() = %v, want ok %v", tc.name, err, tc.ok)
		}
	}
}

func TestNormalizeDOI(t *testing.T) {
	for raw, want := range map[string]string{
		"10.1093/NAR/gkaf1040":                 "10.1093/nar/gkaf1040",
		"https://doi.org/10.1093/nar/gkaf1040": "10.1093/nar/gkaf1040",
		" doi:10.1093/nar/gkaf1040 ":           "10.1093/nar/gkaf1040",
		"":                                     "",
	} {
		if got := literature.NormalizeDOI(raw); got != want {
			t.Errorf("NormalizeDOI(%q) = %q, want %q", raw, got, want)
		}
	}
}

// A held record's reference is what the record itself says: PubMed's
// authors, journal and issue date at the precision it states, and bioRxiv's
// authors and date with no journal, which a preprint does not have.
func TestAHeldRecordCitesWhatItCarries(t *testing.T) {
	s := newServer(t)
	client := newClient(s)
	pubmed, err := client.Collect(t.Context(), literature.Query{Name: "eth", Source: literature.SourcePubMed, Term: "ethylene rhizosphere multifunctionality OR 42688251[uid]"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	biorxiv, err := client.Collect(t.Context(), literature.Query{Name: "phage", Source: literature.SourceBioRxiv, Category: "microbiology", Keywords: []string{"Soil"}}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	refs := map[string]literature.Reference{}
	for _, p := range append(pubmed, biorxiv...) {
		ref, err := literature.Cite(p.Kind, p.Record)
		if err != nil {
			t.Fatalf("Cite(%s): %v", p.Key(), err)
		}
		refs[p.Key()] = ref
	}
	for key, want := range map[string]struct {
		server, journal, published, first string
		authors                           int
	}{
		"doi/10.1021/acs.jafc.6c05425":   {"PubMed", "Journal of agricultural and food chemistry", "2026-08-26", "Liu X", 7},
		"doi/10.3389/fmicb.2026.1923567": {"PubMed", "Frontiers in microbiology", "2026", "Li L", 2},
		"doi/10.64898/2026.08.24.746745": {"bioRxiv", "", "2026-09-01", "Cho, H.", 14},
	} {
		got, ok := refs[key]
		if !ok {
			t.Errorf("no paper %s", key)
			continue
		}
		if got.Server != want.server || got.Journal != want.journal || got.Published != want.published || len(got.Authors) != want.authors || got.Authors[0] != want.first {
			t.Errorf("Cite(%s) = %+v; want %+v", key, got, want)
		}
	}
	if got, err := literature.Cite(literature.KindFullText, []byte("<article/>")); err != nil || got.Server != "" || got.Authors != nil {
		t.Errorf("Cite(fulltext) = %+v, %v; want none", got, err)
	}
}

// A record that states no author or date is cited with none, never one
// filled in: this is 42677665's real record less its AuthorList and PubDate.
func TestACitationLeavesOutWhatTheRecordDoesNotState(t *testing.T) {
	record := []byte(`<PubmedArticle><MedlineCitation><PMID Version="1">42677665</PMID><Article><Journal><JournalIssue CitedMedium="Internet"><Volume>74</Volume><Issue>33</Issue></JournalIssue><Title>Journal of agricultural and food chemistry</Title></Journal><ArticleTitle>Ethylene Affects Soil Multifunctionality in Maize Rhizosphere by Driving Sensitive Microbial Communities.</ArticleTitle></Article></MedlineCitation></PubmedArticle>`)
	got, err := literature.Cite(literature.KindPubMed, record)
	if err != nil {
		t.Fatal(err)
	}
	if got.Authors != nil || got.Published != "" || got.Journal != "Journal of agricultural and food chemistry" {
		t.Errorf("Cite = %+v; want the journal alone", got)
	}
}
