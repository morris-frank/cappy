package web_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// shellView is a page's view as one opting into the shell carries it.
type shellView struct {
	Shell web.Shell
	Who   string
}

func shellPage(t *testing.T) string {
	t.Helper()
	page := fstest.MapFS{"page.html": {Data: []byte(`{{define "title"}}t{{end}}{{define "brand"}}Cappy{{end}}` +
		`{{define "tagline"}}{{.Who}}{{end}}{{define "main"}}<p>m</p>{{end}}{{define "frame"}}{{template "shell" .}}{{end}}`)}}
	nav := web.Nav{Corpus: "./"}
	view := shellView{Who: "<ada>", Shell: nav.Shell(web.Corpus, web.CurrentSection,
		web.Link{Label: "Literature", Href: "literature"}, web.Link{Label: "Feeds", Href: "feeds", Current: web.CurrentPage})}
	var out strings.Builder
	if err := web.Must(page, "page.html").Execute(&out, view); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// A page opting into the shell draws its brand and signed-in context in the
// header, the rail beside its canvas with where the reader is
// marked, the same links behind a native disclosure for a phone, and an
// entry whose address nobody configured unlinked, saying so.
func TestAShellPageDrawsTheFrameAndMarksWhereTheReaderIs(t *testing.T) {
	body := shellPage(t)
	for _, want := range []string{
		`<header class="shell-header"><b class="shell-identity">Cappy</b><span class="shell-context">&lt;ada&gt;</span>`,
		`<details class="shell-menu"><summary>Menu</summary>`,
		`<div class="shell-rail"><nav class="shell-nav" aria-label="Mario">`,
		`<ul class="shell-streams"><li><a href="literature">Literature</a></li><li><a href="feeds" aria-current="page">Feeds</a></li></ul>`,
		`<main class="shell-canvas">` + "\n<p>m</p>\n</main>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the shell page lacks %q:\n%s", want, body)
		}
	}
	// One rail and one disclosure, each the whole navigation.
	if got := strings.Count(body, `<nav class="shell-nav" aria-label="Mario">`); got != 2 {
		t.Errorf("the shell draws %d navigations, want the rail's and the disclosure's", got)
	}
	if strings.Contains(body, "<header><b>") {
		t.Errorf("the shell page also drew the legacy header:\n%s", body)
	}
}

// Within the Corpus the rail is its own entries alone: no switcher list is
// drawn, in the rail or in the phone's disclosure, and no Worker entry
// either, the worker serving no browsing page for it to lead to. The worker's
// token page has no entries, so its rail is the link to the Corpus alone,
// the only way there.
func TestNoSwitcherIsDrawnWithinTheCorpus(t *testing.T) {
	body := shellPage(t)
	for _, gone := range []string{"shell-switcher", "Worker", ">Corpus<"} {
		if strings.Contains(body, gone) {
			t.Errorf("a corpus page draws %q:\n%s", gone, body)
		}
	}
	shell := web.Nav{Corpus: "https://corpus.example.com/"}.Shell(web.Worker, web.CurrentSection)
	page := fstest.MapFS{"page.html": {Data: []byte(`{{define "title"}}t{{end}}{{define "brand"}}b{{end}}` +
		`{{define "tagline"}}g{{end}}{{define "main"}}m{{end}}{{define "frame"}}{{template "shell" .}}{{end}}`)}}
	var out strings.Builder
	if err := web.Must(page, "page.html").Execute(&out, shellView{Shell: shell}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "shell-streams") || strings.Contains(out.String(), "Worker") ||
		!strings.Contains(out.String(), `<ul class="shell-switcher" aria-label="Surface">`+"\n"+`<li><a href="https://corpus.example.com/">Corpus</a></li>`+"\n</ul>") {
		t.Errorf("the worker's navigation is not the Corpus link alone:\n%s", out.String())
	}
}

