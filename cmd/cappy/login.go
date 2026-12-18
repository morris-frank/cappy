package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/keychain"
)

// The tenant and the "Mario cappy" app registration, named as the worker's
// verifier names them: the access token's aud is the app's client id. A release
// build is stamped with them (release.yml's ENTRA_TENANT and ENTRA_AUDIENCE), so
// a desk signs in with nothing set; the variables override, and an unstamped
// build with neither is exit 4 naming the variable.
const (
	envEntraTenant   = "CAPPY_ENTRA_TENANT"
	envEntraAudience = "CAPPY_ENTRA_AUDIENCE"
)

var defaultEntraTenant, defaultEntraAudience string

// loginWait bounds how long the loopback listener waits for the browser.
const loginWait = 5 * time.Minute

// tokenStore is where the refresh token is kept, one value replaced whole.
type tokenStore interface {
	Read(ctx context.Context) (string, bool, error)
	Write(ctx context.Context, value string) error
}

// entraLogin is the authorization code flow with PKCE (RFC 7636) against one
// tenant's v2.0 endpoints, as a public client: cappy holds no secret, so the
// verifier is what binds the code to this process. No STS exchange follows,
// because IAP refuses a federated token (operator decision, 2026-10-11): the
// access token is the bearer the worker verifies itself.
type entraLogin struct {
	authority     string // https://login.microsoftonline.com/<tenant>/oauth2/v2.0
	clientID      string
	store         tokenStore
	open          func(context.Context, string) error
	checkLoopback func(ctx context.Context, callback, state string) error
	client        *http.Client
}

func newLoginCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "login")
	cmd.Long = "Sign in to Entra in your browser, as a public client with PKCE on an\n" +
		"ephemeral 127.0.0.1 port, asking for offline_access, openid, email, profile and the mario\n" +
		"API scope of the " + envEntraAudience + " app in " + envEntraTenant + ".\n" +
		"The refresh token is kept in the macOS Keychain or protected by Windows DPAPI\n" +
		"for the current Windows user in WSL. The access token stays in memory.\n\n" +
		"With --service-account, on a shared worker's GCE VM, sign the corpus's first JWT\n" +
		"as the VM's own service account instead and say which: there is no browser and\n" +
		"nothing to keep, and off a Mac on GCE every command signs as it unasked."
	var asAccount bool
	cmd.Flags().BoolVar(&asAccount, "service-account", false, "sign in as this GCE VM's service account, headless")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if asAccount {
			return accountLogin(cmd.Context(), gceAccount(), corpusPage(config.Fetch{}, os.Getenv), cmd.OutOrStdout())
		}
		l, err := newEntraLogin(os.Getenv)
		if err != nil {
			return err
		}
		return l.login(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	return cmd
}

func newEntraLogin(getenv func(string) string) (entraLogin, error) {
	tenant, audience := strings.TrimSpace(getenv(envEntraTenant)), strings.TrimSpace(getenv(envEntraAudience))
	if tenant == "" {
		tenant = defaultEntraTenant
	}
	if audience == "" {
		audience = defaultEntraAudience
	}
	for _, v := range [][2]string{{envEntraTenant, tenant}, {envEntraAudience, audience}} {
		if v[1] == "" {
			return entraLogin{}, cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("login: %s is unset, and this build was stamped with no default", v[0]))
		}
	}
	login := entraLogin{
		authority: "https://login.microsoftonline.com/" + url.PathEscape(tenant) + "/oauth2/v2.0",
		clientID:  audience,
		client:    httpx.New(httpx.WithTimeout(time.Minute)),
	}
	account := tenant + "/" + audience
	switch {
	case goruntime.GOOS == "darwin":
		login.store = keychain.Item{Service: "mario cappy entra", Account: account}
		login.open = openAudio
	case inWSL():
		login.store = wslTokenStore{key: fmt.Sprintf("%x", sha256.Sum256([]byte(account)))}
		login.open = openWSLBrowser
		login.checkLoopback = checkWSLLoopback
	default:
		return entraLogin{}, cli.NewExitError(cli.ExitDependencyUnavailable, errors.New("login: browser sign-in requires macOS or Windows WSL"))
	}
	return login, nil
}

// scope is the mario API scope the worker checks in scp, offline_access for
// the refresh token, openid and email for an ID token naming who commits,
// and profile for its name claim, the owner stamped on a note they add.
func (l entraLogin) scope() string {
	return "api://" + l.clientID + "/mario offline_access openid email profile"
}

