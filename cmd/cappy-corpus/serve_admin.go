package main

import (
	"bytes"
	"embed"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/web"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// adminPath is admin mode: what no reader's page offers, today `corpus purge
// --delete`'s purge and blocklist, for a reader whose [[roster]] row holds
// entitlementCorpusAdmin. Deny by default: anyone else, the public scope
// included, is answered 404 exactly as a route that is not there. A purge is
// listed first, writing nothing, and carried out only where the admin typed
// "purge" on that listing; the verb's own plan does both.
const adminPath = "/admin"

// entitlementCorpusAdmin is the [[roster]] entitlement admin mode reads, and
// teamCorpus's readsAll past the attendee rule. It grants no row of the worker's API (internal/surface/api/app's entitle.go
// knows it only so the shared roster parses).
const entitlementCorpusAdmin = "corpus-admin"

//go:embed serve_admin.html
var adminFile embed.FS

var adminTemplate = web.Must(adminFile, "serve_admin.html")

// corpusAdmin answers adminPath: who holds the grant, as config.toml said at
// start, and the store a purge plans over.
type corpusAdmin struct {
	admins []string
	data   objectstore.Store
}

func newCorpusAdmin(cfg config.Config, data objectstore.Store) corpusAdmin {
	admin := corpusAdmin{data: data}
	for _, member := range cfg.Roster {
		if slices.Contains(member.Entitlements, entitlementCorpusAdmin) {
			admin.admins = append(admin.admins, strings.ToLower(strings.TrimSpace(member.Email)))
		}
	}
	return admin
}

func (a corpusAdmin) mount(mux *http.ServeMux) {
	mux.HandleFunc("GET "+adminPath, a.gate(a.page))
	mux.Handle("POST "+adminPath+"/purge", http.NewCrossOriginProtection().Handler(a.gate(a.dryRun)))
	mux.Handle("POST "+adminPath+"/purge/confirm", http.NewCrossOriginProtection().Handler(a.gate(a.purge)))
}

// mark answers next under corpusapp.WithCorpusAdmin where the verified
// reader holds the grant, so the page opens /meetings on their own; it
// grants nothing, readsAll and gate deciding access from the roster.
func (a corpusAdmin) mark(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reader, known := corpusapp.ReaderFrom(r.Context())
		if known && slices.Contains(a.admins, strings.ToLower(strings.TrimSpace(reader))) {
			r = r.WithContext(corpusapp.WithCorpusAdmin(r.Context()))
		}
		next.ServeHTTP(w, r)
	})
}

// gate answers next to an admin alone, and 404 to anyone else.
func (a corpusAdmin) gate(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reader, known := corpusapp.ReaderFrom(r.Context())
		reader = strings.ToLower(strings.TrimSpace(reader))
		if !known || reader == "" || !slices.Contains(a.admins, reader) {
			http.NotFound(w, r)
			return
		}
		next(w, r, reader)
	}
}

type adminView struct {
	Tokens  template.CSS
	Favicon template.URL
	Said    string
	Item    string
	Plan    string
}

func (a corpusAdmin) page(w http.ResponseWriter, r *http.Request, _ string) {
	a.draw(w, r, http.StatusOK, adminView{})
}

// dryRun is the purge's listing: the verb's plan, nothing written.
func (a corpusAdmin) dryRun(w http.ResponseWriter, r *http.Request, _ string) {
	item := strings.TrimSpace(r.PostFormValue("item"))
	target, refused := a.target(r, item)
	if refused != "" {
		a.draw(w, r, http.StatusBadRequest, adminView{Item: item, Said: refused})
		return
	}
	var plan bytes.Buffer
	if err := purge(r.Context(), target, nil, false, nil, &plan, io.Discard); err != nil {
		a.fail(w, r, err)
		return
	}
	if plan.Len() == 0 {
		a.draw(w, r, http.StatusOK, adminView{Item: item, Said: "Nothing held names it."})
		return
	}
	a.draw(w, r, http.StatusOK, adminView{Item: item, Plan: plan.String()})
}

// purge carries out the plan, block first, where the admin typed "purge".
func (a corpusAdmin) purge(w http.ResponseWriter, r *http.Request, admin string) {
	item := strings.TrimSpace(r.PostFormValue("item"))
	if strings.TrimSpace(r.PostFormValue("confirm")) != "purge" {
		a.draw(w, r, http.StatusBadRequest, adminView{Item: item, Said: "Nothing purged: type purge, lowercase, to confirm."})
		return
	}
	target, refused := a.target(r, item)
	if refused != "" {
		a.draw(w, r, http.StatusBadRequest, adminView{Item: item, Said: refused})
		return
	}
	pepper := blocklistPepper()
	if len(pepper) == 0 {
		a.draw(w, r, http.StatusServiceUnavailable, adminView{Item: item, Said: "Nothing purged: " + envBlocklistPepper + " is unset here, and a purge it cannot block would be captured again."})
		return
	}
	index, err := newCorpusPurge()
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if err := purge(r.Context(), target, pepper, true, index, io.Discard, io.Discard); err != nil {
		a.fail(w, r, err)
		return
	}
	slog.InfoContext(r.Context(), "corpus admin: purged and blocked", "by", admin)
	a.draw(w, r, http.StatusCreated, adminView{Said: "Purged and blocked. The hosted search indexes drop it on the next hosted pass."})
}

// target is what item names, the verb's two spellings but a note's path,
// which on a server would read its disk: a meeting's locator, widened to the
// captures it holds, or a Jamie id.
func (a corpusAdmin) target(r *http.Request, item string) (purgeTarget, string) {
	switch {
	case strings.HasPrefix(item, "sha256:"):
		rows, served, err := touchedMeetings(r.Context(), []string{item}, nil)
		if !served {
			rows, err = scannedMeetings(r.Context(), a.data)
		}
		if err != nil {
			return purgeTarget{}, "The meetings could not be read."
		}
		seeds := []string{item}
		for _, row := range rows {
			if row.MeetingHash == item {
				for _, part := range row.Meeting.Parts {
					seeds = append(seeds, part.ContentHash)
				}
			}
		}
		return purgeTarget{seeds: seeds}, ""
	case jamieID.MatchString(item):
		return purgeTarget{sources: []intakedomain.Source{{Kind: intakedomain.SourceKindJamie, Locator: jamie.Locator(item)}}}, ""
	}
	return purgeTarget{}, "Not a meeting's locator (sha256:…) nor a Jamie id."
}

func (a corpusAdmin) draw(w http.ResponseWriter, r *http.Request, code int, view adminView) {
	view.Tokens, view.Favicon = web.Shared("cappy-corpus"), web.Favicon("cappy")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; img-src data:")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if err := adminTemplate.Execute(w, view); err != nil {
		slog.WarnContext(r.Context(), "corpus admin: page not drawn", "err", err)
	}
}

// fail logs and does not send, for the corpus page's reason.
func (a corpusAdmin) fail(w http.ResponseWriter, r *http.Request, err error) {
	slog.ErrorContext(r.Context(), "corpus admin: an operation failed", "err", err)
	http.Error(w, "the operation failed", http.StatusInternalServerError)
}
