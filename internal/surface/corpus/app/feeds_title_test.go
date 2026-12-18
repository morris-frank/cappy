package app

import (
	"strings"
	"testing"
)

// A feed entry's document title is its capture's label, the stamp before the
// title (intake's Label); a feed listing draws the title its note states,
// the date standing in its own column and nowhere else.
func TestAFeedListingDrawsTheTitleWithoutItsStamp(t *testing.T) {
	const title = "China and the Netherlands Discuss Plant Breeders’ Rights, AI and Robotics"
	doc := feedDoc("hortidaily", "1", "2026-11-05 18:25 "+title, "2026-11-05")
	doc.Markdown = strings.Replace(doc.Markdown, "type: note\n", "type: note\ntitle: \""+title+"\"\n", 1)

	for target, body := range map[string]string{
		"/":                        indexBody(t, "/", doc),
		"/feeds":                   indexBody(t, "/feeds", doc),
		"/feeds?order=publication": indexBody(t, "/feeds?order=publication", doc),
	} {
		for _, want := range []string{
			`open=feeds%2Fhortidaily%2F1">`,
			`<span class="row-title">` + title + `</span><span class="row-meta"><span class="publication">hortidaily</span></span><span class="row-date"><time class="num" datetime="2026-11-05" title="2026-11-05">`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("GET %s lacks %q:\n%s", target, want, body)
			}
		}
		if strings.Contains(body, "18:25") {
			t.Errorf("GET %s draws the label's stamp:\n%s", target, body)
		}
	}
}

// A feed note that states no title keeps the document's: nothing is guessed
// off the front of it.
func TestAFeedEntryWhoseNoteStatesNoTitleKeepsTheDocuments(t *testing.T) {
	doc := feedDoc("wur", "2", "2026-11-05 18:25 Field day", "2026-11-05")
	if got := doc.Entry().Title; got != doc.Title {
		t.Errorf("Entry().Title = %q, want %q", got, doc.Title)
	}
}

// A paper's feed writes a gene in italics as markup: a row and the reader's
// heading draw its emphasis, sub- and superscript, and any other tag as its
// words alone, never as literal tags.
func TestAFeedTitleDrawsItsInlineMarkup(t *testing.T) {
	const title = `A natural allele of <i>TaSCE1-A1</i> lifts CO<sub>2</sub> uptake<script>alert(1)</script> <a href=\"x\">here</a>`
	const drawn = `A natural allele of <i>TaSCE1-A1</i> lifts CO<sub>2</sub> uptake here`
	doc := feedDoc("plant-cell", "1", "Plant cell paper", "2026-11-05")
	doc.Markdown = strings.Replace(doc.Markdown, "type: note\n", "type: note\ntitle: \""+title+"\"\n", 1)
	for target, got := range map[string]string{
		"the /feeds row":     between(indexBody(t, "/feeds", doc), `<span class="row-title">`, "</span>"),
		"the reader's title": between(showBody(t, doc), "<h1>", "</h1>"),
	} {
		if got != drawn {
			t.Errorf("%s is %q, want %q", target, got, drawn)
		}
	}
}
