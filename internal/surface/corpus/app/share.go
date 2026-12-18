package app

import (
	"context"
	"net/http"
	"strings"
)

// Shares is an agent session's owner sharing it with the whole team, or
// taking that back. Sharing answers owned false where the context's reader
// is not the session's owner, and Share false likewise, which is the page's
// 404 exactly as an absent item.
type Shares interface {
	Sharing(ctx context.Context, locator string) (owned, shared bool, err error)
	Share(ctx context.Context, locator string, shared bool) (bool, error)
}

// WithShares offers each shown session's share to its owner.
func (p *Page) WithShares(shares Shares) *Page {
	p.shares = shares
	return p
}

// share is POST /share: shared=1 shares the item with the team, anything
// else stops sharing it.
func (p *Page) share(w http.ResponseWriter, r *http.Request) {
	if _, known := ReaderFrom(r.Context()); !known {
		http.NotFound(w, r)
		return
	}
	shared := r.PostFormValue("shared") == "1"
	done, err := p.shares.Share(r.Context(), strings.TrimSpace(r.PostFormValue("item")), shared)
	switch {
	case err != nil:
		p.fail(w, r, err)
	case !done:
		http.NotFound(w, r)
	case shared:
		p.done(w, r, "Shared with the team: everyone on the roster can now open this session.")
	default:
		p.done(w, r, "No longer shared: this session is yours alone again.")
	}
}
