package web_test

import (
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// Each claim mark is its word beside a shape the screen reader skips, an
// operator's assertion named as one; pending is a state with no mark; and
// each row saying why nothing is drawn names its kind in words.
func TestClaimMarksAndStateRowsCarryTheirWords(t *testing.T) {
	page := fstest.MapFS{"page.html": {Data: []byte(`{{define "title"}}t{{end}}{{define "brand"}}b{{end}}{{define "tagline"}}{{end}}` +
		`{{define "main"}}{{template "claim" "measured"}}|{{template "claim" "derived"}}|{{template "claim" "inferred"}}|{{template "claim" "asserted"}}|` +
		`{{template "pending" "Needs transcript"}}|{{template "empty" "Nothing here."}}|{{template "error" "it failed"}}|{{template "refusal" "not entitled"}}{{end}}`)}}
	var out strings.Builder
	if err := web.Must(page, "page.html").Execute(&out, nil); err != nil {
		t.Fatal(err)
	}
	body := out.String()
	for _, want := range []string{
		`<span class="claim claim-measured"><span class="claim-glyph" aria-hidden="true"></span>recorded</span>`,
		`<span class="claim claim-derived"><span class="claim-glyph" aria-hidden="true"></span>computed</span>`,
		`<span class="claim claim-inferred"><span class="claim-glyph" aria-hidden="true"></span>inferred</span>`,
		`<span class="claim claim-asserted"><span class="claim-glyph" aria-hidden="true"></span>operator assertion</span>`,
		`<span class="state-pending">Needs transcript</span>`,
		`<p class="row-state row-empty">Nothing here.</p>`,
		`<p class="row-state row-error" role="status"><span class="row-word">Not read</span><span>it failed</span></p>`,
		`<p class="row-state row-refusal" role="status"><span class="row-word">Refused</span><span>not entitled</span></p>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the partials lack %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `class="state-pending"><span class="claim-glyph"`) {
		t.Errorf("pending drew a claim's mark: it is a state")
	}
}

// The shared sheet tells the marks apart by shape — solid, half, dashed, and
// a square for an assertion — draws one set of controls with a disabled
// state that keeps its label legible, keeps keyboard focus visible, moves
// only where the reader has not asked for less, labels nothing under 12px,
// makes a phone's every field, disclosure and ticked box a 44px target as a
// control is, and draws every state's ink readable on the card and the page.
func TestTheSharedSheetDrawsControlsAndMarksAccessibly(t *testing.T) {
	sheet := string(web.Shared("cappy-worker"))
	for _, want := range []string{
		".claim-measured .claim-glyph{background:currentColor}",
		".claim-derived .claim-glyph{background:linear-gradient(90deg,currentColor 50%,transparent 50%)}",
		".claim-inferred .claim-glyph{border-style:dashed}",
		".claim-asserted .claim-glyph{border-radius:2px;background:currentColor}",
		".control-primary{", ".control-secondary{", ".control-text{",
		".control:disabled,.control[aria-disabled=true]{",
		".control:active:not(:disabled,[aria-disabled=true]){box-shadow:inset 0 1px 3px rgb(0 0 0 / .3)}",
		":focus-visible{outline:2px solid var(--stroke);outline-offset:2px}",
		"@media (prefers-reduced-motion:no-preference){.control{transition:",
		".section-head{", ".row-error .row-word{", ".row-refusal .row-word{",
		"@media (max-width:640px){input:not([type=checkbox],[type=radio],[type=hidden]),select,textarea{min-height:var(--control)}" +
			"summary{min-height:var(--control);box-sizing:border-box;padding-block:calc((var(--control) - 1lh) / 2)}" +
			"label:has(>input[type=checkbox],>input[type=radio]){display:inline-flex;align-items:center;min-height:var(--control)}}",
	} {
		if !strings.Contains(sheet, want) {
			t.Errorf("the shared sheet lacks %q", want)
		}
	}
	if strings.Contains(strings.Replace(sheet, "@media (prefers-reduced-motion:no-preference){.control{transition:", "", 1), "transition") {
		t.Errorf("the shared sheet moves something outside prefers-reduced-motion:no-preference")
	}
	if strings.Contains(strings.Replace(sheet, "@media (prefers-reduced-motion:no-preference){.sheet:not(details),details.sheet[open]{animation:", "", 1), "animation:sheet") {
		t.Errorf("the shared sheet slides a drawer in outside prefers-reduced-motion:no-preference")
	}
	if regexp.MustCompile(`opacity:0?\.`).MatchString(sheet) {
		t.Errorf("the shared sheet dims something by opacity, which a disabled label reads through")
	}
	for _, size := range regexp.MustCompile(`font(?:-size)?:[^;}]*?\b(\d+)px`).FindAllStringSubmatch(sheet, -1) {
		if px := size[1]; len(px) == 1 || px < "12" && len(px) == 2 {
			t.Errorf("the shared sheet labels something at %spx, under 12: %s", px, size[0])
		}
	}
	tokens := colours(sheet)
	for _, pair := range [][2]string{
		{"ok-ink", "card"},
		{"running-ink", "card"},
		{"warn-ink", "card"},
		{"failed-ink", "card"},
		{"ok-ink", "page"},
		{"running-ink", "page"},
		{"warn-ink", "page"},
		{"failed-ink", "page"},
		{"on-accent", "ink"},
		{"on-accent", "muted"},
		{"muted", "rule"},
		{"muted", "card"},
	} {
		if c := contrast(tokens[pair[0]], tokens[pair[1]]); c < 4.5 {
			t.Errorf("%s on %s is %.2f:1, under 4.5", pair[0], pair[1], c)
		}
	}
}

// Both surfaces open a record's detail in one drawer geometry, the shared
// sheet's: 560-600px on the right, scrolling on its own, the full width on a
// phone, in the page's flow on paper — an element drawn open, or a native
// details only while it is open, so a closed one stays where it is drawn.
func TestTheDrawerIsOneSheetOnBothSurfaces(t *testing.T) {
	sheet := string(web.Shared("cappy"))
	open := ".sheet:not(details),details.sheet[open]{"
	for _, want := range []string{
		open + "position:fixed;z-index:20;top:0;right:0;bottom:0;width:clamp(560px,40vw,600px);max-width:100%;box-sizing:border-box;overflow-y:auto;",
		"@media (max-width:640px){" + open + "width:100%;",
		"@media print{" + open + "position:static;",
	} {
		if !strings.Contains(sheet, want) {
			t.Errorf("the shared sheet lacks %q", want)
		}
	}
	if strings.Contains(sheet, ".sheet{") || strings.Contains(sheet, "details.sheet{") {
		t.Error("the sheet positions a closed details, which would cover the page with no way to open it")
	}
}
