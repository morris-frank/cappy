package app

import (
	"context"
	"net/http"
	"strings"
)

// Hides is a reader hiding one item from themselves alone: Hide records it
// for the context's reader, answering false where they may not read the
// item, which is the page's 404 exactly as an absent one. Whoever serves
// Corpus drops a hidden item from everything it answers that reader.
type Hides interface {
	Hide(ctx context.Context, locator string) (bool, error)
}

// WithHides offers each shown document's hide to its reader.
func (p *Page) WithHides(hides Hides) *Page {
	p.hides = hides
	return p
}

// hide is POST /hide: one click, since it hides nothing from anyone else.
// The receipt goes back to the corpus, the item being gone from this reader's.
func (p *Page) hide(w http.ResponseWriter, r *http.Request) {
	if _, known := ReaderFrom(r.Context()); !known {
		http.NotFound(w, r)
		return
	}
	hidden, err := p.hides.Hide(r.Context(), strings.TrimSpace(r.PostFormValue("item")))
	switch {
	case err != nil:
		p.fail(w, r, err)
	case !hidden:
		http.NotFound(w, r)
	default:
		p.done(w, r, "Hidden from you: it no longer appears in your listings, search or downloads. Nobody else's corpus changed.")
	}
}
