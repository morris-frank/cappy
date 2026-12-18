package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/web"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// teamsPath is the hosted opt-in sign-in for Teams capture, mounted behind IAP
// alone: a person signs in as the [teams_signin] confidential client, is shown
// the wording, versioned by teamsWordingVersion, and is registered only once
// they acknowledge it, their refresh token kept under that consent
// (msgraph.UserTokens). Sign-in alone is not consent: the token it buys is
// held in this process for teamsPendingTTL and dropped unless acknowledged. An opt-out is a sign-in too, so the account
// whose token and record are deleted is the one that proved it. Not a
// catalogue row, for uploadPath's reason.
//
// The pending sign-in is this instance's memory: a callback reaching another
// instance is "start again", never a token kept without its acknowledgement.
const teamsPath = "/teams"

// teamsWordingVersion is stored in the register with every acknowledgement;
// teamsWording changing changes it.
const teamsWordingVersion = "2026-11-02"

// teamsWording is the acknowledgement a person opts in under.
const teamsWording = `By acknowledging, you let this hosted service keep a sealed Microsoft refresh token for your account and use it, as you, to read your own calendar and the Teams meetings on it, with their transcripts and recordings, into the meeting corpus, where each meeting is readable by its attendees.
You can opt out at any time; opting out deletes the token and this acknowledgement together.`

// teamsPendingTTL bounds how long a sign-in waits for its callback, and a
// signed-in person for their acknowledgement.
const teamsPendingTTL = 10 * time.Minute

//go:embed serve_teams.html
var teamsPage embed.FS

var teamsTemplate = web.Must(teamsPage, "serve_teams.html")

// teamsSignIn answers teamsPath. Disabled, every route says so and does
// nothing else.
type teamsSignIn struct {
	cfg     config.TeamsSignIn
	tokens  *msgraph.UserTokens
	secrets secrets.Store
	graph   []msgraph.Option
	now     func() time.Time

	mu sync.Mutex
	// started is each sign-in by its state; signedIn each person waiting to
	// acknowledge, by a nonce only their page carries.
	started  map[string]teamsStarted
	signedIn map[string]teamsSignedIn
}

type teamsStarted struct {
	reader, purpose, verifier string
	at                        time.Time
}

type teamsSignedIn struct {
	reader, objectID, upn string
	token                 *heldToken
	at                    time.Time
}

// newTeamsSignIn wires cfg's bucket, KMS key and Secret Manager by this
// service's own identity; a partial cfg is disabled.
func newTeamsSignIn(cfg config.TeamsSignIn) *teamsSignIn {
	t := &teamsSignIn{cfg: cfg, tokens: msgraph.NewUserTokens(msgraph.UserTokensConfig{})}
	if teamsConfigured(cfg) {
		google := googleTokens()
		t.tokens = msgraph.NewUserTokens(msgraph.UserTokensConfig{
			TenantID: cfg.TenantID,
			ClientID: cfg.ClientID,
			Objects:  gcs.New(cfg.Bucket, gcs.WithTokenSource(google)),
			Cipher:   msgraph.NewKMS(cfg.KMSKey, google),
		})
		t.secrets = secrets.NewSecretManager(cfg.SecretsProject, google)
	}
	return t
}

func teamsConfigured(c config.TeamsSignIn) bool {
	for _, v := range []string{c.TenantID, c.ClientID, c.RedirectURL, c.SecretsProject, c.ClientSecret, c.Bucket, c.KMSKey} {
		if strings.TrimSpace(v) == "" {
			return false
		}
	}
	return true
}

func (t *teamsSignIn) enabled() bool {
	return teamsConfigured(t.cfg) && t.tokens.Enabled() && t.secrets != nil
}

func (t *teamsSignIn) mount(mux *http.ServeMux) {
	mux.HandleFunc("GET "+teamsPath, t.home)
	mux.HandleFunc("GET "+teamsPath+"/optout", t.optOutPage)
	mux.HandleFunc("GET "+teamsPath+"/signin", t.signIn)
	mux.HandleFunc("GET "+teamsPath+"/callback", t.callback)
	mux.Handle("POST "+teamsPath+"/acknowledge", http.NewCrossOriginProtection().Handler(http.HandlerFunc(t.acknowledge)))
}

// teamsView is one drawing of the page.
type teamsView struct {
	Tokens                                                 template.CSS
	Favicon                                                template.URL
	Shell                                                  web.Shell
	Step, Said, UPN, Wording, Version, Pending, Revocation string
	Enabled, Done                                          bool
	HomePath, SignInPath, OptOutPath, AcknowledgePath      string
}