// login runs one sign-in: the browser is sent to the authorize endpoint, the
// code comes back to a loopback listener on any free port (Entra ignores a
// loopback redirect's port), and the code and verifier buy the tokens.
func (l entraLogin) login(ctx context.Context, out, diag io.Writer) error {
	verifier, err := randomURLSafe(32)
	if err != nil {
		return err
	}
	state, err := randomURLSafe(16)
	if err != nil {
		return err
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("login: no loopback port to receive the sign-in on: %w", err)
	}
	redirect := fmt.Sprintf("http://127.0.0.1:%d/cappy", ln.Addr().(*net.TCPAddr).Port)

	codes := make(chan callback, 1)
	srv := &http.Server{Handler: callbackHandler(state, codes), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	if l.checkLoopback != nil {
		probe := url.Values{"state": {state}, "probe": {"1"}}
		if err := l.checkLoopback(ctx, redirect+"?"+probe.Encode(), state); err != nil {
			return err
		}
	}

	challenge := sha256.Sum256([]byte(verifier))
	authorize := l.authority + "/authorize?" + url.Values{
		"client_id":             {l.clientID},
		"response_type":         {"code"},
		"response_mode":         {"query"},
		"redirect_uri":          {redirect},
		"scope":                 {l.scope()},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}.Encode()
	if err := l.open(ctx, authorize); err != nil {
		cli.Writef(diag, "login: could not open the browser (%v); open this address to sign in:\n%s\n", err, authorize)
	} else {
		cli.Writef(diag, "login: sign in in the browser that just opened; waiting up to %s\n", loginWait)
	}

	var got callback
	select {
	case got = <-codes:
	case <-time.After(loginWait):
		return errors.New("login: the browser never came back with a sign-in; run `cappy login` again")
	case <-ctx.Done():
		return ctx.Err()
	}
	if got.err != "" {
		return fmt.Errorf("login: Entra refused the sign-in: %s", got.err)
	}
	tokens, err := l.token(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {got.code},
		"redirect_uri":  {redirect},
		"code_verifier": {verifier},
	})
	if err != nil {
		return err
	}
	if tokens.RefreshToken == "" {
		return errors.New("login: Entra answered no refresh token, so the next request would need the browser again; is offline_access granted?")
	}
	if err := l.store.Write(ctx, tokens.RefreshToken); err != nil {
		return fmt.Errorf("login: %w", err)
	}
	if _, windows := l.store.(wslTokenStore); windows {
		cli.Writef(out, "signed in; your Windows account protects the refresh token\n")
	} else {
		cli.Writef(out, "signed in; the refresh token is in the Keychain\n")
	}
	return nil
}

// refreshing makes the desk's refreshes take turns: its token sources each
// hold a session, but share one stored refresh token, and two at once both spent the same
// refresh token and raced to write (errSecDuplicateItem).
var refreshing sync.Mutex

// refresh buys a fresh access token with the kept refresh token and keeps
// the one Entra rotates in its place, so a refresh token is spent once.
func (l entraLogin) refresh(ctx context.Context) (tokenResponse, error) {
	refreshing.Lock()
	defer refreshing.Unlock()
	held, found, err := l.store.Read(ctx)
	if err != nil {
		return tokenResponse{}, fmt.Errorf("login: %w", err)
	}
	if !found {
		return tokenResponse{}, cli.NewExitError(cli.ExitDependencyUnavailable, errors.New("login: not signed in; run `cappy login`"))
	}
	tokens, err := l.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {held}})
	if err != nil {
		return tokenResponse{}, err
	}
	if tokens.RefreshToken != "" {
		if err := l.store.Write(ctx, tokens.RefreshToken); err != nil {
			return tokenResponse{}, fmt.Errorf("login: %w", err)
		}
	}
	return tokens, nil
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int    `json:"expires_in"`
	Error        string `json:"error"`
	Description  string `json:"error_description"`
}

// token posts one grant to the token endpoint. invalid_grant — a refresh
// token expired, revoked or already spent — is exit 4: signing in again is
// the dev's to do.
func (l entraLogin) token(ctx context.Context, form url.Values) (tokenResponse, error) {
	form.Set("client_id", l.clientID)
	form.Set("scope", l.scope())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.authority+"/token", strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := l.client.Do(req)
	if err != nil {
		return tokenResponse{}, cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("login: Entra's token endpoint: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()
	var tokens tokenResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tokens); err != nil {
		return tokenResponse{}, fmt.Errorf("login: Entra's token endpoint answered %s, unreadable: %w", resp.Status, err)
	}
	switch {
	case tokens.Error == "invalid_grant":
		return tokenResponse{}, cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("login: Entra no longer honours this sign-in (%s); run `cappy login`", firstLine(tokens.Description)))
	case resp.StatusCode != http.StatusOK || tokens.Error != "":
		return tokenResponse{}, fmt.Errorf("login: Entra's token endpoint answered %s: %s %s", resp.Status, tokens.Error, firstLine(tokens.Description))
	case tokens.AccessToken == "":
		return tokenResponse{}, errors.New("login: Entra's token endpoint answered no access token")
	}
	return tokens, nil
}

// callback is what the browser brought back: a code, or Entra's refusal.
type callback struct{ code, err string }

// callbackHandler answers the redirect. A request whose state is not this
// sign-in's is refused and the wait goes on, so nothing else on the machine
// can end it with a code of its own.
func callbackHandler(state string, codes chan<- callback) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /cappy", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") != state {
			http.Error(w, "This is not the sign-in cappy started.", http.StatusBadRequest)
			return
		}
		if q.Get("probe") == "1" {
			w.Header().Set("X-Cappy-Callback-State", state)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		got := callback{code: q.Get("code")}
		if e := q.Get("error"); e != "" || got.code == "" {
			got = callback{err: strings.TrimSpace(e + " " + firstLine(q.Get("error_description")))}
			_, _ = io.WriteString(w, "Cappy was not signed in; the terminal says why. You can close this tab.\n")
		} else {
			_, _ = io.WriteString(w, "Cappy is signed in. You can close this tab.\n")
		}
		select {
		case codes <- got:
		default:
		}
	})
	return mux
}

func randomURLSafe(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("login: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}
