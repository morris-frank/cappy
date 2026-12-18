package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

// JamieRefetches fetches a meeting held from Jamie again: Refetchable is
// whether the context's reader is offered it on doc's page, a meeting held
// from Jamie that they may correct, and Refetch replaces the held capture
// with Jamie's current answer and re-assembles the meeting, answering what
// it did in words and the meeting rebuilt. Offered to a reader IAP verified
// alone, as Overrides is: it reshapes the meeting for all its readers.
type JamieRefetches interface {
	Refetchable(ctx context.Context, doc Document) (bool, error)
	Refetch(ctx context.Context, meeting string) (said, rebuilt string, err error)
}

// A refetch's refusals: a meeting the reader may not correct, or held from
// no Jamie capture, is the page's 404 exactly as an absent one; Jamie no
// longer having it changes nothing and is said, never failed; and Jamie
// failing otherwise is said as a failure, never as gone.
var (
	ErrNotRefetchable   = errors.New("not a Jamie meeting the reader may correct")
	ErrJamieGone        = errors.New("jamie no longer has the meeting")
	ErrJamieUnavailable = errors.New("jamie did not answer the meeting")
)

// WithJamieRefetches offers a Jamie meeting's fetch on its page.
func (p *Page) WithJamieRefetches(refetches JamieRefetches) *Page {
	p.refetches = refetches
	return p
}

// refetchJamie is POST /jamie/refetch: one click, the receipt drawn beside
// the meeting rebuilt, or beside the one named where nothing changed.
func (p *Page) refetchJamie(w http.ResponseWriter, r *http.Request) {
	if _, known := ReaderFrom(r.Context()); !known {
		http.NotFound(w, r)
		return
	}
	said, rebuilt, err := p.refetches.Refetch(r.Context(), strings.TrimSpace(r.PostFormValue("meeting")))
	var refused refusal
	switch {
	case errors.Is(err, ErrNotRefetchable):
		http.NotFound(w, r)
	case errors.As(err, &refused) && errors.Is(err, ErrJamieGone):
		p.refuse(w, r, http.StatusOK, refused.reason)
	case errors.As(err, &refused) && errors.Is(err, ErrJamieUnavailable):
		p.refuse(w, r, http.StatusBadGateway, refused.reason)
	case err != nil:
		p.fail(w, r, err)
	default:
		p.beside(w, r, rebuilt, func(view *pageView) {
			view.Said, view.Done, view.BackTo, view.status = said, true, rebuilt, http.StatusCreated
		})
	}
}

// refetchOffer is whether doc's page offers its reader the fetch. One that
// cannot be decided is logged and not offered: the page is what the reader
// came for, and the route asks again.
func (p *Page) refetchOffer(r *http.Request, view *pageView, doc Document) {
	if p.refetches == nil || view.Reader == "" || doc.Metadata == nil {
		return
	}
	offered, err := p.refetches.Refetchable(r.Context(), doc)
	if err != nil {
		p.logger.ErrorContext(r.Context(), "corpus page: whether a meeting may be fetched again from Jamie could not be read", "err", err)
	}
	view.CanRefetch = offered && err == nil
}
