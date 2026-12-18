package app

import (
	"bytes"
	"html"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"testing"

	queryapp "github.com/morris-frank/cappy/internal/query/app"
)

// Under the query line is its syntax, readable without the script: one
// example for each field the line's parser accepts and for no other, each
// one the line takes without a refusal.
func TestTheQueryLineListsExactlyTheFieldsItsParserAccepts(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	handler := Identified(NewPage(NewAnswers(dashboard, nil), logger).Handler(), headerIdentifier{}, logger)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	req.Header.Set("X-Test-Reader", "ada@acme.example")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	body := rec.Body.String()
	help := regexp.MustCompile(`(?s)<form action="./" method="get" class="search" role="search">.*?</form>.*?<details class="syntax">(.*?)</details>`).FindStringSubmatch(body)
	if rec.Code != http.StatusOK || help == nil {
		t.Fatalf("index = %d, no syntax help beside the query line:\n%s", rec.Code, body)
	}
	listed := map[string]bool{}
	for _, example := range regexp.MustCompile(`<dt><code>(.*?)</code></dt>`).FindAllStringSubmatch(help[1], -1) {
		line := html.UnescapeString(example[1])
		parsed := queryapp.Parse(line, filterFields)
		if len(parsed.Unknown) > 0 {
			t.Errorf("the help's example %q names a field the parser does not accept", line)
		}
		for _, term := range parsed.Terms {
			if term.Field != "" {
				listed[term.Field] = true
			}
		}
		if f, _ := filterOf(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/?query="+url.QueryEscape(line), nil)); len(f.Refused) > 0 {
			t.Errorf("the help's example %q is refused: %v", line, f.Refused)
		}
	}
	for field := range filterFields {
		if !listed[field] {
			t.Errorf("the parser accepts %s:, which the help gives no example of", field)
		}
	}
	for field := range listed {
		if _, ok := filterFields[field]; !ok {
			t.Errorf("the help lists %s:, which the parser does not accept", field)
		}
	}
	for _, token := range regexp.MustCompile(`\b([a-z]+):`).FindAllStringSubmatch(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(help[1], " "), -1) {
		if _, ok := filterFields[token[1]]; !ok {
			t.Errorf("the help names %s:, which the parser does not accept", token[1])
		}
	}
}
