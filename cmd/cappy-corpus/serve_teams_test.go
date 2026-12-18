package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

const teamsUser = "00000000-0000-0000-0000-00000000000a"

// reversed seals by reversing, enough to show nothing is kept in the clear.
type reversed struct{}

func (reversed) Encrypt(_ context.Context, p, _ []byte) ([]byte, error) { return reverse(p), nil }
func (reversed) Decrypt(_ context.Context, c, _ []byte) ([]byte, error) { return reverse(c), nil }

func reverse(b []byte) []byte {
	out := make([]byte, len(b))
	for i := range b {
		out[len(b)-1-i] = b[i]
	}
	return out
}

type clientSecret map[string]secrets.Value

func (c clientSecret) Access(_ context.Context, id string) (secrets.Value, error) {
	if v, ok := c[id]; ok {
		return v, nil
	}
	return "", secrets.ErrNotFound
}

// hostedEntra is the token endpoint and Graph's /me and revocation, recording
// what it was sent.
type hostedEntra struct {
	mu       sync.Mutex
	forms    []url.Values
	revoked  int
	server   *httptest.Server
	tokenHit int
}

func newHostedEntra(t *testing.T) *hostedEntra {
	f := &hostedEntra{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/token"):
			_ = r.ParseForm()
			f.forms = append(f.forms, r.PostForm)
			f.tokenHit++
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access", "refresh_token": "refresh-1", "expires_in": 3600})
		case r.URL.Path == "/me":
			_ = json.NewEncoder(w).Encode(map[string]string{"id": teamsUser, "userPrincipalName": "ada@acme.example"})
		case r.URL.Path == "/me/revokeSignInSessions" && r.Method == http.MethodPost:
			f.revoked++
			_, _ = io.WriteString(w, `{"value":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

func teamsConfig(revoke bool) config.TeamsSignIn {
	return config.TeamsSignIn{
		TenantID: "tenant", ClientID: "client", RedirectURL: "https://corpus.example.org/teams/callback",
		SecretsProject: "project", ClientSecret: "teams-secret", Bucket: "bucket", KMSKey: "key", RevokeSessions: revoke,
	}
}

// teamsServer is the routes as serve mounts them, every request IAP's reader
// as the X-Reader header names them.
func teamsServer(t *testing.T, cfg config.TeamsSignIn, entra *hostedEntra) (*httptest.Server, *msgraph.UserTokens) {
	t.Helper()
	tokens := msgraph.NewUserTokens(msgraph.UserTokensConfig{})
	sign := &teamsSignIn{cfg: cfg, tokens: tokens}
	if entra != nil {
		tokens = msgraph.NewUserTokens(msgraph.UserTokensConfig{TenantID: cfg.TenantID, ClientID: cfg.ClientID, Objects: objectstoretest.NewMemory(), Cipher: reversed{}})
		sign = &teamsSignIn{
			cfg: cfg, tokens: tokens, secrets: clientSecret{"teams-secret": "s3cret"},
			graph: []msgraph.Option{msgraph.WithLoginURL(entra.server.URL), msgraph.WithBaseURL(entra.server.URL)},
		}
	}
	mux := http.NewServeMux()
	sign.mount(mux)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(corpusapp.WithReader(r.Context(), r.Header.Get("X-Reader"))))
	}))
	t.Cleanup(server.Close)
	return server, tokens
}

// teamsAnswer is a response's status and header, its body read and closed.
type teamsAnswer struct {
	StatusCode int
	Header     http.Header
}

func teamsDo(t *testing.T, method, target, reader string, form url.Values) (teamsAnswer, string) {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(t.Context(), method, target, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Reader", reader)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	return teamsAnswer{resp.StatusCode, resp.Header}, string(data)
}

// startSignIn follows /teams/signin to Entra's authorize address and answers
// the state it carries.
func startSignIn(t *testing.T, server *httptest.Server, purpose, reader string) url.Values {
	t.Helper()
	resp, _ := teamsDo(t, http.MethodGet, server.URL+teamsPath+"/signin?for="+purpose, reader, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-in = %d, want a redirect to Entra", resp.StatusCode)
	}
	location, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	return location.Query()
}

func optIn(t *testing.T, server *httptest.Server) {
	t.Helper()
	authorize := startSignIn(t, server, "optin", "ada@acme.example")
	_, page := teamsDo(t, http.MethodGet, server.URL+teamsPath+"/callback?code=c&state="+authorize.Get("state"), "ada@acme.example", nil)
	pending := between(page, `name="pending" value="`, `"`)
	resp, said := teamsDo(t, http.MethodPost, server.URL+teamsPath+"/acknowledge", "ada@acme.example", url.Values{"pending": {pending}})
	if resp.StatusCode != http.StatusOK || !strings.Contains(said, "opted in") {
		t.Fatalf("acknowledge = %d %s", resp.StatusCode, said)
	}
}

func between(s, start, end string) string {
	_, after, _ := strings.Cut(s, start)
	got, _, _ := strings.Cut(after, end)
	return got
}

// Absent config, every route says the sign-in is disabled and starts nothing.
func TestTeamsSignInIsDisabledWithoutConfig(t *testing.T) {
	server, _ := teamsServer(t, config.TeamsSignIn{}, nil)
	for _, path := range []string{teamsPath, teamsPath + "/signin?for=optin", teamsPath + "/optout", teamsPath + "/callback?code=c&state=s"} {
		resp, body := teamsDo(t, http.MethodGet, server.URL+path, "ada@acme.example", nil)
		if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "disabled") || resp.Header.Get("Location") != "" {
			t.Errorf("%s = %d %q, want 404 saying disabled", path, resp.StatusCode, body)
		}
	}
}

// Signing in shows the versioned placeholder wording and keeps nothing; only
// the acknowledgement registers the person, its version stored, and then
// their token. The sign-in is the confidential client's, its secret sent only
// to the token endpoint, asking the hosted scopes. Its header is animated cappy.
func TestTeamsSignInRegistersOnlyAfterAcknowledgement(t *testing.T) {
	entra := newHostedEntra(t)
	server, tokens := teamsServer(t, teamsConfig(false), entra)

	authorize := startSignIn(t, server, "optin", "ada@acme.example")
	if authorize.Get("scope") != msgraph.HostedScopes || authorize.Get("client_secret") != "" || authorize.Get("state") == "" {
		t.Fatalf("authorize = %v, want the hosted scopes, a state and no secret", authorize)
	}
	resp, page := teamsDo(t, http.MethodGet, server.URL+teamsPath+"/callback?code=c&state="+authorize.Get("state"), "ada@acme.example", nil)
	header := between(page, `<header class="shell-header">`, "</header>")
	if !strings.Contains(header, `<span class="cappy-animated"><img class="character" src="data:image/gif;base64,`) {
		t.Errorf("the page's header is not animated cappy:\n%s", header)
	}
	for _, want := range []string{teamsWordingVersion, "ada@acme.example"} {
		if resp.StatusCode != http.StatusOK || !strings.Contains(page, want) {
			t.Fatalf("acknowledgement page = %d, lacks %q:\n%s", resp.StatusCode, want, page)
		}
	}
	if form := entra.forms[0]; form.Get("client_secret") != "s3cret" || form.Get("code") != "c" || form.Get("scope") != msgraph.HostedScopes {
		t.Errorf("token request = %v, want the code redeemed by the confidential client", form)
	}
	if _, found, _ := tokens.Consent(t.Context(), teamsUser); found {
		t.Fatal("signing in recorded consent")
	}
	if _, found, _ := tokens.For(teamsUser).Read(t.Context()); found {
		t.Fatal("signing in kept a token")
	}

	pending := between(page, `name="pending" value="`, `"`)
	if resp, _ := teamsDo(t, http.MethodPost, server.URL+teamsPath+"/acknowledge", "bob@acme.example", url.Values{"pending": {pending}}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("another reader's acknowledgement = %d, want 400", resp.StatusCode)
	}
	if _, found, _ := tokens.Consent(t.Context(), teamsUser); found {
		t.Fatal("another reader registered ada")
	}

	// The refused attempt spent the pending sign-in: Ada signs in again.
	optIn(t, server)
	consent, found, err := tokens.Consent(t.Context(), teamsUser)
	if err != nil || !found || consent.WordingVersion != teamsWordingVersion || consent.UPN != "ada@acme.example" {
		t.Fatalf("consent = %+v %v %v, want the acknowledged version", consent, found, err)
	}
	if token, found, _ := tokens.For(teamsUser).Read(t.Context()); !found || token != "refresh-1" {
		t.Fatalf("token = %q %v, want the sign-in's", token, found)
	}
}

// A callback whose state this reader did not start is refused before any code
// is redeemed.
func TestTeamsSignInRefusesAStateItDidNotStart(t *testing.T) {
	entra := newHostedEntra(t)
	server, _ := teamsServer(t, teamsConfig(false), entra)
	authorize := startSignIn(t, server, "optin", "ada@acme.example")
	for _, c := range []struct{ state, reader string }{{"forged", "ada@acme.example"}, {authorize.Get("state"), "bob@acme.example"}} {
		resp, _ := teamsDo(t, http.MethodGet, server.URL+teamsPath+"/callback?code=c&state="+c.state, c.reader, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("callback %+v = %d, want 400", c, resp.StatusCode)
		}
	}
	if entra.tokenHit != 0 {
		t.Errorf("token endpoint called %d times, want none", entra.tokenHit)
	}
}

// An opt-out deletes the token and the record together, and revokes sessions
// only where configured, saying so either way.
func TestTeamsOptOutDeletesTokenAndConsent(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		entra := newHostedEntra(t)
		server, tokens := teamsServer(t, teamsConfig(revoke), entra)
		optIn(t, server)

		_, page := teamsDo(t, http.MethodGet, server.URL+teamsPath+"/optout", "ada@acme.example", nil)
		if !revoke && !strings.Contains(page, "Session revocation is disabled unless configured") {
			t.Errorf("opt-out page does not say revocation is disabled:\n%s", page)
		}
		authorize := startSignIn(t, server, "optout", "ada@acme.example")
		resp, said := teamsDo(t, http.MethodGet, server.URL+teamsPath+"/callback?code=c&state="+authorize.Get("state"), "ada@acme.example", nil)
		if resp.StatusCode != http.StatusOK || !strings.Contains(said, "opted out") {
			t.Fatalf("opt-out = %d %s", resp.StatusCode, said)
		}
		if _, found, _ := tokens.Consent(t.Context(), teamsUser); found {
			t.Error("the consent survived the opt-out")
		}
		if _, found, _ := tokens.For(teamsUser).Read(t.Context()); found {
			t.Error("the token survived the opt-out")
		}
		switch {
		case !revoke && (entra.revoked != 0 || !strings.Contains(said, "Session revocation is disabled unless configured")):
			t.Errorf("revoke off: %d revocations, said %q", entra.revoked, said)
		case revoke && (entra.revoked != 1 || !strings.Contains(said, "sessions are revoked")):
			t.Errorf("revoke on: %d revocations, said %q", entra.revoked, said)
		}
		// Only the opt-out sign-in asks for the revocation scope, and only
		// where it will be spent; the opt-in's kept token never carries it.
		optInScope, optOutScope := entra.forms[0].Get("scope"), entra.forms[len(entra.forms)-1].Get("scope")
		asked := strings.Contains(authorize.Get("scope"), "User.RevokeSessions.All") && strings.Contains(optOutScope, "User.RevokeSessions.All")
		if asked != revoke || strings.Contains(optInScope, "User.RevokeSessions.All") {
			t.Errorf("revoke %v: opt-out asked for the revocation scope %v, opt-in scope %q", revoke, asked, optInScope)
		}
	}
}
