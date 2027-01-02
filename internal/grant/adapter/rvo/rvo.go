// Package rvo reads the Netherlands Enterprise Agency's open-data list of
// subsidy schemes. The list publishes no opening date, deadline or open state,
// and holds some schemes already closed, so each call's dates are unknown and
// a reader checks the scheme's page.
package rvo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/morris-frank/cappy/internal/grant/domain"
)

// DefaultBase is RVO's host.
const DefaultBase = "https://www.rvo.nl"

const maxPages = 100 // a guard against a list that never ends, far above today's ~40

// Source is RVO's list.
type Source struct {
	client *http.Client
	base   string
}

// New is a Source over client against base (DefaultBase in use).
func New(client *http.Client, base string) Source { return Source{client: client, base: base} }

// Name implements app.Source.
func (Source) Name() string { return "RVO" }

type scheme struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Intro     string   `json:"intro"`
	Subjects  []string `json:"subjects"`
	Sectors   []string `json:"sectors"`
	Tags      []string `json:"tags"`
	Subsidies []string `json:"subsidies"`
	URL       string   `json:"url"`
}

// Open implements app.Source, reading pages from 0 until one is empty.
func (s Source) Open(ctx context.Context) ([]domain.Call, error) {
	var out []domain.Call
	for page := 0; page < maxPages; page++ {
		url := fmt.Sprintf("%s/api/v1/opendata/subsidies?page=%d", s.base, page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("rvo: %w", err)
		}
		var schemes []scheme
		if resp.StatusCode != http.StatusOK {
			err = fmt.Errorf("rvo: page %d: %s", page, resp.Status)
		} else if err = json.NewDecoder(resp.Body).Decode(&schemes); err != nil {
			err = fmt.Errorf("rvo: page %d: %w", page, err)
		}
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if len(schemes) == 0 {
			break
		}
		for _, sc := range schemes {
			text := append([]string{sc.Intro}, sc.Subjects...)
			text = append(append(text, sc.Sectors...), sc.Tags...)
			out = append(out, domain.Call{
				ID: sc.ID, Funder: "RVO", Programme: strings.Join(sc.Subsidies, ", "),
				Title: sc.Title, Topic: strings.Join(text, "\n"), URL: DefaultBase + sc.URL,
			})
		}
	}
	return out, nil
}
