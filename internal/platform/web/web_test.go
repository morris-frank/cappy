package web_test

import (
	"encoding/base64"
	"html"
	"html/template"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// A page is its own definitions drawn inside the shared layout, the token
// sheet inlined, and its values escaped by context.
func TestAPageIsDrawnInsideTheLayout(t *testing.T) {
	page := fstest.MapFS{"page.html": {Data: []byte(`{{define "title"}}t{{end}}{{define "brand"}}b{{end}}` +
		`{{define "tagline"}}{{.}}{{end}}{{define "main"}}{{template "said" .}}{{end}}` +
		`{{define "style"}}.only-here{}{{end}}`)}}
	tmpl, err := web.Parse(page, "page.html")
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := tmpl.Execute(&out, "<x>"); err != nil {
		t.Fatal(err)
	}
	body := out.String()
	for _, want := range []string{
		"<!doctype html>", "<title>t</title>", "--obsidian:#111111", ".only-here{}",
		"<header><b>b</b><span>&lt;x&gt;</span></header>", `<p class="said">&lt;x&gt;</p>`, "</html>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q:\n%s", want, body)
		}
	}
}

// Two pages parsed over the layout never see each other's definitions.
func TestPagesDoNotShareDefinitions(t *testing.T) {
	define := func(main string) fstest.MapFS {
		return fstest.MapFS{"p.html": {Data: []byte(`{{define "title"}}{{end}}{{define "brand"}}{{end}}` +
			`{{define "tagline"}}{{end}}{{define "main"}}` + main + `{{end}}`)}}
	}
	first := web.Must(define("first"), "p.html")
	web.Must(define("second"), "p.html")
	var out strings.Builder
	if err := first.Execute(&out, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "first") || strings.Contains(out.String(), "second") {
		t.Errorf("the first page drew %s", out.String())
	}
}

// readsOnItsGround holds every text token a sheet declares at WCAG AA on the
// ground it is drawn on.
func readsOnItsGround(t *testing.T, name string, tokens map[string]string) {
	t.Helper()
	for _, pair := range [][2]string{
		{"ink", "page"},
		{"ink", "card"},
		{"muted", "card"},
		{"muted", "page"},
		{"link", "card"},
		{"on-accent", "accent"},
		{"ok-ink", "ok-ground"},
		{"failed-ink", "failed-ground"},
		{"running-ink", "running-ground"},
		{"warn-ink", "warn-ground"},
		{"brand-text", "card"},
		{"brand-text", "page"},
		{"brand-text", "brand-tint"},
		{"ink", "brand-tint"},
		{"on-brand", "brand"},
	} {
		if c := contrast(tokens[pair[0]], tokens[pair[1]]); math.IsNaN(c) || c < 4.5 {
			t.Errorf("%s: %s on %s is %.2f:1, under 4.5", name, pair[0], pair[1], c)
		}
	}
}

// colours is each colour custom property a sheet declares, by name, its value
// the hex without its #.
func colours(decls string) map[string]string {
	tokens := map[string]string{}
	for _, decl := range strings.Split(decls, ";") {
		if k, v, ok := strings.Cut(decl, ":#"); ok {
			tokens[k[strings.LastIndex(k, "--")+2:]] = v
		}
	}
	return tokens
}

// The shared sheet is one light palette whatever the binary — near-black ink on the
// grey page, white cards, ink links, a grey selection under dark text — with
// the binary's brand alone its own, every ink readable on its ground, fonts
// that fetch nothing and the shared type, spacing and control scale.
func TestTheSharedSheetIsOneLightPaletteEveryInkReadsOnItsGround(t *testing.T) {
	var palette map[string]string
	for binary, brand := range map[string]string{"cappy-worker": "00AA8E", "cappy-corpus": "EA6B65", "cappy": "2998ED"} {
		sheet := string(web.Shared(binary))
		tokens := colours(sheet)
		for name, want := range map[string]string{
			"brand": brand, "ink": "111111", "page": "F8F9FA", "card": "FFFFFF",
			"link": "111111", "selection": "E5E7EB", "on-selection": "111111", "on-accent": "FFFFFF",
		} {
			if tokens[name] != want {
				t.Errorf("%s: --%s is %q, want %s", binary, name, tokens[name], want)
			}
		}
		readsOnItsGround(t, "shared "+binary, tokens)
		if c := contrast(tokens["on-selection"], tokens["selection"]); c < 4.5 {
			t.Errorf("%s: selected text is %.2f:1, under 4.5", binary, c)
		}
		if c := contrast(tokens["link"], tokens["page"]); c < 4.5 {
			t.Errorf("%s: a link on the page is %.2f:1, under 4.5", binary, c)
		}
		for _, want := range []string{
			"color-scheme:light;", "::selection{background:var(--selection);color:var(--on-selection)}",
			"--sans:Inter,system-ui,", `--mono:"IBM Plex Mono",ui-monospace,`, "monospace;",
			"--title:24px;--ui:13px;--secondary:12px;--reading:15px;--reading-wide:16px;",
			"--space:4px;--radius:6px;--radius-container:8px;--control:32px",
			"@media (max-width:640px){:root{--control:44px}}",
		} {
			if !strings.Contains(sheet, want) {
				t.Errorf("%s: the shared sheet lacks %q", binary, want)
			}
		}
		for _, banned := range []string{"prefers-color-scheme", "dark", "@import", "url(", "@font-face", "http"} {
			if strings.Contains(sheet, banned) {
				t.Errorf("%s: the shared sheet carries %q", binary, banned)
			}
		}
		delete(tokens, "brand")
		delete(tokens, "brand-text")
		delete(tokens, "brand-tint")
		delete(tokens, "on-brand")
		if palette == nil {
			palette = tokens
		} else if !reflect.DeepEqual(palette, tokens) {
			t.Errorf("%s: the shared palette differs by binary beyond its brand: %v, %v", binary, tokens, palette)
		}
	}
}

