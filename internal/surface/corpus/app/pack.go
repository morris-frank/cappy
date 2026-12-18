package app

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// pack answers GET /pack?locator=…, repeated: the selected items' Markdown,
// each exactly as /download hands it over, in one file under a header naming
// its source, title, link and provenance. Each is fetched as the reader, so
// MayRead decides as it does everywhere; an id the corpus does not answer is
// listed as skipped, unknown and refused alike, since the corpus answers
// both as absent and the pack must not tell them apart. A GET, not a post: it
// reads and writes nothing, and a link downloads it.
func (p *Page) pack(w http.ResponseWriter, r *http.Request) {
	var locators []string
	for _, locator := range r.URL.Query()["locator"] {
		if locator != "" && !slices.Contains(locators, locator) {
			locators = append(locators, locator)
		}
	}
	if len(locators) == 0 {
		http.Error(w, "?locator= is required, once per item", http.StatusBadRequest)
		return
	}
	var items []Document
	var skipped []string
	for _, locator := range locators {
		doc, found, err := p.answers.corpus.Fetch(r.Context(), locator)
		if err != nil {
			p.fail(w, r, err)
			return
		}
		if found {
			items = append(items, doc)
		} else {
			skipped = append(skipped, locator)
		}
	}
	var b strings.Builder
	noun := "items"
	if len(items) == 1 {
		noun = "item"
	}
	fmt.Fprintf(&b, "# Context pack\n\n%d %s, %d skipped, from %s\n", len(items), noun, len(skipped), r.Host)
	if len(skipped) > 0 {
		b.WriteString("\n## Skipped\n\n")
		for _, locator := range skipped {
			b.WriteString("- `" + locator + "`: not found, or not yours to read\n")
		}
	}
	for _, doc := range items {
		b.WriteString("\n<!-- mario:item " + doc.Locator + " -->\n## " + packTitle(doc) + "\n\n")
		b.WriteString("- Source: " + doc.Source + "\n- Link: " + pageURL(r, doc.Locator) + "\n")
		if provenance := packProvenance(doc); provenance != "" {
			b.WriteString("- Provenance: " + provenance + "\n")
		}
		b.WriteString("\n")
		b.WriteString(strings.TrimRight(doc.Markdown, "\n") + "\n")
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="context-pack-`+time.Now().UTC().Format("2006-01-02")+`.md"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(b.String()))
}

func packTitle(doc Document) string {
	if doc.Title == "" {
		return "No title held"
	}
	return doc.Title
}

// packProvenance is the record's claim and the captures it rests on where its
// record holds them, and empty where it holds none: the pack then leaves the
// line out, the item's own front matter carrying whatever it has.
func packProvenance(doc Document) string {
	if doc.Metadata == nil || doc.Metadata.Claim == "" {
		return ""
	}
	out := web.ClaimWord(string(doc.Metadata.Claim))
	if len(doc.Metadata.Inputs) > 0 {
		out += ", from " + strings.Join(doc.Metadata.Inputs, ", ")
	}
	return out
}
