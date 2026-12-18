package main

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// The served corpus page is drawn in the shared Cappy frame: its rail marks
// the stream being read, links the corpus and its listings relatively, each
// answering, offers no stream of agent sessions, which are read in the
// corpus as any other document, and draws no worker, which
// serves no browsing page — so on the front page, where the Corpus would be
// the switcher's lone entry, no switcher at all.
func TestServedCorpusPagesLinkTheirStreamsAndNoWorker(t *testing.T) {
	seedTeam(t, "")
	t.Setenv(envAPIOperator, "ada@acme.example")
	addr := startServeWith(t, corpusServeOptions{operator: true})
	base := &url.URL{Path: "/"}
	href := regexp.MustCompile(`<a href="([^"]*)"`)
	for page, current := range map[string]string{
		"/":         `<ul class="shell-streams">`,
		"/slack":    `<a href="slack" aria-current="page"`,
		"/meetings": `<a href="meetings" aria-current="page"`,
	} {
		status, _, body := pageGet(t, addr, page, "")
		_, rail, _ := strings.Cut(body, `<div class="shell-rail">`)
		rail, _, _ = strings.Cut(rail, "</nav>")
		if status != http.StatusOK || !strings.Contains(rail, current) || strings.Count(rail, "aria-current") != map[bool]int{true: 0, false: 1}[page == "/"] ||
			strings.Contains(rail, "shell-switcher") {
			t.Errorf("GET %s = %d, its rail does not mark %s alone:\n%s", page, status, current, rail)
		}
		if strings.Contains(rail, "Worker") {
			t.Errorf("GET %s's rail draws a Worker:\n%s", page, rail)
		}
		if !strings.Contains(rail, `<li><a href="meetings"`) {
			t.Errorf("GET %s's rail lacks Meetings:\n%s", page, rail)
		}
		if strings.Contains(rail, "sessions") {
			t.Errorf("GET %s's rail offers agent sessions:\n%s", page, rail)
		}
		from := base.ResolveReference(&url.URL{Path: page})
		for _, m := range href.FindAllStringSubmatch(rail, -1) {
			target, err := url.Parse(m[1])
			if err != nil {
				t.Fatal(err)
			}
			if status, _, _ := pageGet(t, addr, from.ResolveReference(target).String(), ""); status != http.StatusOK {
				t.Errorf("GET %s's rail link %s answers %d", page, m[1], status)
			}
		}
	}
	for _, route := range []string{"/sessions", "/session?harness=claude-code&id=x"} {
		if status, _, _ := pageGet(t, addr, route, ""); status != http.StatusNotFound {
			t.Errorf("GET %s under --operator = %d, want 404: sessions are the CLI's", route, status)
		}
	}
}