// An entry is a compact card where the page gives it a mark, a count and a
// faint line, and a plain entry where it gives none; a count it could not
// read is drawn as unknown, never as a zero.
func TestAnEntryDrawsItsMarkCountAndMetaOnlyWhereGiven(t *testing.T) {
	page := fstest.MapFS{"page.html": {Data: []byte(`{{define "title"}}t{{end}}{{define "brand"}}b{{end}}` +
		`{{define "tagline"}}g{{end}}{{define "main"}}m{{end}}{{define "frame"}}{{template "shell" .}}{{end}}`)}}
	shell := web.Nav{Corpus: "./"}.Shell(web.Corpus, web.CurrentSection,
		web.Link{Label: "Slack", Href: "slack", Glyph: "slack", Count: "8.6k", Meta: "2h ago", Title: "Slack"},
		web.Link{Label: "Feeds", Href: "feeds", Glyph: "feeds", Count: web.UnknownCount},
		web.Link{Label: "Inbox", Href: "inbox"})
	var out strings.Builder
	if err := web.Must(page, "page.html").Execute(&out, shellView{Shell: shell}); err != nil {
		t.Fatal(err)
	}
	rail, _, _ := strings.Cut(out.String(), "</nav>")
	for _, want := range []string{
		`<li><a href="slack" title="Slack"><span class="shell-glyph"><svg class="icon icon-slack"`,
		`<span class="shell-label">Slack<span class="shell-meta">2h ago</span></span><span class="shell-count">8.6k</span></a></li>`,
		`<span class="shell-label">Feeds</span><span class="shell-count" aria-label="unknown">–</span></a></li>`,
		`<li><a href="inbox">Inbox</a></li>`,
	} {
		if !strings.Contains(rail, want) {
			t.Errorf("the rail lacks %q:\n%s", want, rail)
		}
	}
	if strings.Contains(rail, `shell-count">0<`) {
		t.Errorf("an unread count is drawn as zero:\n%s", rail)
	}
}

// The shell's frame is a 72px header, a 190px rail, 16px insets and 1440px at
// most, the rail a column held to the viewport with its switcher, where one is
// drawn, pinned to its bottom beneath a rule, marks alone below 768px, and on a
// phone the rail gone and the disclosure shown, the links its
// sheet carries beside the reader's line each a 44px target, and print hides
// it; it reaches a
// page through the shared sheet alone, never a binary's own.
func TestTheShellsFrameIsTheSharedSheets(t *testing.T) {
	sheet := string(web.Shared("cappy-worker"))
	for _, want := range []string{
		".shell{max-width:1440px;", "height:72px;", "grid-template-columns:190px minmax(0,1fr);", "gap:0 16px;padding:0 16px 16px}",
		".shell-menu{display:none}", "@media (max-width:640px){", ".shell-header>.shell-context,.shell-rail{display:none}", ".shell-menu{display:block;",
		".shell-sheet .shell-context a{display:inline-flex;align-items:center;min-height:var(--control)}",
		"position:sticky;top:16px;align-self:start;max-height:calc(100vh - 32px);", ".shell-rail .shell-nav{flex:1;", ".shell-nav{display:flex;flex-direction:column;",
		".shell-nav .shell-switcher{margin-top:auto;padding-top:12px;border-top:1px solid var(--line)}",
		"@media print{.shell-header,.shell-rail{display:none}",
		"@media (max-width:767px) and (min-width:641px){", ".shell{grid-template-columns:48px minmax(0,1fr)}",
	} {
		if !strings.Contains(sheet, want) {
			t.Errorf("the shared sheet lacks the shell's %q", want)
		}
	}
}

