package app

import (
	"bytes"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// page.js draws each complete token internal/query's grammar reads as a
// field term naming one of the line's fields as a pill. It mirrors the
// grammar's tokenizer, as its fuzzy mirrors Fuzzy, but holds no field list
// of its own: the set is the line's data-fields, which is filterFields,
// exactly, so the script and the parser cannot disagree on which field a
// pill may name. A field named in the script as a literal would be a second
// list that could drift, so none is.
func TestTheQueryLinesPillsNameExactlyTheParsersFields(t *testing.T) {
	page := NewPage(NewAnswers(dashboard, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))).Handler()
	rec := httptest.NewRecorder()
	page.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/?query=soil+kind:meetings", nil))
	line := regexp.MustCompile(`<input name="query" value="soil kind:meetings"[^>]*>`).FindString(rec.Body.String())
	fields := regexp.MustCompile(`data-fields="([^"]*)"`).FindStringSubmatch(line)
	if fields == nil {
		t.Fatalf("the query line is not today's plain named input carrying data-fields:\n%s", rec.Body.String())
	}
	if got, want := strings.Fields(fields[1]), slices.Sorted(maps.Keys(filterFields)); !slices.Equal(got, want) {
		t.Errorf("data-fields = %v, the parser's fields %v", got, want)
	}

	script := httptest.NewRecorder()
	page.ServeHTTP(script, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/page.js", nil))
	js := script.Body.String()
	for field := range filterFields {
		for _, literal := range []string{`"` + field + `"`, `'` + field + `'`, field + ":"} {
			if strings.Contains(js, literal) {
				t.Errorf("page.js names the field %s itself, a second list beside data-fields", literal)
			}
		}
	}
	for _, want := range []string{
		`removeAttribute("name")`, `sent.name = "query"`, `"Backspace"`, `"query-pill-remove"`, `aria-label`,
		`fields.indexOf(token.field.toLowerCase())`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("page.js's pills lack %q", want)
		}
	}
}

// The search field is one surface: the line page.js draws inside it carries
// no edge or outline of its own, so the field's border is its one focus
// indicator. The script marks the sent search form, which the sheet draws as
// a segment running along the field (a word without motion), keeps a clear
// button at the field's end shown only while something is on it, and lets j
// and k walk a listing's rows, never while a field is typed in.
func TestTheSearchFieldIsOneSurfaceAndAnswersItsKeys(t *testing.T) {
	script := servedScript(t)
	for _, want := range []string{
		`!form.classList.contains("search")`, `form.hasAttribute("data-sent") && form.method === "post"`, `"query-clear"`, `toggleAttribute("data-filled"`,
		`pills = [];`, `".list .row"`, `closest("input, textarea, select, [contenteditable]")`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("page.js lacks %q", want)
		}
	}
	source, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	sheet := string(source)
	line := regexp.MustCompile(`\.query-line\{[^}]*\}`).FindString(sheet)
	if line == "" || strings.Contains(line, "border:") || strings.Contains(line, "border-radius") || strings.Contains(line, "background") || strings.Contains(sheet, ".query-line:focus-within") {
		t.Errorf("the query line draws a box inside the field: %s", line)
	}
	if search := regexp.MustCompile(`\.search\{[^}]*\}`).FindString(sheet); strings.Contains(search, "background") || strings.Contains(search, "shadow") {
		t.Errorf("the search form sits on a card of its own: %s", search)
	}
	for _, want := range []string{
		`border-radius:999px;corner-shape:round;background:var(--card)`, `.ask>.control{flex:none;border-radius:calc(var(--control) / 2)`,
		`.search[data-sent] .ask::after`, `animation:ask-sent 1.2s linear infinite`, `content:"Searching…"`,
		`.ask[data-filled] .query-clear{visibility:visible;opacity:1}`,
	} {
		if !strings.Contains(sheet, want) {
			t.Errorf("page.html lacks %q", want)
		}
	}
}
