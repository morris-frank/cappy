package app

import (
	"embed"
	"html/template"
	"net/http"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// The worker serves a person with a browser one page, /token (token_page.go),
// and no dashboard: what the loop is doing is read in cappy's board and menu
// bar, through /v1 and the event stream, and `GET /` answers 404 like any
// other path no route claims.

// WithNav is where the token page's shared frame (web.Shell) links the
// corpus, as the composition root serving it was told; without it, nowhere.
func (e *Endpoint) WithNav(nav web.Nav) *Endpoint {
	e.nav = nav
	return e
}

// shell is the token page's frame: the Worker surface, with no child — the
// page is one screen — and the corpus linked where the root was told it.
func (e *Endpoint) shell() web.Shell {
	return e.nav.Shell(web.Worker, web.CurrentSection)
}

// panel is a reading the page does not draw: Unread, when set, is why,
// Refused whether that is a refusal — the roster's or the row's own — rather
// than a read that failed.
type panel struct {
	Unread  string
	Refused bool
}

// unreadPanel is a refused or failed read as a panel: a refusal unless the
// read failed, as refusal's code says.
func (e *Endpoint) unreadPanel(r *http.Request, operation string, err error) panel {
	code, words := e.refusal(r, operation, err)
	return panel{Unread: words, Refused: code != http.StatusInternalServerError}
}

// pages are the API's own pages, each its file and worker.html's chrome over
// web's layout.
//
//go:embed token.html worker.html
var pages embed.FS

// workerTokens is the sheet the token page draws in: the shared Cappy sheet
// branded cappy-worker's, the binary that serves this listener.
var (
	workerTokens  template.CSS = web.Shared("cappy-worker")
	workerFavicon template.URL = web.Favicon("cappy")
)
