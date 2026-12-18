package literature

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// The services' own hosts. WithBaseURL exists for a fixture server and
// nothing else.
const (
	eutilsURL    = "https://eutils.ncbi.nlm.nih.gov"
	biorxivURL   = "https://api.biorxiv.org"
	europePMCURL = "https://www.ebi.ac.uk"
	// biorxivContent is the one host a preprint's JATS link is followed to.
	biorxivContent = "www.biorxiv.org"
)

const (
	// esearchPage is how many PMIDs one esearch returns, and esearchLimit how
	// far E-utilities pages at all: a query matching more is refused rather
	// than read in part.
	esearchPage  = 1000
	esearchLimit = 9999
	// efetchBatch is how many PMIDs one efetch asks for: a GET's URL holds it.
	efetchBatch = 200

	// NCBI's stated limits, three requests a second and ten with a key, with
	// room to spare. Every service is paced alike.
	paceKeyless = 350 * time.Millisecond
	paceKeyed   = 110 * time.Millisecond

	maxErrorBody = 8 << 10
)

// The key is read under cappy's name alone, and is optional: without it,
// E-utilities answers at its keyless rate.
var keyNames = []string{"CAPPY_NCBI_API_KEY"}

// ResolveAPIKey reads the NCBI API key, and an absent one is no key.
func ResolveAPIKey() (string, error) {
	key, err := secrets.Resolve(keyNames...)
	if errors.Is(err, secrets.ErrNotFound) {
		return "", nil
	}
	return key, err
}

// Client is cappy's transport to PubMed, bioRxiv and Europe PMC, and every
// request it makes is a GET.
type Client struct {
	key        string
	httpClient *http.Client
	eutils     string
	biorxiv    string
	europePMC  string
	content    string

	pace time.Duration
	mu   sync.Mutex
	last time.Time
}

// Option customizes a Client.
type Option func(*Client)

// WithBaseURL sends every service's requests to one host. Only a fixture
// server uses it.
func WithBaseURL(raw string) Option {
	return func(c *Client) {
		base := strings.TrimSuffix(raw, "/")
		c.eutils, c.biorxiv, c.europePMC, c.content = base, base, base, base
	}
}

// WithPace replaces the least time between two requests. Only a fixture
// server, which has no limit to respect, sets it to zero.
func WithPace(d time.Duration) Option { return func(c *Client) { c.pace = d } }