// The shared sheet reaches only a page that draws it: the layout every page
// shares carries none of it.
func TestTheSharedSheetReachesOnlyAPageThatDrawsIt(t *testing.T) {
	page := fstest.MapFS{"page.html": {Data: []byte(`{{define "title"}}t{{end}}{{define "brand"}}b{{end}}` +
		`{{define "tagline"}}{{end}}{{define "main"}}m{{end}}{{define "style"}}{{.}}{{end}}`)}}
	tmpl := web.Must(page, "page.html")
	draw := func(sheet template.CSS) string {
		var out strings.Builder
		if err := tmpl.Execute(&out, sheet); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	bare, opted := draw(""), draw(web.Shared("cappy-corpus"))
	for _, shared := range []string{"--selection", "::selection", "--control", "--title", "--selection:#E5E7EB", "color-scheme:light;"} {
		if strings.Contains(bare, shared) {
			t.Errorf("the layout alone carries the shared %q", shared)
		}
		if !strings.Contains(opted, shared) {
			t.Errorf("a page drawing the shared sheet lacks %q", shared)
		}
	}
}

func contrast(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	return (max(la, lb) + 0.05) / (min(la, lb) + 0.05)
}

func luminance(hex string) float64 {
	v, err := strconv.ParseUint(hex, 16, 32)
	if err != nil || len(hex) != 6 {
		return math.NaN()
	}
	channel := func(c uint64) float64 {
		s := float64(c) / 255
		if s <= 0.03928 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(v>>16) + 0.7152*channel(v>>8&0xFF) + 0.0722*channel(v&0xFF)
}

// A binary's favicon is its mark as a standalone SVG data: URL, its brand
// parts filled in its brand, as no page sheet reaches a tab's icon.
func TestAFaviconIsTheBinarysMarkInItsBrand(t *testing.T) {
	for binary, brand := range map[string]string{"cappy": "#2998ED"} {
		data, ok := strings.CutPrefix(string(web.Favicon(binary)), "data:image/svg+xml;base64,")
		svg, err := base64.StdEncoding.DecodeString(data)
		if !ok || err != nil {
			t.Fatalf("%s's favicon is no base64 SVG data: URL: %v", binary, err)
		}
		for _, want := range []string{`<svg xmlns="http://www.w3.org/2000/svg"`, "<style>.brand{fill:" + brand + "}</style>", `class="brand"`} {
			if !strings.Contains(string(svg), want) {
				t.Errorf("%s's favicon lacks %q:\n%s", binary, want, svg)
			}
		}
	}
}

// Animated cappy is the vault's gif drawn from a data: URI, so no page needs a
// route for it, hidden from a screen reader, and the still character in its
// place for a reader who asks for reduced motion.
func TestAnimatedCappyIsTheGifWithTheStillCharacterForReducedMotion(t *testing.T) {
	page := fstest.MapFS{"page.html": {Data: []byte(`{{define "title"}}t{{end}}{{define "brand"}}b{{end}}{{define "tagline"}}{{end}}` +
		`{{define "main"}}{{template "character-cappy-animated"}}{{end}}`)}}
	var out strings.Builder
	if err := web.Must(page, "page.html").Execute(&out, nil); err != nil {
		t.Fatal(err)
	}
	body := out.String()
	_, img, ok := strings.Cut(body, `<img class="character" src="data:image/gif;base64,`)
	if !ok {
		t.Fatalf("no animated cappy <img> with a gif data: URI:\n%s", body)
	}
	encoded, tag, _ := strings.Cut(img, `"`)
	gif, err := base64.StdEncoding.DecodeString(html.UnescapeString(encoded)) // as a browser reads the attribute
	if err != nil || !strings.HasPrefix(string(gif), "GIF89a") {
		t.Errorf("the src decodes to %.6q (%v), want a GIF89a", gif, err)
	}
	tag, _, _ = strings.Cut(tag, ">")
	for _, want := range []string{`alt=""`, `aria-hidden="true"`} {
		if !strings.Contains(tag, want) {
			t.Errorf("the <img> lacks %s:%s", want, tag)
		}
	}
	if !strings.Contains(body, `class="character" viewBox="0 0 16 8"`) {
		t.Errorf("the still cappy is not beside the gif:\n%s", body)
	}
	sheet := string(web.Shared("cappy"))
	if !strings.Contains(sheet, "@media (prefers-reduced-motion:no-preference){.shell-header .shell-identity .cappy-animated>img{display:block}.shell-header .shell-identity .cappy-animated>svg{display:none}}") ||
		!strings.Contains(sheet, ".cappy-animated>img{display:none") {
		t.Errorf("the shell sheet does not hold the gif back unless motion is welcome")
	}
}
