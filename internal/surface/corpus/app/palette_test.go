package app

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The query line's palette is page.js's, wired by two attributes the line
// carries: data-palette, the reader's own discovery route, and data-fields,
// the fields the line's parser accepts. The palette reads that answer's
// fields alone, so every field it can offer a value for is one the line
// accepts, and a value it offers is one the reader's answer named. Without
// the script the line is a plain input in a GET form, no combobox.
func TestTheQueryLineWiresItsPaletteToTheReadersDiscoveryAnswer(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	answers := NewAnswers(dashboard, nil)
	mux := http.NewServeMux()
	mux.Handle("/", NewPage(answers, logger).Handler())
	mux.HandleFunc("GET "+DiscoveryPath, answers.Discovery())
	handler := Identified(mux, headerIdentifier{}, logger)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/?query=kind:meetings", nil)
	req.Header.Set("X-Test-Reader", "ada@acme.example")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	body := rec.Body.String()
	line := regexp.MustCompile(`<input name="query"[^>]*>`).FindString(body)
	if rec.Code != http.StatusOK || line == "" {
		t.Fatalf("index = %d, no query line:\n%s", rec.Code, body)
	}
	palette := regexp.MustCompile(`data-palette="([^"]*)"`).FindStringSubmatch(line)
	fields := regexp.MustCompile(`data-fields="([^"]*)"`).FindStringSubmatch(line)
	if palette == nil || palette[1] != DiscoveryPath || fields == nil || fields[1] != "after before collection kind participant publication source tag type" {
		t.Fatalf("the query line does not wire its palette to %s and the parser's fields: %s", DiscoveryPath, line)
	}
	for _, field := range strings.Fields(fields[1]) {
		if _, accepted := filterFields[field]; !accepted {
			t.Errorf("the palette offers %q, which the line's parser does not accept", field)
		}
	}
	if strings.Contains(line, "role=") || strings.Contains(line, "aria-expanded") || inlineScript(body) {
		t.Errorf("the line claims a combobox without the script, or the page carries more than page.js: %s", line)
	}
	if !strings.Contains(body, `<a class="chip-clear" href="./" aria-label="Clear the Kind filter"`) {
		t.Errorf("the line's chip is not a plain link beside the palette:\n%s", body)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "connect-src 'self'") {
		t.Errorf("the CSP does not let page.js read its own origin's discovery: %q", csp)
	}

	status, answer := discover(t, handler, "ada@acme.example", palette[1])
	if status != http.StatusOK || len(answer.Fields) == 0 {
		t.Fatalf("the palette's discovery answer = %d %+v", status, answer)
	}
	for field, values := range answer.Fields {
		if !slices.Contains(strings.Fields(fields[1]), field) {
			t.Errorf("discovery answers %q, a field the palette cannot offer at a token boundary", field)
		}
		if field == "participant" && slices.Contains(values, "cy@acme.example") {
			t.Errorf("the palette's answer names cy, whom ada may not read: %v", values)
		}
	}

	script := httptest.NewRecorder()
	mux.ServeHTTP(script, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/page.js", nil))
	for _, want := range []string{
		`input[data-palette]`, `getAttribute("data-fields")`, `fetch(line.getAttribute("data-palette")`, `answer.fields`,
		`event.metaKey || event.ctrlKey`, `=== "k"`, `"ArrowDown"`, `"ArrowUp"`, `event.key === "Enter"`, `event.key === "Escape"`,
		`role", "listbox"`, `role", "combobox"`, `var fuzzy`,
	} {
		if !strings.Contains(script.Body.String(), want) {
			t.Errorf("page.js's palette lacks %q", want)
		}
	}
}