// NewClient builds a Client, with the NCBI API key or without one.
func NewClient(key string, opts ...Option) *Client {
	c := &Client{
		key:        key,
		httpClient: httpx.New(),
		eutils:     eutilsURL,
		biorxiv:    biorxivURL,
		europePMC:  europePMCURL,
		content:    "https://" + biorxivContent,
		pace:       paceKeyless,
	}
	if key != "" {
		c.pace = paceKeyed
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Error is a refusal from a service.
type Error struct {
	StatusCode int
	URL        string // Without its query, which holds the key; safe to print.
}

func (e *Error) Error() string { return fmt.Sprintf("literature: %s: HTTP %d", e.URL, e.StatusCode) }

// Collect finds every paper q matches that entered its source between from
// and to, both days included.
func (c *Client) Collect(ctx context.Context, q Query, from, to time.Time) ([]Paper, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	if q.Source == SourcePubMed {
		return c.pubmed(ctx, q.Term, from, to)
	}
	return c.preprints(ctx, q, from, to)
}

// FullText is an open-access paper's JATS XML, and the licence it is open
// under. The caller closes Body.
type FullText struct {
	Body    io.ReadCloser
	License string
}

// FullText fetches a paper's full text where it is open access under one of
// openLicences, and is ErrNotOpen everywhere else. A PubMed paper's licence
// and text are Europe PMC's; a preprint's licence is bioRxiv's record and its
// text the JATS that record links.
func (c *Client) FullText(ctx context.Context, p Paper) (FullText, error) {
	if p.Kind == KindBioRxiv {
		if !openLicences[licence(p.License)] || p.jats == "" {
			return FullText{}, fmt.Errorf("%w: %s is %s", ErrNotOpen, p.Key(), p.License)
		}
		link, err := url.Parse(p.jats)
		if err != nil || link.Host != biorxivContent {
			return FullText{}, fmt.Errorf("literature: %s links its JATS outside %s", p.Key(), biorxivContent)
		}
		body, err := c.open(ctx, c.content+link.EscapedPath())
		return FullText{Body: body, License: licence(p.License)}, err
	}

	open, err := c.openAccess(ctx, p.PMID)
	if err != nil {
		return FullText{}, err
	}
	if !open.open() {
		return FullText{}, fmt.Errorf("%w: %s is %q, open access %q", ErrNotOpen, p.Key(), open.License, open.IsOpenAccess)
	}
	body, err := c.open(ctx, c.europePMC+"/europepmc/webservices/rest/"+url.PathEscape(open.PMCID)+"/fullTextXML")
	return FullText{Body: body, License: licence(open.License)}, err
}

// europePMCRecord is the part of Europe PMC's record the licence check reads.
type europePMCRecord struct {
	PMID         string `json:"pmid"`
	PMCID        string `json:"pmcid"`
	IsOpenAccess string `json:"isOpenAccess"`
	InEPMC       string `json:"inEPMC"`
	License      string `json:"license"`
}

func (r europePMCRecord) open() bool {
	return r.IsOpenAccess == "Y" && r.InEPMC == "Y" && r.PMCID != "" && openLicences[licence(r.License)]
}

func (c *Client) openAccess(ctx context.Context, pmid string) (europePMCRecord, error) {
	query := url.Values{
		"query":      {"EXT_ID:" + pmid + " AND SRC:MED"},
		"resultType": {"core"},
		"format":     {"json"},
	}
	var answer struct {
		ResultList struct {
			Result []europePMCRecord `json:"result"`
		} `json:"resultList"`
	}
	if err := c.getJSON(ctx, c.europePMC+"/europepmc/webservices/rest/search?"+query.Encode(), &answer); err != nil {
		return europePMCRecord{}, err
	}
	for _, record := range answer.ResultList.Result {
		if record.PMID == pmid {
			return record, nil
		}
	}
	return europePMCRecord{}, fmt.Errorf("%w: Europe PMC holds no record of PMID %s", ErrNotOpen, pmid)
}

// eutilsValues are the parameters every E-utilities request carries: NCBI
// asks a tool to name itself, and the key where there is one.
func (c *Client) eutilsValues(v url.Values) url.Values {
	v.Set("db", "pubmed")
	v.Set("tool", "mario")
	if c.key != "" {
		v.Set("api_key", c.key)
	}
	return v
}

// pubmed is esearch by entry date, then efetch of what it found.
func (c *Client) pubmed(ctx context.Context, term string, from, to time.Time) ([]Paper, error) {
	pmids, err := c.searchPMIDs(ctx, term, from, to)
	if err != nil {
		return nil, err
	}
	var papers []Paper
	for len(pmids) > 0 {
		batch := pmids[:min(efetchBatch, len(pmids))]
		pmids = pmids[len(batch):]
		articles, err := c.fetchArticles(ctx, batch)
		if err != nil {
			return nil, err
		}
		papers = append(papers, askedFor(batch, articles)...)
	}
	return papers, nil
}

// esearchQuery asks for one page of the PMIDs term matches by entry date
// between from and to, from the start'th on.
func (c *Client) esearchQuery(term string, from, to time.Time, start int) url.Values {
	return c.eutilsValues(url.Values{
		"term":     {term},
		"datetype": {"edat"},
		"mindate":  {from.Format("2006/01/02")},
		"maxdate":  {to.Format("2006/01/02")},
		"retmode":  {"json"},
		"retmax":   {strconv.Itoa(esearchPage)},
		"retstart": {strconv.Itoa(start)},
	})
}

// searchPMIDs pages esearch until it has every PMID it counted, or a page
// comes back empty; a count beyond esearchLimit is refused.
func (c *Client) searchPMIDs(ctx context.Context, term string, from, to time.Time) ([]string, error) {
	var pmids []string
	for start := 0; ; {
		var answer struct {
			Result struct {
				Count  string   `json:"count"`
				IDs    []string `json:"idlist"`
				Errors string   `json:"ERROR"`
			} `json:"esearchresult"`
		}
		query := c.esearchQuery(term, from, to, start)
		if err := c.getJSON(ctx, c.eutils+"/entrez/eutils/esearch.fcgi?"+query.Encode(), &answer); err != nil {
			return nil, err
		}
		if answer.Result.Errors != "" {
			return nil, fmt.Errorf("literature: esearch refused %q: %s", term, answer.Result.Errors)
		}
		count, err := strconv.Atoi(answer.Result.Count)
		if err != nil {
			return nil, fmt.Errorf("literature: esearch for %q answered no count", term)
		}
		if count > esearchLimit {
			return nil, fmt.Errorf("literature: %q matches %d papers since %s, more than esearch pages: narrow it", term, count, from.Format(time.DateOnly))
		}
		pmids = append(pmids, answer.Result.IDs...)
		start += len(answer.Result.IDs)
		if len(answer.Result.IDs) == 0 || start >= count {
			return pmids, nil
		}
	}
}

// fetchArticles is one efetch of batch, parsed into its PubmedArticles.
func (c *Client) fetchArticles(ctx context.Context, batch []string) ([]Paper, error) {
	query := c.eutilsValues(url.Values{"id": {strings.Join(batch, ",")}, "retmode": {"xml"}})
	body, err := c.open(ctx, c.eutils+"/entrez/eutils/efetch.fcgi?"+query.Encode())
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(body)
	_ = body.Close()
	if err != nil {
		return nil, fmt.Errorf("literature: read efetch: %w", err)
	}
	return pubmedArticles(data)
}

// askedFor keeps the articles whose PMID is in batch, in efetch's order: an
// answer may hold more than was asked.
func askedFor(batch []string, articles []Paper) []Paper {
	asked := map[string]bool{}
	for _, pmid := range batch {
		asked[pmid] = true
	}
	var papers []Paper
	for _, article := range articles {
		if asked[article.PMID] {
			papers = append(papers, article)
		}
	}
	return papers
}

// preprints pages bioRxiv's details for q's category, keeping what names a
// keyword, and each DOI's latest version only.
func (c *Client) preprints(ctx context.Context, q Query, from, to time.Time) ([]Paper, error) {
	category := subject(q.Category)
	var papers []Paper
	index := map[string]int{}
	for cursor := 0; ; {
		rawURL := fmt.Sprintf("%s/details/biorxiv/%s/%s/%d", c.biorxiv, from.Format(time.DateOnly), to.Format(time.DateOnly), cursor)
		if category != "" {
			rawURL += "?" + url.Values{"category": {strings.ReplaceAll(category, " ", "_")}}.Encode()
		}
		var page detailsPage
		if err := c.getJSON(ctx, rawURL, &page); err != nil {
			return nil, err
		}
		for _, raw := range page.Collection {
			p, keep, err := preprint(raw, category, q.Keywords)
			if err != nil {
				return nil, err
			}
			if !keep {
				continue
			}
			if at, held := index[p.DOI]; held {
				if p.ver > papers[at].ver {
					papers[at] = p
				}
				continue
			}
			index[p.DOI] = len(papers)
			papers = append(papers, p)
		}
		if len(page.Messages) == 0 || page.Messages[0].Count == 0 {
			break
		}
		cursor += int(page.Messages[0].Count)
		if cursor >= int(page.Messages[0].Total) {
			break
		}
	}
	return papers, nil
}

// open performs one GET and hands back the body of a 200.
func (c *Client) open(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	if err := c.wait(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("literature: build request for %s: %w", httpx.RedactURL(rawURL), err)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("literature: GET %s: %w", httpx.RedactURL(rawURL), httpx.RedactErr(err))
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBody))
		_ = resp.Body.Close()
		return nil, &Error{StatusCode: resp.StatusCode, URL: httpx.RedactURL(rawURL)}
	}
	return resp.Body, nil
}

func (c *Client) getJSON(ctx context.Context, rawURL string, into any) error {
	body, err := c.open(ctx, rawURL)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()
	if err := json.NewDecoder(body).Decode(into); err != nil {
		return fmt.Errorf("literature: decode %s: %w", httpx.RedactURL(rawURL), err)
	}
	return nil
}

// wait holds a request until the pace since the last one has passed.
func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := c.pace - time.Since(c.last); d > 0 {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	c.last = time.Now()
	return nil
}