func (t *teamsSignIn) draw(w http.ResponseWriter, code int, view teamsView) {
	// The corpus page's sheet and frame, its listings linked from the root.
	view.Tokens, view.Favicon = web.Shared("cappy"), web.Favicon("cappy")
	view.Shell = web.Nav{Corpus: "/"}.Shell(web.Corpus, web.CurrentSection,
		web.Link{Label: "Meetings", Href: "/meetings"},
		web.Link{Label: "Literature", Href: "/literature"}, web.Link{Label: "Feeds", Href: "/feeds"},
		web.Link{Label: "Inbox", Href: "/inbox"}, web.Link{Label: "Library", Href: "/library"})
	view.Enabled = t.enabled()
	view.HomePath, view.SignInPath = teamsPath, teamsPath+"/signin"
	view.OptOutPath, view.AcknowledgePath = teamsPath+"/optout", teamsPath+"/acknowledge"
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; img-src data:")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if err := teamsTemplate.Execute(w, view); err != nil {
		slog.Warn("teams sign-in: page not drawn", "err", err)
	}
}

// say draws said and nothing else, code the status.
func (t *teamsSignIn) say(w http.ResponseWriter, code int, said string) {
	t.draw(w, code, teamsView{Said: said, Done: true})
}

func (t *teamsSignIn) disabled(w http.ResponseWriter) bool {
	if t.enabled() {
		return false
	}
	t.say(w, http.StatusNotFound, "Teams capture sign-in is disabled: [teams_signin] is not configured on this service.")
	return true
}

func (t *teamsSignIn) home(w http.ResponseWriter, _ *http.Request) {
	if t.disabled(w) {
		return
	}
	t.draw(w, http.StatusOK, teamsView{})
}

func (t *teamsSignIn) optOutPage(w http.ResponseWriter, _ *http.Request) {
	if t.disabled(w) {
		return
	}
	t.draw(w, http.StatusOK, teamsView{Step: "optout", Revocation: t.revocationWords()})
}

func (t *teamsSignIn) revocationWords() string {
	if t.cfg.RevokeSessions {
		return "Opting out also revokes every Microsoft sign-in session of yours, on every device."
	}
	return "Session revocation is disabled unless configured ([teams_signin] revoke_sessions): your Microsoft sign-in sessions are left as they are."
}

// signIn sends the reader to Entra with a fresh state and PKCE verifier, the
// state bound to who IAP says they are.
func (t *teamsSignIn) signIn(w http.ResponseWriter, r *http.Request) {
	if t.disabled(w) {
		return
	}
	reader, _ := corpusapp.ReaderFrom(r.Context())
	purpose := r.URL.Query().Get("for")
	if purpose != "optin" && purpose != "optout" {
		t.say(w, http.StatusBadRequest, "say whether this sign-in is to opt in or to opt out")
		return
	}
	verifier, err := randomURLSafe(32)
	state, stateErr := randomURLSafe(16)
	if err != nil || stateErr != nil {
		t.say(w, http.StatusInternalServerError, "no sign-in was started")
		return
	}
	hold(t, &t.started, state, teamsStarted{reader: reader, purpose: purpose, verifier: verifier, at: t.clock()})
	challenge := sha256.Sum256([]byte(verifier))
	client := t.client("", nil, purpose)
	http.Redirect(w, r, client.AuthorizeURL(t.cfg.RedirectURL, base64.RawURLEncoding.EncodeToString(challenge[:]), state), http.StatusSeeOther)
}

// callback redeems the code a sign-in this reader started brought back: for
// an opt-in it shows the wording and keeps nothing, for an opt-out it deletes.
func (t *teamsSignIn) callback(w http.ResponseWriter, r *http.Request) {
	if t.disabled(w) {
		return
	}
	ctx := r.Context()
	reader, _ := corpusapp.ReaderFrom(ctx)
	q := r.URL.Query()
	started, found := take(t, &t.started, q.Get("state"))
	switch {
	case !found || started.reader != reader:
		t.say(w, http.StatusBadRequest, "This is not a sign-in you started here, or it has expired: start again.")
		return
	case q.Get("error") != "" || q.Get("code") == "":
		t.say(w, http.StatusBadRequest, "Microsoft did not sign you in: "+strings.TrimSpace(q.Get("error")+" "+q.Get("error_description")))
		return
	}
	secret, err := t.secrets.Access(ctx, t.cfg.ClientSecret)
	if err != nil {
		slog.WarnContext(ctx, "teams sign-in: the client credential was not read", "err", err)
		t.say(w, http.StatusServiceUnavailable, "The sign-in's client credential could not be read; nothing was changed.")
		return
	}
	held := &heldToken{}
	client := t.client(secret, held, started.purpose)
	if err := client.SignIn(ctx, q.Get("code"), started.verifier, t.cfg.RedirectURL); err != nil {
		slog.WarnContext(ctx, "teams sign-in: the code was not redeemed", "err", err)
		t.say(w, http.StatusBadGateway, "Microsoft did not complete the sign-in; nothing was changed.")
		return
	}
	var me struct {
		ID  string `json:"id"`
		UPN string `json:"userPrincipalName"`
	}
	if err := client.GetJSON(ctx, client.BaseURL()+"/me?$select=id,userPrincipalName", &me); err != nil || me.ID == "" {
		slog.WarnContext(ctx, "teams sign-in: who signed in was not read", "err", err)
		t.say(w, http.StatusBadGateway, "Microsoft did not say who signed in; nothing was changed.")
		return
	}
	if started.purpose == "optout" {
		t.optOut(ctx, w, client, me.ID)
		return
	}
	pending, err := randomURLSafe(16)
	if err != nil {
		t.say(w, http.StatusInternalServerError, "Nothing was kept: start again.")
		return
	}
	hold(t, &t.signedIn, pending, teamsSignedIn{reader: reader, objectID: me.ID, upn: me.UPN, token: held, at: t.clock()})
	t.draw(w, http.StatusOK, teamsView{Step: "acknowledge", UPN: me.UPN, Wording: teamsWording, Version: teamsWordingVersion, Pending: pending})
}

