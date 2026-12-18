package web_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/morris-frank/cappy/internal/platform/web"
)

func glyph(t *testing.T, name string) string {
	t.Helper()
	page := fstest.MapFS{"page.html": {Data: []byte(`{{define "title"}}t{{end}}{{define "brand"}}b{{end}}` +
		`{{define "tagline"}}g{{end}}{{define "main"}}{{template "glyph" .}}{{end}}`)}}
	var out strings.Builder
	if err := web.Must(page, "page.html").Execute(&out, name); err != nil {
		t.Fatal(err)
	}
	_, body, _ := strings.Cut(out.String(), "<main>\n")
	body, _, _ = strings.Cut(body, "\n</main>")
	return body
}

// Every external system a reader knows by its logo is drawn as its own mark
// and every other source or section as a line glyph, one per name: no name is
// the neutral ring a name no case knows falls to, and no mark is a letter.
func TestEverySourceAndSectionHasItsOwnMark(t *testing.T) {
	brands := map[string]string{
		"slack": "#E01E5A", "zotero": "#CC2936", "hubspot": "#FF7A59", "jamie": "#191919", "teams": "#6264A7",
		"google-calendar": "#4285F4", "google-meet": "#00897B", "gmail": "#EA4335", "outlook": "#0078D4", "linear": "#5E6AD2",
		"claude": "#D97757", "codex": "currentColor", "arxiv": "#B31B1B", "pubmed": "#326599", "google-news": "#174EA6", "rss": "#FFA500",
	}
	lines := []string{"all", "meeting", "meetings", "feed", "feeds", "literature", "link", "sessions", "inbox", "library"}
	seen := map[string]string{}
	for name, ink := range brands {
		svg := glyph(t, name)
		if !strings.Contains(svg, `class="icon icon-`+name+`"`) || !strings.Contains(svg, ink) {
			t.Errorf("%s is not drawn as its own mark: %s", name, svg)
		}
		if strings.Contains(svg, "<text") {
			t.Errorf("%s is a letter badge: %s", name, svg)
		}
		seen[svg] = name
	}
	for _, name := range lines {
		svg := glyph(t, name)
		if !strings.Contains(svg, `class="icon icon-`+name+`"`) || !strings.Contains(svg, "currentColor") {
			t.Errorf("%s is not a line glyph of its own: %s", name, svg)
		}
	}
	if svg := glyph(t, "unheard-of"); !strings.Contains(svg, "icon-other") {
		t.Errorf("an unknown name is not the neutral ring: %s", svg)
	}
	for _, name := range lines {
		if other := glyph(t, "unheard-of"); glyph(t, name) == other {
			t.Errorf("%s is drawn as the neutral ring", name)
		}
	}
}
