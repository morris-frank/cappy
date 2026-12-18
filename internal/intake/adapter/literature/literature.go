// Package literature reads the papers the operator's saved queries name from
// PubMed and bioRxiv, and reads only.
//
// A paper is held as the source's own record of it — PubMed's PubmedArticle
// element, bioRxiv's details entry — which carries its abstract, keyed by DOI
// and by PMID only where it has none. Its full text is fetched only where the
// query asks for it and the paper is open access under a licence on
// openLicences; nothing else about a paper is fetched.
//
// Every endpoint is called by hand over internal/platform/httpx, and every
// request is a GET: E-utilities, bioRxiv's details API, Europe PMC's REST API
// and bioRxiv's JATS. The services' terms are the reason for the pace between
// requests: NCBI allows three a second, ten with CAPPY_NCBI_API_KEY.
package literature

import (
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

// Source names the service a query is asked of.
type Source string

const (
	SourcePubMed  Source = "pubmed"
	SourceBioRxiv Source = "biorxiv"
)

// The artifact kinds a paper yields.
const (
	// KindPubMed is a paper's PubmedArticle element as efetch returned it.
	KindPubMed = "pubmed-record"
	// KindBioRxiv is a preprint's entry in bioRxiv's details API, as returned.
	KindBioRxiv = "biorxiv-record"
	// KindFullText is an open-access paper's JATS XML.
	KindFullText = "fulltext"
)

// ErrNotOpen is a paper whose full text is not open access under a licence
// cappy takes a copy under.
var ErrNotOpen = errors.New("literature: the full text is not open access under a licence that permits a copy")

// Query is one [[literature]] saved query.
type Query struct {
	Name   string
	Source Source
	// Term is PubMed's query, in PubMed's own syntax.
	Term string
	// Category is a bioRxiv subject category, as bioRxiv spells it.
	Category string
	// Keywords narrow a bioRxiv category: a preprint is kept when its title or
	// abstract names any of them, ignoring case.
	Keywords []string
	// FullText asks for the full text of the open-access papers it finds.
	FullText bool
}

// queryName is what a watermark key can hold.
var queryName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Validate refuses a query that would read nothing, or everything. A PubMed
// query states its own filter, so keywords there are refused rather than
// silently ignored; a bioRxiv query names a category or a keyword, because
// neither is the whole of bioRxiv.
func (q Query) Validate() error {
	if !queryName.MatchString(q.Name) {
		return fmt.Errorf("literature: query name %q is not lower-case letters, digits and dashes", q.Name)
	}
	switch q.Source {
	case SourcePubMed:
		if strings.TrimSpace(q.Term) == "" {
			return fmt.Errorf("literature: pubmed query %q has no query", q.Name)
		}
		if q.Category != "" || len(q.Keywords) > 0 {
			return fmt.Errorf("literature: pubmed query %q takes no category or keywords: say them in the query", q.Name)
		}
	case SourceBioRxiv:
		if q.Term != "" {
			return fmt.Errorf("literature: biorxiv query %q takes a category and keywords, not a query", q.Name)
		}
		if q.Category == "" && len(q.Keywords) == 0 {
			return fmt.Errorf("literature: biorxiv query %q names no category and no keyword", q.Name)
		}
	default:
		return fmt.Errorf("literature: query %q has source %q, want pubmed or biorxiv", q.Name, q.Source)
	}
	return nil
}

// Paper is one paper a query found.
type Paper struct {
	DOI   string
	PMID  string
	Title string
	// Abstract is the abstract the source's record carries, as plain text:
	// the source's own words, never a model's.
	Abstract string
	// Kind, MediaType and Record are the source's record, as returned.
	Kind      string
	MediaType string
	Record    []byte
	// License is bioRxiv's statement of the preprint's licence, and empty for
	// PubMed, whose licence Europe PMC states when the full text is asked for.
	License string
	// jats is bioRxiv's link to the preprint's JATS XML, and ver the
	// preprint's version.
	jats string
	ver  int
}

// Key is what a paper is held once under: its DOI, else its PMID.
func (p Paper) Key() string {
	if p.DOI != "" {
		return "doi/" + p.DOI
	}
	return "pmid/" + p.PMID
}

// Locator names the paper's record in custody.
func (p Paper) Locator() string { return "literature/" + p.Key() }

// FullTextLocator names the paper's full text in custody, beside its record.
func (p Paper) FullTextLocator() string { return domain.FullTextLocator(p.Locator()) }

// Association is what the fetch knew about the paper, its abstract the
// summary the source wrote.
func (p Paper) Association() domain.Association {
	url := "https://pubmed.ncbi.nlm.nih.gov/" + p.PMID + "/"
	if p.DOI != "" {
		url = "https://doi.org/" + p.DOI
	}
	return domain.Association{Title: p.Title, SourceURL: url, Summary: p.Abstract}
}

// NormalizeDOI is a DOI as Key compares it: lower case, without a resolver
// or a doi: prefix. DOIs are case-insensitive.
func NormalizeDOI(raw string) string {
	doi := strings.ToLower(strings.TrimSpace(raw))
	for _, prefix := range []string{"https://doi.org/", "http://doi.org/", "https://dx.doi.org/", "http://dx.doi.org/", "doi:"} {
		doi = strings.TrimPrefix(doi, prefix)
	}
	return strings.TrimSpace(doi)
}

// openLicences are the licences a full text is copied under. The
// non-commercial licences and bioRxiv's cc_no are in by the operator's
// 2026-10-15 decision: corpus custody is internal, behind IAP, and is no
// redistribution. A closed-access paper stays out because no source serves
// it, and anything unnamed stays out; adding one is a decision about what
// the company may hold.
var openLicences = map[string]bool{
	"cc0":         true,
	"cc by":       true,
	"cc by sa":    true,
	"cc by nd":    true,
	"cc by nc":    true,
	"cc by nc sa": true,
	"cc by nc nd": true,
	"cc no":       true,
}

// licence is a licence as openLicences spells it: Europe PMC writes "cc by-nd"
// and bioRxiv "cc_by_nd".
func licence(raw string) string {
	return strings.NewReplacer("_", " ", "-", " ").Replace(strings.ToLower(strings.TrimSpace(raw)))
}

var tags = regexp.MustCompile(`<[^>]*>`)

// plainText is an XML fragment's text: PubMed marks up a title's
// subscripts.
func plainText(fragment string) string {
	return strings.TrimSpace(html.UnescapeString(tags.ReplaceAllString(fragment, "")))
}

// mentions says whether text names any keyword, ignoring case.
func mentions(text string, keywords []string) bool {
	if len(keywords) == 0 {
		return true
	}
	lower := strings.ToLower(text)
	for _, keyword := range keywords {
		if strings.Contains(lower, strings.ToLower(keyword)) {
			return true
		}
	}
	return false
}
