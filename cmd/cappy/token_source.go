package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// entraPrefix is the path the hosted gateway answers an Entra bearer on,
// stripped before the backend sees it; every other path stays behind IAP.
const entraPrefix = "/entra"

// tokenSlack is how long before its expiry a held access token is replaced.
const tokenSlack = 5 * time.Minute

// tokenSource is who cappy says the dev is to a hosted mario: the bearer
// pasted into env where one is set, as before `cappy login` existed, sent to
// today's IAP addresses; else the access token the stored refresh token
// buys, sent to the same hosts under /entra; on a GCE VM, a shared
// worker, its own service account's JWT, sent to the IAP addresses
// (service_account.go), as account finds it: gceAccount but in a test, which
// pins no host identity so it passes alike on a Mac and a GCE VM.
type tokenSource struct {
	env, override string
	session       *entraSession
	account       *accountSession
}

func newTokenSource(getenv func(string) string, env string, account func() *accountSession) tokenSource {
	s := tokenSource{env: env, override: strings.TrimSpace(getenv(env))}
	if s.override == "" {
		if s.account = account(); s.account != nil {
			return s
		}
		login, err := newEntraLogin(getenv)
		if err != nil {
			err = fmt.Errorf("%w; set %s to a token instead", err, env)
		}
		s.session = &entraSession{login: login, err: err, now: time.Now}
	}
	return s
}

// entraSession holds one access token in memory until near its expiry,
// refreshing under the lock so one process spends a refresh token once.
type entraSession struct {
	login entraLogin
	// err is why there is no login to refresh with.
	err error
	now func() time.Time

	mu      sync.Mutex
	held    tokenResponse
	expires time.Time
}

func (s *entraSession) tokens(ctx context.Context) (tokenResponse, error) {
	if s.err != nil {
		return tokenResponse{}, s.err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.held.AccessToken != "" && s.now().Before(s.expires.Add(-tokenSlack)) {
		return s.held, nil
	}
	got, err := s.login.refresh(ctx)
	if err != nil {
		return tokenResponse{}, err
	}
	s.held, s.expires = got, s.now().Add(time.Duration(got.ExpiresIn)*time.Second)
	return got, nil
}

func (s tokenSource) entra() bool { return s.session != nil }

// token is the bearer to send now to target, a hosted address: only a
// service account's depends on its host.
func (s tokenSource) token(ctx context.Context, target string) (string, error) {
	if s.account != nil {
		return s.account.token(ctx, target)
	}
	if !s.entra() {
		return s.override, nil
	}
	got, err := s.session.tokens(ctx)
	return got.AccessToken, err
}

// hosted is raw, a hosted base address, as this token reaches it.
func (s tokenSource) hosted(raw string) string {
	u, err := url.Parse(raw)
	if !s.entra() || err != nil || u.Host == "" {
		return raw
	}
	u.Path = entraPrefix + u.Path
	return u.String()
}

// email is who the token says the dev is: a pasted IAP token's own claim,
// read and never verified here, the Entra ID token's, or the service account.
func (s tokenSource) email(ctx context.Context) (string, error) {
	email, _, err := s.who(ctx)
	return email, err
}

// who is email and the dev's full name, the Entra ID token's name claim,
// which `cappy login` asks for with the profile scope. A pasted IAP token
// and a service account name nobody, so the name is empty.
func (s tokenSource) who(ctx context.Context) (email, name string, err error) {
	if s.account != nil {
		email, err = s.account.account(ctx)
		return email, "", err
	}
	token, whose := s.override, s.env
	if s.entra() {
		got, err := s.session.tokens(ctx)
		if err != nil {
			return "", "", err
		}
		token, whose = got.IDToken, "your Entra sign-in"
	}
	parts := strings.Split(token, ".")
	if len(parts) == 3 {
		if payload, err := base64.RawURLEncoding.DecodeString(parts[1]); err == nil {
			var claims struct {
				Email string `json:"email"`
				Name  string `json:"name"`
			}
			if json.Unmarshal(payload, &claims) == nil && claims.Email != "" {
				return claims.Email, strings.TrimSpace(claims.Name), nil
			}
		}
	}
	return "", "", fmt.Errorf("%s names no email, and the team vault takes only commits by whom it names", whose)
}

// refusedHint is what to do when a hosted cappy did not accept the token.
func (s tokenSource) refusedHint() string {
	if s.account != nil {
		return "a service account is answered only where mario-corpus's [serve] shared_readers names it and IAP lets it pass"
	}
	if s.entra() {
		return "run `cappy login`"
	}
	return "unset " + s.env + " to use `cappy login`'s sign-in, or set it to a token it takes"
}

// client is c signing every request with the token current when it is sent,
// so a connection kept longer than one access token lives stays signed in.
func (s tokenSource) client(c *http.Client) *http.Client {
	next := c.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	c.Transport = bearerTransport{tokens: s, next: next}
	return c
}

type bearerTransport struct {
	tokens tokenSource
	next   http.RoundTripper
}

func (b bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	token, err := b.tokens.token(req.Context(), req.URL.String())
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+token)
	return b.next.RoundTrip(req)
}
