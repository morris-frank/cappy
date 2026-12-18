package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

// noAccount is a host with no GCE service account, whatever runs the test.
func noAccount() *accountSession { return nil }

// signedIn is a token source over fakeEntra whose Keychain holds a refresh
// token, on a clock the test moves.
func signedIn(t *testing.T) (tokenSource, *memoryStore, *time.Time) {
	t.Helper()
	l, store := fakeLogin(t)
	store.value = "refresh-0"
	now := time.Date(2026, 10, 11, 9, 0, 0, 0, time.UTC)
	return tokenSource{env: envWorkerToken, session: &entraSession{login: l, now: func() time.Time { return now }}}, store, &now
}

func TestAPastedTokenOverridesTheSignInAndKeepsTodaysAddress(t *testing.T) {
	s := newTokenSource(envOf(map[string]string{envWorkerToken: "iap"}), envWorkerToken, noAccount)
	token, err := s.token(t.Context(), "https://worker.example.com")
	if err != nil || token != "iap" || s.hosted("https://worker.example.com") != "https://worker.example.com" {
		t.Fatalf("token %q, %v; address %q", token, err, s.hosted("https://worker.example.com"))
	}
}

// One access token serves every request until five minutes before it
// expires; then the kept refresh token buys the next, and the one Entra
// rotated in is what the Keychain keeps.
func TestTheAccessTokenIsHeldUntilNearItsExpiry(t *testing.T) {
	s, store, now := signedIn(t)
	for range 2 {
		if token, err := s.token(t.Context(), "https://worker.example.com"); err != nil || token != "access-1" {
			t.Fatalf("token = %q, %v; want access-1 held", token, err)
		}
	}
	*now = now.Add(56 * time.Minute)
	if token, err := s.token(t.Context(), "https://worker.example.com"); err != nil || token != "access-2" || store.value != "refresh-2" {
		t.Fatalf("near expiry: token %q, %v, kept %q; want access-2 and refresh-2", token, err, store.value)
	}
}

func TestNoSignInIsADependencyNamingLogin(t *testing.T) {
	s, store, _ := signedIn(t)
	store.value = ""
	_, err := s.token(t.Context(), "https://worker.example.com")
	if exit := new(cli.ExitError); !errors.As(err, &exit) || exit.Code() != cli.ExitDependencyUnavailable {
		t.Fatalf("no sign-in = %v, want exit 4", err)
	}
}

func TestAnEntraTokenReachesTheHostsUnderEntraAndNamesItsIDTokensEmail(t *testing.T) {
	s, _, _ := signedIn(t)
	if got := s.hosted("https://corpus.example.com/vault.git"); got != "https://corpus.example.com/entra/vault.git" {
		t.Errorf("vault address = %q", got)
	}
	if email, err := s.email(t.Context()); err != nil || email != "ada@acme.example" {
		t.Errorf("email = %q, %v", email, err)
	}
}

// A hosted worker is asked under /entra with the access token; one on
// loopback, which no gateway fronts, is asked as it always was.
func TestAHostedWorkerIsAskedUnderEntra(t *testing.T) {
	var heard, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		heard, auth = r.URL.Path, r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"operation":"board","status":"ok"}`)
	}))
	defer srv.Close()
	for at, want := range map[string]string{
		srv.URL:              "/v1/board ",
		"http://worker.test": "/entra/v1/board Bearer access-1",
	} {
		w := mustWorker(t, at, "")
		w.tokens, _, _ = signedIn(t)
		// worker.test is the test server, however it is named.
		w.client = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
		}}}
		if _, err := w.read(t.Context(), "board"); err != nil || heard+" "+auth != want {
			t.Errorf("%s: asked %q, %v; want %q", at, heard+" "+auth, err, want)
		}
	}
}

// Every token source in one desk shares the Keychain's refresh token, so two
// refreshing at once take turns: the second spends what the first kept.
func TestTwoSourcesRefreshingAtOnceTakeTurns(t *testing.T) {
	a, _, _ := signedIn(t)
	b := tokenSource{env: envVaultToken, session: &entraSession{login: a.session.login, now: a.session.now}}
	errs := make(chan error, 2)
	for _, s := range []tokenSource{a, b} {
		go func() {
			_, err := s.token(t.Context(), "https://worker.example.com")
			errs <- err
		}()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Errorf("refresh: %v", err)
		}
	}
}
