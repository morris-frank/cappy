package app

import (
	"html/template"
	"net/http"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// The token page is where a person with a browser hands the worker their own
// Claude token: whether one is stored and since when, a field taking what
// `claude setup-token` printed, and a delete behind a confirmation. Like `/`
// it is a rendering of catalogue rows — account-token-show, -set and -delete
// — and not a row of its own, behind the same identifier, roster and
// same-origin refusal. The token reaches the store and nothing else: no page
// draws it, and a post is answered "stored" or its refusal in words.
func (e *Endpoint) tokenPage(mux *http.ServeMux) {
	mux.HandleFunc("GET /token", func(w http.ResponseWriter, r *http.Request) {
		e.drawTokenPage(w, r, http.StatusOK, "")
	})
	mux.Handle("POST /token", http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxArguments)
		token := strings.TrimSpace(r.PostFormValue("token"))
		if token == "" {
			e.drawTokenPage(w, r, http.StatusBadRequest, "the field was empty: paste what `claude setup-token` printed")
			return
		}
		e.tokenWrite(w, r, "account-token-set", []string{token})
	})))
	mux.Handle("POST /token/delete", http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxArguments)
		if r.PostFormValue("confirm") == "" {
			e.drawTokenPage(w, r, http.StatusBadRequest, "nothing was deleted: tick the box to confirm")
			return
		}
		e.tokenWrite(w, r, "account-token-delete", nil)
	})))
}

// tokenWrite is one of the token rows' writes for the page's caller, the page
// redrawn with its one word or its refusal.
func (e *Endpoint) tokenWrite(w http.ResponseWriter, r *http.Request, operation string, args []string) {
	ctx := r.Context()
	caller, _ := CallerFrom(ctx)
	if !e.roster.Entitled(caller, operation) {
		e.drawTokenPage(w, r, http.StatusForbidden, notEntitled(operation))
		return
	}
	answer, err := e.routes()[operation].write(ctx, caller, args)
	if err != nil {
		code, words := e.refusal(r, operation, err)
		e.drawTokenPage(w, r, code, words)
		return
	}
	e.logger.InfoContext(ctx, "api surface", "method", r.Method, "operation", operation, "caller", caller, "page", true)
	e.drawTokenPage(w, r, http.StatusOK, answer.Summary)
}

type tokenView struct {
	Shell   web.Shell
	Tokens  template.CSS
	Favicon template.URL
	Caller  string
	Said    string
	Stored  bool
	Since   string
	// panel is why whether a token is stored is not drawn, where it is not.
	panel
}

func (e *Endpoint) drawTokenPage(w http.ResponseWriter, r *http.Request, code int, said string) {
	ctx := r.Context()
	caller, _ := CallerFrom(ctx)
	view := tokenView{Shell: e.shell(), Tokens: workerTokens, Favicon: workerFavicon, Caller: caller, Said: said}
	if !e.roster.Entitled(caller, "account-token-show") {
		view.panel = panel{Unread: notEntitled("account-token-show"), Refused: true}
	} else if shown, err := e.ports.Tokens.ShowClaudeToken(ctx, caller); err != nil {
		view.panel = e.unreadPanel(r, "account-token-show", err)
	} else if shown.Stored {
		view.Stored, view.Since = true, shown.Since.UTC().Format("2 January 2006, 15:04 MST")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	if err := tokenTemplate.Execute(w, view); err != nil {
		e.logger.WarnContext(ctx, "api surface: the token page was cut short", "err", err)
	}
}

var tokenTemplate = web.Must(pages, "token.html", "worker.html")
