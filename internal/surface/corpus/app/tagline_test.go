package app

import (
	"strings"
	"testing"
)

// The corpus page draws no tagline: neither a signed-in reader nor an
// anonymous one is told what the page is showing them, in the header or in
// the phone's menu sheet, and no empty context element stands in its place.
func TestTheCorpusPageDrawsNoReaderTagline(t *testing.T) {
	for _, reader := range []string{"ada@example.com", ""} {
		body := getAs(t, frontPage(frontCorpus, summaryOf{}), reader, "/").Body.String()
		for _, gone := range []string{"showing what you may read", "showing only what is public", "Signed in as", "Not signed in", `class="shell-context"`} {
			if strings.Contains(body, gone) {
				t.Errorf("reader %q: the corpus page draws %q", reader, gone)
			}
		}
		if !strings.Contains(body, `class="shell-menu"`) {
			t.Errorf("reader %q: the corpus page lost its menu sheet", reader)
		}
	}
}
