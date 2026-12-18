package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// A shared worker — a VM no person signs in on — reaches a hosted cappy as
// its own Google service account: a JWT the account signs for itself through
// IAM Credentials, with the metadata server's access token, for the host's
// origin, sent to the host's IAP address (never /entra). Not the metadata
// server's ID token: core/gateway's IAP takes workforce identities, and from a
// program only a service account's own JWT (measured 2026-10-23). It needs Token Creator on itself, and serve
// answers it only where [serve] shared_readers names it. Nothing is kept: each
// JWT lives an hour, IAP's limit, and is signed afresh near its end.
const (
	signJWTURL     = "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/%s:signJwt"
	serviceAccount = "/computeMetadata/v1/instance/service-accounts/default/"
	jwtLife        = time.Hour
)

// gceAccount is the metadata server's account on a shared GCE worker.
// macOS and WSL desks use the person's browser sign-in.
var gceAccount = sync.OnceValue(func() *accountSession {
	if goruntime.GOOS == "darwin" || inWSL() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if !secrets.OnGCE(ctx, secrets.MetadataURL) {
		return nil
	}
	return newAccountSession(secrets.MetadataURL, signJWTURL)
})

// accountSession holds one JWT per audience until near its expiry.
type accountSession struct {
	metadata, signJWT string
	client            *http.Client
	now               func() time.Time

	mu    sync.Mutex
	email string
	held  map[string]heldJWT
}

type heldJWT struct {
	token   string
	expires time.Time
}

func newAccountSession(metadata, signJWT string) *accountSession {
	return &accountSession{
		metadata: strings.TrimSuffix(metadata, "/"), signJWT: signJWT,
		client: httpx.New(httpx.WithTimeout(30 * time.Second)), now: time.Now,
		held: map[string]heldJWT{},
	}
}

// jwtAudience is the audience IAP takes for target: its origin and every path.
func jwtAudience(target string) (string, error) {
	u, err := url.Parse(target)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("a service account signs for a host, and %q names none", target)
	}
	return u.Scheme + "://" + u.Host + "/*", nil
}

// token is the JWT for target's host.
func (a *accountSession) token(ctx context.Context, target string) (string, error) {
	audience, err := jwtAudience(target)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if held, ok := a.held[audience]; ok && a.now().Before(held.expires.Add(-tokenSlack)) {
		return held.token, nil
	}
	email, err := a.account(ctx)
	if err != nil {
		return "", err
	}
	var access struct {
		AccessToken string `json:"access_token"`
	}
	if err := a.call(ctx, http.MethodGet, a.metadata+serviceAccount+"token", nil, "", &access); err != nil {
		return "", err
	}
	now := a.now()
	claims, _ := json.Marshal(map[string]any{"iss": email, "sub": email, "aud": audience, "iat": now.Unix(), "exp": now.Add(jwtLife).Unix()})
	request, _ := json.Marshal(map[string]string{"payload": string(claims)})
	var signed struct {
		SignedJwt string `json:"signedJwt"`
	}
	if err := a.call(ctx, http.MethodPost, fmt.Sprintf(a.signJWT, url.PathEscape(email)), request, access.AccessToken, &signed); err != nil {
		return "", fmt.Errorf("%s signing its own JWT (does it hold Token Creator on itself?): %w", email, err)
	}
	a.held[audience] = heldJWT{token: signed.SignedJwt, expires: now.Add(jwtLife)}
	return signed.SignedJwt, nil
}

// account is the metadata server's account email, read once.
func (a *accountSession) account(ctx context.Context) (string, error) {
	if a.email != "" {
		return a.email, nil
	}
	var raw string
	if err := a.call(ctx, http.MethodGet, a.metadata+serviceAccount+"email", nil, "", &raw); err != nil {
		return "", err
	}
	a.email = strings.TrimSpace(raw)
	return a.email, nil
}

// call sends one request, decoding a 200's body into out (a *string takes it
// raw); the metadata server is told it is asked, IAM Credentials who asks.
func (a *accountSession) call(ctx context.Context, method, target string, body []byte, bearer string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if bearer == "" {
		req.Header.Set("Metadata-Flavor", "Google")
	} else {
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("service account: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch {
	case err != nil:
		return fmt.Errorf("service account: %w", err)
	case resp.StatusCode != http.StatusOK:
		return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("service account: %s answered %d: %s", req.URL.Host, resp.StatusCode, strings.TrimSpace(string(raw))))
	}
	if s, ok := out.(*string); ok {
		*s = string(raw)
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("service account: %s's answer: %w", req.URL.Host, err)
	}
	return nil
}

// accountLogin is `cappy login --service-account`: a, nil off GCE, signs its
// JWT for corpus, and says whose it is.
func accountLogin(ctx context.Context, a *accountSession, corpus string, out io.Writer) error {
	if a == nil {
		return cli.NewExitError(cli.ExitDependencyUnavailable, errors.New("login: this is a Mac or no GCE metadata server answers here, so there is no service account to sign in as"))
	}
	if corpus == "" {
		return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("login: %s is unset, and this build was stamped with no hosted corpus", envCorpusURL))
	}
	if _, err := a.token(ctx, corpus); err != nil {
		return err
	}
	cli.Writef(out, "signed in to %s as %s, this VM's service account; nothing is kept\n", corpus, a.email)
	return nil
}
