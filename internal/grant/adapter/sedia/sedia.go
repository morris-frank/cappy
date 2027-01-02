// Package sedia reads open calls from the EU Funding & Tenders portal through
// the public search API its own pages use (apiKey=SEDIA is the portal's public
// key, not a credential). It asks for Horizon Europe (which holds the EU Space
// topics), LIFE and Digital Europe; ESA's own calls are not on the portal.
package sedia

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/grant/domain"
)

// DefaultBase is the portal's search host.
const DefaultBase = "https://api.tech.ec.europa.eu"

// programmes are the portal's framework programme codes this source asks for.
var programmes = map[string]string{
	"43108390": "Horizon Europe",
	"43252405": "LIFE",
	"43152860": "Digital Europe",
}

const (
	pageSize = 100
	maxPages = 40 // a guard against a total that never arrives, far above today's ~4
	topicURL = "https://ec.europa.eu/info/funding-tenders/opportunities/portal/screen/opportunities/topic-details/"
)

// Source is the portal.
type Source struct {
	client *http.Client
	base   string
}

// New is a Source over client against base (DefaultBase in use).
func New(client *http.Client, base string) Source { return Source{client: client, base: base} }

// Name implements app.Source.
func (Source) Name() string { return "EU Funding & Tenders" }

type record struct {
	Metadata map[string][]string `json:"metadata"`
}

// Open implements app.Source: grant topics (type 1) and cascade-funding calls
// (type 8) the portal marks open (31094502) or forthcoming (31094501).
func (s Source) Open(ctx context.Context) ([]domain.Call, error) {
	codes := make([]string, 0, len(programmes))
	for c := range programmes {
		codes = append(codes, strconv.Quote(c))
	}
	query := `{"bool":{"must":[{"terms":{"type":["1","8"]}},{"terms":{"status":["31094501","31094502"]}},{"terms":{"frameworkProgramme":[` + strings.Join(codes, ",") + `]}}]}}`
	var out []domain.Call
	for n, seen := 1, 0; n <= maxPages; n++ {
		var resp struct {
			Total   int      `json:"totalResults"`
			Results []record `json:"results"`
		}
		if err := s.post(ctx, n, query, &resp); err != nil {
			return nil, err
		}
		for _, r := range resp.Results {
			if c, ok := call(r.Metadata); ok {
				out = append(out, c)
			}
		}
		seen += len(resp.Results)
		if len(resp.Results) == 0 || seen >= resp.Total {
			break
		}
	}
	return out, nil
}

// post sends one search page. The API takes its query as a multipart part;
// httpx does not retry a POST, and one failed page fails the source.
func (s Source) post(ctx context.Context, page int, query string, v any) error {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for name, value := range map[string]string{"query": query, "languages": `["en"]`} {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename="blob"`, name))
		h.Set("Content-Type", "application/json")
		part, err := mw.CreatePart(h)
		if err != nil {
			return err
		}
		if _, err := part.Write([]byte(value)); err != nil {
			return err
		}
	}
	if err := mw.Close(); err != nil {
		return err
	}
	url := fmt.Sprintf("%s/search-api/prod/rest/search?apiKey=SEDIA&text=***&pageSize=%d&pageNumber=%d", s.base, pageSize, page)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("sedia: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("sedia: page %d: %s", page, resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("sedia: page %d: %w", page, err)
	}
	return nil
}

func call(m map[string][]string) (domain.Call, bool) {
	first := func(k string) string {
		if len(m[k]) == 0 {
			return ""
		}
		return strings.TrimSpace(m[k][0])
	}
	id := first("identifier")
	if id == "" {
		return domain.Call{}, false
	}
	c := domain.Call{
		ID: id, Funder: "European Commission", Programme: programmes[first("frameworkProgramme")],
		Title: first("title"), Opens: date(first("startDate")), Deadline: date(first("deadlineDate")),
		Action: strings.Join(strings.Fields(first("typesOfAction")), " "), URL: first("url"),
	}
	var text []string
	if first("type") == "8" {
		// A cascade call's own title is callTitle; title names the parent project.
		if t := first("callTitle"); t != "" {
			c.Title = t
		}
		if b := first("budget"); b != "" {
			c.Budget = "EUR " + b
		}
		for _, k := range []string{"description", "furtherInformation", "duration"} {
			text = append(text, plain(first(k)))
		}
	} else {
		c.URL = topicURL + id
		c.Budget = topicBudget(id, first("budgetOverview"))
		text = append(text, plain(first("descriptionByte")))
	}
	text = append(text, m["keywords"]...)
	text = append(text, m["tags"]...)
	c.Topic = strings.Join(text, "\n")
	return c, true
}

// topicBudget sums the yearly budget of the overview's actions for this topic.
func topicBudget(id, overview string) string {
	var o struct {
		Map map[string][]struct {
			Action string            `json:"action"`
			Years  map[string]string `json:"budgetYearMap"`
		} `json:"budgetTopicActionMap"`
	}
	if json.Unmarshal([]byte(overview), &o) != nil {
		return ""
	}
	var sum int64
	found := false
	for _, actions := range o.Map {
		for _, a := range actions {
			if !strings.HasPrefix(a.Action, id+" ") {
				continue
			}
			for _, v := range a.Years {
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					sum, found = sum+n, true
				}
			}
		}
	}
	if !found {
		return ""
	}
	return "EUR " + strconv.FormatInt(sum, 10)
}

func date(s string) time.Time {
	t, err := time.Parse("2006-01-02T15:04:05.000-0700", s)
	if err != nil {
		return time.Time{}
	}
	return t
}

var tag = regexp.MustCompile(`<[^>]*>`)

// plain is an HTML fragment's text.
func plain(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tag.ReplaceAllString(s, " "))), " ")
}
