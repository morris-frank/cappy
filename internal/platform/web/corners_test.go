package web_test

import (
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// Every page draws its rounded corners as squircles, by one rule in the token
// sheet every layout inlines, keeping each radius so a browser without
// corner-shape still rounds them; a circle or a pill opts back to round,
// because a squircle at half the box squares its ends.
func TestEveryRoundedCornerIsASquircleButCirclesAndPills(t *testing.T) {
	page := fstest.MapFS{"page.html": {Data: []byte(`{{define "title"}}t{{end}}{{define "brand"}}b{{end}}` +
		`{{define "tagline"}}{{end}}{{define "main"}}{{end}}{{define "style"}}{{end}}`)}}
	tmpl, err := web.Parse(page, "page.html")
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := tmpl.Execute(&out, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "*,::before,::after{corner-shape:squircle}") {
		t.Error("the layout's token sheet draws no squircle corners")
	}
	for _, block := range unroundedEnds(string(web.Shared("cappy-worker"))) {
		t.Errorf("the shared sheet squares a circle or pill: %s", block)
	}
}

// unroundedEnds is each rule drawing a circle or pill (a 50% or 999px radius)
// without corner-shape:round.
func unroundedEnds(sheet string) []string {
	var bad []string
	for _, m := range ruleBlock.FindAllString(sheet, -1) {
		if fullRadius.MatchString(m) && !strings.Contains(m, "corner-shape:round") {
			bad = append(bad, m)
		}
	}
	return bad
}

var (
	ruleBlock  = regexp.MustCompile(`[^{}]*\{[^{}]*\}`)
	fullRadius = regexp.MustCompile(`border-radius:(50%|999px)`)
)