// acknowledge registers the person whose page carried pending: their consent
// at teamsWordingVersion, then the token their sign-in bought.
func (t *teamsSignIn) acknowledge(w http.ResponseWriter, r *http.Request) {
	if t.disabled(w) {
		return
	}
	ctx := r.Context()
	reader, _ := corpusapp.ReaderFrom(ctx)
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	signedIn, found := take(t, &t.signedIn, r.PostFormValue("pending"))
	if !found || signedIn.reader != reader {
		t.say(w, http.StatusBadRequest, "This acknowledgement is not one waiting for you, or it has expired: sign in again. Nothing was kept.")
		return
	}
	consent := msgraph.Consent{UserObjectID: signedIn.objectID, UPN: signedIn.upn, WordingVersion: teamsWordingVersion, AcknowledgedAt: t.clock()}
	if err := t.tokens.Acknowledge(ctx, consent); err != nil {
		slog.WarnContext(ctx, "teams sign-in: the acknowledgement was not recorded", "err", err)
		t.say(w, http.StatusInternalServerError, "Your acknowledgement was not recorded, so nothing was kept: try again.")
		return
	}
	if err := t.tokens.For(signedIn.objectID).Write(ctx, signedIn.token.token); err != nil {
		slog.WarnContext(ctx, "teams sign-in: the token was not kept", "err", err)
		t.say(w, http.StatusInternalServerError, "Your acknowledgement was recorded, but the sign-in was not kept: sign in again, or opt out.")
		return
	}
	slog.InfoContext(ctx, "teams sign-in: opted in", "version", teamsWordingVersion)
	t.say(w, http.StatusOK, "You are opted in to Teams capture as "+signedIn.upn+", under wording version "+teamsWordingVersion+".")
}

// optOut deletes objectID's token and consent together, then revokes their
// sessions only where configured, saying which.
func (t *teamsSignIn) optOut(ctx context.Context, w http.ResponseWriter, client *msgraph.Client, objectID string) {
	if err := t.tokens.OptOut(ctx, objectID); err != nil {
		slog.WarnContext(ctx, "teams sign-in: the opt-out was not completed", "err", err)
		t.say(w, http.StatusInternalServerError, "Your opt-out was not completed: try again.")
		return
	}
	said := "You are opted out: the token and the acknowledgement cappy kept for you are deleted. "
	switch {
	case !t.cfg.RevokeSessions:
		said += t.revocationWords()
	case client.RevokeSignInSessions(ctx) != nil:
		said += "Revoking your Microsoft sign-in sessions failed; they are left as they are."
	default:
		said += "Your Microsoft sign-in sessions are revoked."
	}
	slog.InfoContext(ctx, "teams sign-in: opted out", "revoke_sessions", t.cfg.RevokeSessions)
	t.say(w, http.StatusOK, said)
}

// client asks for User.RevokeSessions.All only on an opt-out that will spend
// it, so no token cappy keeps ever carries it.
func (t *teamsSignIn) client(secret secrets.Value, held *heldToken, purpose string) *msgraph.Client {
	scopes := msgraph.HostedScopes
	if purpose == "optout" && t.cfg.RevokeSessions {
		scopes += " User.RevokeSessions.All"
	}
	creds := msgraph.Credentials{TenantID: t.cfg.TenantID, ClientID: t.cfg.ClientID, ClientSecret: secret, Scopes: scopes}
	if held != nil {
		creds.Tokens = held
	}
	return msgraph.New(creds, t.graph...)
}

func (t *teamsSignIn) clock() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

// hold keeps v under key until taken or past teamsPendingTTL.
func hold[V any](t *teamsSignIn, pending *map[string]V, key string, v V) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.prune()
	if *pending == nil {
		*pending = map[string]V{}
	}
	(*pending)[key] = v
}

// take removes and answers key's entry, if it has not expired.
func take[V any](t *teamsSignIn, pending *map[string]V, key string) (V, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.prune()
	v, found := (*pending)[key]
	delete(*pending, key)
	return v, found
}

// prune drops what has waited past teamsPendingTTL; t.mu is held.
func (t *teamsSignIn) prune() {
	cutoff := t.clock().Add(-teamsPendingTTL)
	for state, s := range t.started {
		if s.at.Before(cutoff) {
			delete(t.started, state)
		}
	}
	for nonce, s := range t.signedIn {
		if s.at.Before(cutoff) {
			delete(t.signedIn, nonce)
		}
	}
}
