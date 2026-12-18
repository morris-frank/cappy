package app

import (
	"regexp"
	"strings"
	"testing"
)

// The corpus page's circles and pills opt back to round corners under the
// token sheet's squircle (web's corners_test.go): a squircle at half the box
// squares a circle and a pill's ends. A radius of half the control's height
// is a pill too, as is the 40px query line's 20px.
func TestTheCorpusPagesCirclesAndPillsStayRound(t *testing.T) {
	source, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	full := regexp.MustCompile(`border-radius:(50%|999px|20px|calc\(var\(--control\) / 2)`)
	for _, block := range regexp.MustCompile(`[^{}]*\{[^{}]*\}`).FindAllString(string(source), -1) {
		if full.MatchString(block) && !strings.Contains(block, "corner-shape:round") {
			t.Errorf("page.html squares a circle or pill: %s", strings.TrimSpace(block))
		}
	}
}