// The shell's header spans the top on the page's own ground — no card, no
// shadow, no rule beneath it, overriding tokens.css's obsidian header — and
// beneath it the rail and the canvas start level: the rail has no margin or
// padding above its first entry (S2), and the canvas is a borderless card
// raised by the shared shadow. A hovered entry is a surface tint and the
// current one the accent surface, neither bordered (S7).
func TestTheShellsHeaderSpansTheTopAndTheRailIsLevelWithTheCard(t *testing.T) {
	sheet := string(web.Shared("cappy-worker"))
	rule := func(selector string) string {
		_, rest, ok := strings.Cut(sheet, "\n"+selector+"{")
		if !ok {
			t.Fatalf("the shared sheet has no %s rule", selector)
		}
		body, _, _ := strings.Cut(rest, "}")
		return body
	}
	if rail := rule(".shell-rail"); !strings.Contains(rail, "margin:0;padding:0;") {
		t.Errorf(".shell-rail keeps a gap above its first entry: %s", rail)
	}
	if shell := rule(".shell"); !strings.Contains(shell, `grid-template-areas:"header header" "rail canvas";`) || !strings.Contains(shell, "gap:0 16px;") {
		t.Errorf(".shell does not set the rail and canvas level beneath a full-width header: %s", shell)
	}
	canvas := rule(".shell-canvas")
	for _, want := range []string{"background:var(--card);", "border:0;", "border-radius:16px;", "box-shadow:var(--elevation-card)"} {
		if !strings.Contains(canvas, want) {
			t.Errorf(".shell-canvas is not a borderless raised card, lacking %q: %s", want, canvas)
		}
	}
	if hover := rule(".shell-nav a:hover"); hover != "color:var(--ink);background:var(--surface-hover)" {
		t.Errorf("a hovered entry is %s", hover)
	}
	if active := rule(".shell-nav a[aria-current=page]"); active != "color:var(--accent);background:var(--accent-surface)" {
		t.Errorf("the current entry is %s", active)
	}
	if strings.Contains(sheet, "brand-wash") {
		t.Error("the shared sheet still reads a brand wash")
	}
	for selector, area := range map[string]string{".shell-header": "header", ".shell-rail": "rail", ".shell-canvas": "canvas"} {
		if body := rule(selector); !strings.HasPrefix(body, "grid-area:"+area+";") {
			t.Errorf("%s is not placed in the %s area: %s", selector, area, body)
		}
	}
	header := rule(".shell-header")
	for _, want := range []string{"padding:0;", "background:none;", "border:0;", "box-shadow:none"} {
		if !strings.Contains(header, want) {
			t.Errorf(".shell-header lacks %q, so it is inset from the canvas or carries a card or rule: %s", want, header)
		}
	}
	for _, unwanted := range []string{"var(--card)", "border-bottom", "var(--line)"} {
		if strings.Contains(header, unwanted) {
			t.Errorf(".shell-header carries %q: %s", unwanted, header)
		}
	}
	// The header and canvas are the same grid's children, so nothing wraps the
	// canvas in a column the header is not in.
	body := shellPage(t)
	if !strings.Contains(body, "</header>\n"+`<div class="shell-rail">`) || !strings.Contains(body, "</main></div>\n") || strings.Contains(body, "shell-body") {
		t.Errorf("the header, rail and canvas are not the shell's own children:\n%s", body)
	}
}

// A legacy page — one that does not define "frame" — draws the layout's own
// header, nav and main exactly as before the shell existed.
func TestALegacyPageDrawsAsBeforeTheShell(t *testing.T) {
	page := fstest.MapFS{"page.html": {Data: []byte(`{{define "title"}}t{{end}}{{define "brand"}}b{{end}}` +
		`{{define "tagline"}}g{{end}}{{define "nav"}}<nav>n</nav>{{end}}{{define "main"}}m{{end}}`)}}
	var out strings.Builder
	if err := web.Must(page, "page.html").Execute(&out, nil); err != nil {
		t.Fatal(err)
	}
	_, body, _ := strings.Cut(out.String(), "</style></head>")
	if want := "<body>\n<header><b>b</b><span>g</span></header>\n<nav>n</nav><main>\nm\n</main></body></html>\n"; body != want {
		t.Errorf("a legacy page's body is\n%q, want\n%q", body, want)
	}
	if strings.Contains(out.String(), "shell") {
		t.Error("a legacy page carries the shell")
	}
}

