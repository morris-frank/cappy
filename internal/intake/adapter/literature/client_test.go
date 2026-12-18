package literature_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/adapter/literature"
)

// eutils stands in for E-utilities over a run of PMIDs: esearch answers page
// IDs at a time from retstart, efetch one PubmedArticle per asked ID and one
// nobody asked for.
type eutils struct {
	pmids    []string
	page     int
	count    string // esearch's count; the length of pmids when empty
	errors   string // esearch's ERROR
	efetchAt int    // HTTP status efetch answers; 200 when zero

	searches []string // retstart of each esearch
	fetches  [][]string
}

func (e *eutils) serve(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("db") != "pubmed" || q.Get("tool") != "mario" || q.Get("api_key") != "key" {
			t.Errorf("%s %s, want db=pubmed tool=mario api_key=key", r.URL.Path, r.URL.RawQuery)
		}
		switch r.URL.Path {
		case "/entrez/eutils/esearch.fcgi":
			want := map[string]string{"term": "soil", "datetype": "edat", "mindate": "2026/09/01", "maxdate": "2026/09/03", "retmode": "json", "retmax": "1000"}
			for k, v := range want {
				if q.Get(k) != v {
					t.Errorf("esearch %s=%q, want %q", k, q.Get(k), v)
				}
			}
			e.searches = append(e.searches, q.Get("retstart"))
			start, _ := strconv.Atoi(q.Get("retstart"))
			ids := e.pmids[min(start, len(e.pmids)):min(start+e.page, len(e.pmids))]
			count := e.count
			if count == "" {
				count = strconv.Itoa(len(e.pmids))
			}
			idlist := jsonStrings(ids)
			_, _ = fmt.Fprintf(w, `{"esearchresult":{"count":%q,"idlist":%s,"ERROR":%q}}`, count, idlist, e.errors)
		case "/entrez/eutils/efetch.fcgi":
			if q.Get("retmode") != "xml" {
				t.Errorf("efetch retmode=%q, want xml", q.Get("retmode"))
			}
			if e.efetchAt != 0 {
				http.Error(w, "refused", e.efetchAt)
				return
			}
			asked := strings.Split(q.Get("id"), ",")
			e.fetches = append(e.fetches, asked)
			var b strings.Builder
			b.WriteString("<PubmedArticleSet>")
			for _, id := range append([]string{"999"}, asked...) {
				fmt.Fprintf(&b, "<PubmedArticle><MedlineCitation><PMID>%s</PMID><Article><ArticleTitle>Paper %s</ArticleTitle></Article></MedlineCitation></PubmedArticle>", id, id)
			}
			b.WriteString("</PubmedArticleSet>")
			_, _ = w.Write([]byte(b.String()))
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func jsonStrings(ids []string) string {
	quoted := make([]string, len(ids))
	for i, id := range ids {
		quoted[i] = strconv.Quote(id)
	}
	return "[" + strings.Join(quoted, ",") + "]"
}

func (e *eutils) collect(t *testing.T) ([]literature.Paper, error) {
	t.Helper()
	client := literature.NewClient("key", literature.WithBaseURL(e.serve(t).URL), literature.WithPace(0))
	return client.Collect(t.Context(), literature.Query{Name: "soil", Source: literature.SourcePubMed, Term: "soil"}, from, to)
}

func TestPubMedPagesEsearchAndFetchesInBatchesKeepingOnlyWhatItAsked(t *testing.T) {
	e := &eutils{page: 100}
	for i := range 250 {
		e.pmids = append(e.pmids, strconv.Itoa(1000+i))
	}
	papers, err := e.collect(t)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"0", "100", "200"}; !slices.Equal(e.searches, want) {
		t.Errorf("esearch retstarts %v, want %v", e.searches, want)
	}
	if len(e.fetches) != 2 || len(e.fetches[0]) != 200 || len(e.fetches[1]) != 50 {
		t.Errorf("efetch batches of %d, want 200 then 50", lens(e.fetches))
	}
	var got []string
	for _, p := range papers {
		got = append(got, p.PMID)
		if p.Kind != literature.KindPubMed || p.Title != "Paper "+p.PMID {
			t.Errorf("paper %+v, want a pubmed record titled for its PMID", p)
		}
	}
	if !slices.Equal(got, e.pmids) {
		t.Errorf("papers %v, want the 250 asked for in order", got)
	}
}

func lens(batches [][]string) []int {
	var n []int
	for _, b := range batches {
		n = append(n, len(b))
	}
	return n
}

func TestPubMedStopsAtAnEmptyPage(t *testing.T) {
	e := &eutils{page: 2, pmids: []string{"1", "2"}, count: "5"}
	papers, err := e.collect(t)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"0", "2"}; !slices.Equal(e.searches, want) {
		t.Errorf("esearch retstarts %v, want %v", e.searches, want)
	}
	if len(papers) != 2 {
		t.Errorf("%d papers, want 2", len(papers))
	}
}

func TestPubMedWithNothingFoundFetchesNothing(t *testing.T) {
	e := &eutils{page: 10}
	papers, err := e.collect(t)
	if err != nil || len(papers) != 0 || len(e.fetches) != 0 {
		t.Errorf("Collect = %v, %v after %d efetches, want nothing", papers, err, len(e.fetches))
	}
}

func TestPubMedRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		e    eutils
		want string
	}{
		{"esearch error", eutils{page: 1, errors: "bad term"}, `literature: esearch refused "soil": bad term`},
		{"no count", eutils{page: 1, count: "many"}, `literature: esearch for "soil" answered no count`},
		{"too many", eutils{page: 1, count: "10000"}, `literature: "soil" matches 10000 papers since 2026-09-01, more than esearch pages: narrow it`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.e.collect(t); err == nil || err.Error() != tc.want {
				t.Errorf("Collect error %v, want %q", err, tc.want)
			}
		})
	}

	t.Run("efetch refused", func(t *testing.T) {
		e := &eutils{page: 1, pmids: []string{"1"}, efetchAt: http.StatusBadGateway}
		_, err := e.collect(t)
		var refusal *literature.Error
		if !errors.As(err, &refusal) || refusal.StatusCode != http.StatusBadGateway || strings.Contains(refusal.URL, "key") {
			t.Errorf("Collect error %v, want a redacted HTTP 502 refusal", err)
		}
	})
}
