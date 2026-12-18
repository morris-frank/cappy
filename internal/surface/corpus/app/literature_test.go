package app

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// indexBody is the index for target over the documents List returns.
func indexBody(t *testing.T, target string, docs ...Document) string {
	t.Helper()
	page := NewPage(NewAnswers(&fakeCorpus{docs: docs}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", target, rec.Code)
	}
	return rec.Body.String()
}

func TestAPapersIdentifierIsItsLocators(t *testing.T) {
	for _, c := range []struct{ locator, doi, pmid string }{
		{"literature/doi/10.1/x/y", "10.1/x/y", ""},
		{"literature/pmid/7", "", "7"},
		{"feeds/news/doi/1", "", ""},
	} {
		entry := Entry{Locator: c.locator}
		if entry.DOI() != c.doi || entry.PMID() != c.pmid {
			t.Errorf("%s: DOI, PMID = %q, %q; want %q, %q", c.locator, entry.DOI(), entry.PMID(), c.doi, c.pmid)
		}
	}
}

// The literature listing narrows by the server each paper's record names, a
// Filter value each; a server chosen keeps only its papers, and a listing
// whose papers name fewer than two servers offers no menu.
func TestTheLiteratureListingNarrowsByServer(t *testing.T) {
	paper := func(title, server string) Document {
		doc := Document{Source: "literature", Title: title, Locator: "literature/doi/10.1/" + title, Markdown: "# " + title + "\n"}
		if server != "" {
			doc.Citation = &Citation{Server: server}
		}
		return doc
	}
	docs := []Document{paper("Ethylene", "PubMed"), paper("Phage", "bioRxiv"), paper("Unnamed", "")}

	all := indexBody(t, "/literature", docs...)
	for _, want := range []string{`href="literature?server=PubMed"`, `href="literature?server=bioRxiv"`, "Ethylene", "Phage", "Unnamed"} {
		if !strings.Contains(all, want) {
			t.Errorf("the unfiltered listing lacks %q:\n%s", want, all)
		}
	}
	only := indexBody(t, "/literature?server=bioRxiv", docs...)
	if strings.Contains(only, ">Ethylene<") || !strings.Contains(only, ">Phage<") || strings.Contains(only, ">Unnamed<") || !strings.Contains(only, `href="literature?server=bioRxiv,PubMed"`) {
		t.Errorf("server=bioRxiv hides more or less than PubMed's papers:\n%s", only)
	}
	if bare := indexBody(t, "/literature", paper("Unnamed", "")); strings.Contains(bare, `server=`) {
		t.Errorf("a listing naming no server offers a form:\n%s", bare)
	}
}