// The shell links another surface only at an http or https origin its
// deployment configured; anything else is unlinked, never guessed.
func TestOriginIsAnAbsoluteHTTPAddressOrNothing(t *testing.T) {
	for raw, want := range map[string]string{
		"https://corpus.example.com":       "https://corpus.example.com/",
		"https://corpus.example.com/":      "https://corpus.example.com/",
		"http://127.0.0.1:8080/mario":      "http://127.0.0.1:8080/mario/",
		"":                                 "",
		"corpus.example.com":               "",
		"/corpus":                          "",
		"javascript:alert(1)":              "",
		"https://u:p@corpus.example.com/":  "",
		"https://corpus.example.com/?a=b":  "",
		"https://corpus.example.com/#frag": "",
	} {
		if got := web.Origin(raw); got != want {
			t.Errorf("Origin(%q) = %q, want %q", raw, got, want)
		}
	}
}

// Nav marks the Corpus only where the Corpus is being read: from the
// worker's token page it is a plain link, as configured.
func TestNavMarksOnlyTheSurfaceBeingRead(t *testing.T) {
	nav := web.Nav{Corpus: "https://corpus.example.com/"}
	if shell := nav.Shell(web.Worker, web.CurrentSection); shell.Corpus != (web.Link{Label: "Corpus", Href: "https://corpus.example.com/"}) || shell.Children != nil {
		t.Errorf("the worker's shell is %+v", shell)
	}
	if shell := nav.Shell(web.Corpus, web.CurrentSection); shell.Corpus.Current != web.CurrentSection {
		t.Errorf("the corpus's shell is %+v", shell)
	}
}

// A switcher is no list at all, not a hidden one, wherever the reader is on a
// page of the Corpus, front or child; on the worker's token page, from which
// the Corpus is the one way on, it is drawn.
func TestTheSwitcherIsDrawnOnlyWhereItLeadsElsewhere(t *testing.T) {
	page := fstest.MapFS{"page.html": {Data: []byte(`{{define "title"}}t{{end}}{{define "brand"}}b{{end}}` +
		`{{define "tagline"}}g{{end}}{{define "main"}}m{{end}}{{define "frame"}}{{template "shell" .}}{{end}}`)}}
	for _, c := range []struct {
		name    string
		shell   web.Shell
		drawn   bool
		entries int
	}{
		{"the corpus's front page alone", web.Nav{Corpus: "./"}.Shell(web.Corpus, web.CurrentPage), false, 0},
		{"the worker told no corpus", web.Nav{}.Shell(web.Worker, web.CurrentSection), false, 0},
		{"no surface configured", web.Nav{}.Shell(web.Corpus, web.CurrentPage), false, 0},
		{"the worker's token page", web.Nav{Corpus: "https://corpus.example.com/"}.Shell(web.Worker, web.CurrentSection), true, 1},
		{"a corpus child page", web.Nav{Corpus: "./"}.Shell(web.Corpus, web.CurrentSection), false, 0},
	} {
		var out strings.Builder
		if err := web.Must(page, "page.html").Execute(&out, shellView{Shell: c.shell}); err != nil {
			t.Fatal(err)
		}
		_, rail, _ := strings.Cut(out.String(), `<div class="shell-rail">`)
		rail, _, _ = strings.Cut(rail, "</nav>")
		if got := strings.Contains(rail, `<ul class="shell-switcher"`); got != c.drawn {
			t.Errorf("%s: switcher drawn %v, want %v:\n%s", c.name, got, c.drawn, rail)
		}
		if !c.drawn && strings.Contains(rail, "<ul") {
			t.Errorf("%s: the rail still draws a list:\n%s", c.name, rail)
		}
		if got := strings.Count(rail, "<li>"); got != c.entries {
			t.Errorf("%s: the rail draws %d entries, want %d:\n%s", c.name, got, c.entries, rail)
		}
	}
}
