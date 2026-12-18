// Package web is every web page cappy draws, as one layout: a base document,
// the partials and components pages share, and one plain-CSS token sheet,
// embedded and parsed with html/template alone, with the shared Cappy sheet
// (Shared) a page opts into. A page is a surface's own
// file defining "title", "brand", "tagline" and "main", and optionally
// "style" for rules no other page needs and "favicon" for its icon link
// (Favicon); Parse sets it over the layout. A page opts into the shared
// Cappy frame (Shell) by defining "frame" as {{template "shell" .}}; every
// other page draws the layout's own header, "nav" and main, unchanged.
//
// The sheet is inlined, never linked: the corpus and HTTP pages answer under
// `default-src 'none'`, which a stylesheet route would need widening for.
// templ and gomponents were rejected for a generator or a dependency where
// the standard library already escapes by context.
package web

import (
	"bytes"
	"embed"
	"encoding/base64"
	"fmt"
	"html/template"
	"image/color"
	"io/fs"
	"strings"

	"github.com/charmbracelet/colorprofile"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

//go:embed templates
var shared embed.FS

// cappyAnimated is the vault's brand/icon/cappy-animated-128.gif at commit
// a98630b, 128 pixels square, which "character-cappy-animated" draws as a
// data: URL, as Favicon draws a mark: a page needs no route for it, and the
// worker API and serve each count their kinds of request.
//
//go:embed templates/cappy-animated-128.gif
var cappyAnimated []byte

// base is the layout, partials and tokens, cloned for every page so no page
// sees another's definitions.
var base = template.Must(template.New("").Funcs(template.FuncMap{
	"cappyAnimated": func() template.URL {
		return template.URL("data:image/gif;base64," + base64.StdEncoding.EncodeToString(cappyAnimated)) // embedded bytes
	},
	"moment":        moment,
	"idTail":        idTail,
	"speakerColour": SpeakerColour,
	"claimWord":     ClaimWord,
}).ParseFS(shared, "templates/*.html", "templates/tokens.css"))

// ClaimWord is a claim kind in a reader's words, which the "claim" mark
// draws and any plain-text rendering reuses: measured reads "recorded",
// derived "computed", an operator's "asserted" "operator assertion".
func ClaimWord(kind string) string {
	switch kind {
	case "asserted":
		return "operator assertion"
	case "measured":
		return "recorded"
	case "derived":
		return "computed"
	}
	return kind
}

// Parse is the page matched by patterns in fsys over the shared layout, ready
// to Execute as a whole document.
func Parse(fsys fs.FS, patterns ...string) (*template.Template, error) {
	page, err := base.Clone()
	if err != nil {
		return nil, err
	}
	if _, err := page.ParseFS(fsys, patterns...); err != nil {
		return nil, err
	}
	return page.Lookup("layout"), nil
}

// Must is Parse for a page embedded in its binary, which either parses or is
// a build defect.
func Must(fsys fs.FS, patterns ...string) *template.Template {
	return template.Must(Parse(fsys, patterns...))
}

// Shared is the shared Cappy web sheet every page draws: one light palette
// whatever the binary — near-black ink on a #F8F9FA page, white cards, ink// links and focus, a grey selection under dark text — theme's unbranded light
// statuses, and binary's brand and its light inks (theme.BrandInksIn), so
// what a page draws in its brand keeps it; then templates/shared.css's type,
// spacing and control scale, its controls, section heads, state rows and
// claim marks (drawn by partials.html's templates of those names), and
// templates/shell.css's frame for a page that also draws the shell (Shell),
// every one of whose selectors is the shell's own class. It is light alone,
// declaring color-scheme light: the shared direction of 2026-11-02 draws one
// frame, and a dark one is its absence until it is designed. A binary's own
// light-and-dark sheet is retired: drawn under tokens.css's fixed light body,
// it left a dark-mode reader dark cards under dark text.
func Shared(binary string) template.CSS {
	var b strings.Builder
	b.WriteString(":root{color-scheme:light;")
	for _, t := range sharedPalette {
		fmt.Fprintf(&b, "--%s:%s;", t[0], t[1])
	}
	brand, ok := theme.BinaryBrand(binary)
	if !ok {
		brand = sharedLink
	}
	fmt.Fprintf(&b, "--brand:%s;", brand)
	if inks, ok := theme.BrandInksIn(binary, theme.Light); ok {
		fmt.Fprintf(&b, "--brand-text:%s;--brand-tint:%s;--on-brand:%s;", hex(inks.Text), hex(inks.Tint), hex(inks.On))
	}
	// The unbranded scheme's statuses, which a brand would otherwise tint.
	scheme, _ := theme.ForAt("", theme.Appearance{Variant: theme.Light}, colorprofile.TrueColor)
	writeStatuses(&b, scheme.Status)
	b.WriteString("}\n")
	b.Write(sharedScale)
	b.Write(shellFrame)
	return template.CSS(b.String()) // fixed hex colours, theme's derivations and embedded sheets
}

const sharedLink = "#111111" // ink: links inherit the text colour

// sharedPalette is Shared's neutrals, roles and selection, by the names the pages read.
var sharedPalette = [][2]string{
	{"page", "#F8F9FA"},
	{"card", "#FFFFFF"},
	{"line", "#D1D5DB"},
	{"rule", "#E5E7EB"},
	{"ink", "#111111"},
	{"muted", "#4A4A4A"},
	{"faint", "#767676"}, // a dashed edge or an unknown bar, never text
	{"field", "#4A4A4A"},
	{"accent", "#111111"},
	{"on-accent", "#FFFFFF"},
	{"link", sharedLink},
	{"stroke", sharedLink},
	{"selection", "#E5E7EB"}, // one selected subject, a fill a step above hover
	{"on-selection", "#111111"},
}

var (
	sharedScale = must(fs.ReadFile(shared, "templates/shared.css"))
	shellFrame  = must(fs.ReadFile(shared, "templates/shell.css"))
)

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err) // the sheet is embedded: a build defect
	}
	return b
}

// Favicon is binary's mark as the tab's icon: a data: URL, so a page needs no
// route and its CSP only img-src data:. A browser draws an icon outside the
// page's sheet, so the mark carries its brand fill itself.
func Favicon(binary string) template.URL {
	brand, _ := theme.BinaryBrand(binary)
	var svg bytes.Buffer
	style := template.HTML("<style>.brand{fill:" + brand + "}</style>") // a hex brands holds
	// A clone, since a template that has executed can no longer be cloned.
	if err := template.Must(base.Clone()).ExecuteTemplate(&svg, "mark-"+binary, style); err != nil {
		panic(err) // a binary with no mark asked for one: a build defect
	}
	return template.URL("data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(svg.Bytes()))
}

func writeStatuses(b *strings.Builder, s theme.Statuses) {
	for _, t := range []struct {
		name   string
		triple theme.StatusTriple
	}{{"ok", s.Positive}, {"failed", s.Negative}, {"running", s.Info}, {"warn", s.Warning}} {
		fmt.Fprintf(b, "--%[1]s:%[2]s;--%[1]s-ground:%[3]s;--%[1]s-ink:%[4]s;", t.name, hex(t.triple.Base), hex(t.triple.Field), hex(t.triple.Text))
	}
}

func hex(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("#%02X%02X%02X", r>>8, g>>8, b>>8)
}
