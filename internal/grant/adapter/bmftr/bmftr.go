// Package bmftr reads the German research ministry's (BMFTR, formerly BMBF)
// funding announcements from its public announcement search, then each live
// announcement's page for its text. foerderdatenbank.de, the federal
// database, sits behind a bot wall that refuses a plain client, and BMLEH
// publishes no listing this reads; both are absent, not empty.
package bmftr

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/grant/domain"
)

// DefaultBase is the ministry's host.
const DefaultBase = "https://www.bmftr.bund.de"

const (
	// listing pages by the portal's own gtp parameter, newest issue date first.
	listing  = "/SiteGlobals/Forms/Suche/Bekanntmachungsuche/Bekanntmachungsuche_Formular.html?gtp=1051594_list%253D"
	maxPages = 60
	maxText  = 30000 // an announcement's opening sections say what it funds
)

// Source is the announcement search.
type Source struct {
	client     *http.Client
	base       string
	since, now time.Time
}

// New is a Source over client against base (DefaultBase in use) that walks
// announcements issued since, and reads the pages of those not yet past
// their deadline at now.
func New(client *http.Client, base string, since, now time.Time) Source {
	return Source{client: client, base: base, since: since, now: now}
}

// Name implements app.Source.
func (Source) Name() string { return "BMFTR" }

var (
	row    = regexp.MustCompile(`(?s)<tr>\s*<td>\s*(.*?)\s*</td>\s*<td>\s*<a href="([^"]+)">(.*?)</a>\s*</td>\s*<td>\s*(.*?)\s*</td>\s*<td>\s*(.*?)\s*</td>\s*<td>\s*(.*?)\s*</td>`)
	tag    = regexp.MustCompile(`<[^>]*>`)
	mainEl = regexp.MustCompile(`(?s)<main[^>]*>(.*?)</main>`)
)

// Open implements app.Source. Amendments are skipped: each amends a call
// listed in its own right.
func (s Source) Open(ctx context.Context) ([]domain.Call, error) {
	var out []domain.Call
	seen := map[string]bool{}
	for n := 1; n <= maxPages; n++ {
		page, err := s.get(ctx, fmt.Sprintf("%s%s%d", s.base, listing, n))
		if err != nil {
			return nil, err
		}
		rows := row.FindAllStringSubmatch(page, -1)
		fresh, floor := false, false
		for _, r := range rows {
			href := html.UnescapeString(r[2])
			if seen[href] {
				continue
			}
			seen[href], fresh = true, true
			issued, deadline := date(r[5]), date(r[6])
			if !issued.IsZero() && issued.Before(s.since) {
				floor = true
				continue
			}
			kind := plain(r[1])
			if strings.HasPrefix(kind, "Änderung") || (!deadline.IsZero() && deadline.Before(s.now)) {
				continue
			}
			body, err := s.get(ctx, href)
			if err != nil {
				return nil, err
			}
			text := body
			if m := mainEl.FindStringSubmatch(body); m != nil {
				text = m[1]
			}
			text = plain(text)
			if len(text) > maxText {
				text = strings.ToValidUTF8(text[:maxText], "")
			}
			out = append(out, domain.Call{
				ID: strings.TrimSuffix(path.Base(href), ".html"), Funder: "BMFTR", Programme: plain(r[4]),
				Title: plain(r[3]), Topic: text, Opens: issued, Deadline: deadline, Action: kind, URL: href,
			})
		}
		// A page of nothing new means the portal ignored the page number.
		if len(rows) == 0 || !fresh || floor {
			break
		}
	}
	return out, nil
}

func (s Source) get(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("bmftr: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("bmftr: %s: %s", url, resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", fmt.Errorf("bmftr: %w", err)
	}
	return string(raw), nil
}

func date(s string) time.Time {
	t, err := time.Parse("02.01.2006", strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}
	return t
}

func plain(s string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tag.ReplaceAllString(s, " "))), " ")
}
