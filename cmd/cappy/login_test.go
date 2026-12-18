package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

type memoryStore struct{ value string }

func (m *memoryStore) Read(context.Context) (string, bool, error) {
	return m.value, m.value != "", nil
}

func (m *memoryStore) Write(_ context.Context, value string) error {
	m.value = value
	return nil
}

// fakeEntra is a tenant's v2.0 endpoints: authorize remembers the PKCE
// challenge and redirects with a code, token honours that code only with the
// verifier that hashes to it, and each refresh token only once.
type fakeEntra struct {
	t         *testing.T
	challenge string
	issued    int
	spent     map[string]bool
}

func (f *fakeEntra) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/tenant/oauth2/v2.0/authorize":
		q := r.URL.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "cappy-app" ||
			q.Get("scope") != "api://cappy-app/mario offline_access openid email profile" {
			f.t.Errorf("authorize asked %v", q)
		}
		redirect, err := url.Parse(q.Get("redirect_uri"))
		if err != nil || redirect.Hostname() != "127.0.0.1" || redirect.Path != "/cappy" {
			f.t.Errorf("redirect_uri = %q, want http://127.0.0.1:<port>/cappy", q.Get("redirect_uri"))
		}
		f.challenge = q.Get("code_challenge")
		redirect.RawQuery = url.Values{"code": {"the-code"}, "state": {q.Get("state")}}.Encode()
		http.Redirect(w, r, redirect.String(), http.StatusFound)
	case "/tenant/oauth2/v2.0/token":
		_ = r.ParseForm()
		var ok bool
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			ok = r.Form.Get("code") == "the-code" && base64.RawURLEncoding.EncodeToString(sum[:]) == f.challenge
		case "refresh_token":
			held := r.Form.Get("refresh_token")
			ok = strings.HasPrefix(held, "refresh-") && !f.spent[held]
			f.spent[held] = true
		}
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant", "error_description": "AADSTS70000: no"})
			return
		}
		f.issued++
		claims := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"ada@acme.example"}`))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "access-" + string(rune('0'+f.issued)), "refresh_token": "refresh-" + string(rune('0'+f.issued)),
			"id_token": "header." + claims + ".signature", "expires_in": 3600,
		})
	default:
		http.NotFound(w, r)
	}
}

func fakeLogin(t *testing.T) (entraLogin, *memoryStore) {
	t.Helper()
	srv := httptest.NewServer(&fakeEntra{t: t, spent: map[string]bool{}})
	t.Cleanup(srv.Close)
	store := &memoryStore{}
	// The browser: it follows authorize's redirect back to the listener.
	browse := func(ctx context.Context, u string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			return err
		}
		return resp.Body.Close()
	}
	return entraLogin{authority: srv.URL + "/tenant/oauth2/v2.0", clientID: "cappy-app", store: store, open: browse, client: srv.Client()}, store
}

// A sign-in keeps the refresh token PKCE bought, and each refresh spends the
// kept one and keeps the one Entra rotated in its place.
func TestLoginKeepsTheRefreshTokenAndEachRefreshReplacesIt(t *testing.T) {
	l, store := fakeLogin(t)
	if err := l.login(t.Context(), io.Discard, io.Discard); err != nil {
		t.Fatalf("login: %v", err)
	}
	if store.value != "refresh-1" {
		t.Fatalf("kept %q after login, want refresh-1", store.value)
	}
	got, err := l.refresh(t.Context())
	if err != nil || got.AccessToken != "access-2" || store.value != "refresh-2" {
		t.Fatalf("refresh = %q, %v; kept %q, want access-2 and refresh-2", got.AccessToken, err, store.value)
	}
	// The spent token is gone from the store, so a replay would be refused.
	store.value = "refresh-1"
	_, err = l.refresh(t.Context())
	if exit := new(cli.ExitError); !errors.As(err, &exit) || exit.Code() != cli.ExitDependencyUnavailable {
		t.Fatalf("refresh with a spent token = %v, want exit 4", err)
	}
}

// A redirect whose state is not this sign-in's is refused, and Entra's own
// refusal ends the sign-in in its words.
func TestTheCallbackTakesOnlyItsOwnSignIn(t *testing.T) {
	codes := make(chan callback, 1)
	h := callbackHandler("ours", codes)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/cappy?state=theirs&code=x", nil))
	if rec.Code != http.StatusBadRequest || len(codes) != 0 {
		t.Fatalf("foreign state: %d, %d codes; want 400 and none", rec.Code, len(codes))
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/cappy?state=ours&error=access_denied&error_description=user+declined", nil))
	if got := <-codes; got.code != "" || got.err != "access_denied user declined" {
		t.Fatalf("refusal = %+v", got)
	}
}

// Nothing set signs in to the stamped tenant and app; the variables override.
func TestLoginDefaultsToTheStampedTenantAndApp(t *testing.T) {
	if goruntime.GOOS != "darwin" {
		t.Skip("the sign-in is kept in the macOS Keychain")
	}
	stamp(t, &defaultEntraTenant, "tenant.example.com")
	stamp(t, &defaultEntraAudience, "00000000-0000-0000-0000-000000000000")
	l, err := newEntraLogin(func(string) string { return "" })
	if err != nil || l.clientID != "00000000-0000-0000-0000-000000000000" || !strings.Contains(l.authority, "/tenant.example.com/") {
		t.Fatalf("login = %+v, %v", l, err)
	}
	l, err = newEntraLogin(envOf(map[string]string{envEntraTenant: "other", envEntraAudience: "app"}))
	if err != nil || l.clientID != "app" || !strings.Contains(l.authority, "/other/") {
		t.Fatalf("overridden login = %+v, %v", l, err)
	}
}

// An unstamped build with nothing set names the variable it is missing, first
// the tenant, then the app.
func TestAnUnstampedLoginIsADependencyNamingTheVariable(t *testing.T) {
	stamp(t, &defaultEntraTenant, "")
	stamp(t, &defaultEntraAudience, "")
	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{nil, envEntraTenant},
		{map[string]string{envEntraTenant: "tenant.example.com"}, envEntraAudience},
	} {
		_, err := newEntraLogin(envOf(c.env))
		if exit := new(cli.ExitError); !errors.As(err, &exit) || exit.Code() != cli.ExitDependencyUnavailable || !strings.Contains(err.Error(), c.want) {
			t.Errorf("env %v: %v, want exit 4 naming %s", c.env, err, c.want)
		}
	}
}

func TestWindowsCallbackProbeDoesNotConsumeTheSignIn(t *testing.T) {
	codes := make(chan callback, 1)
	h := callbackHandler("ours", codes)
	for _, tc := range []struct {
		state  string
		status int
	}{{"theirs", http.StatusBadRequest}, {"ours", http.StatusNoContent}} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/cappy?probe=1&state="+tc.state, nil))
		if rec.Code != tc.status || len(codes) != 0 {
			t.Fatalf("probe with state %q: got status %d and %d callbacks", tc.state, rec.Code, len(codes))
		}
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/cappy?state=ours&code=ok", nil))
	if len(codes) != 1 || (<-codes).code != "ok" {
		t.Fatal("the authorization callback did not deliver the code after the probe")
	}
}

func TestWindowsCredentialWriteKeepsTheTokenOutOfProcessArguments(t *testing.T) {
	dir := t.TempDir()
	// Record exactly what crossed the process boundary. The stand-in does no
	// credential storage or encryption.
	helper := `#!/bin/sh
printf '%s\n' "$@" > "$CAPPY_TEST_CAPTURE/argv"
/bin/cat > "$CAPPY_TEST_CAPTURE/stdin"
`
	if err := os.WriteFile(filepath.Join(dir, "powershell.exe"), []byte(helper), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("CAPPY_TEST_CAPTURE", dir)
	store := wslTokenStore{key: "account"}
	var firstArgs string
	for _, token := range []string{"test-refresh-one", "test-refresh-two"} {
		if err := store.Write(t.Context(), token); err != nil {
			t.Fatal(err)
		}
		args, err := os.ReadFile(filepath.Join(dir, "argv"))
		if err != nil {
			t.Fatal(err)
		}
		stdin, err := os.ReadFile(filepath.Join(dir, "stdin"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(args), token) || string(stdin) != "account\n"+token ||
			(firstArgs != "" && string(args) != firstArgs) {
			t.Fatal("the credential helper must receive the token on stdin only")
		}
		firstArgs = string(args)
	}
}

// Under WSL a new vault root is a link to a folder in the Windows profile,
// which Windows apps open as an ordinary path.
func TestWindowsVaultRootLinksIntoTheWindowsProfile(t *testing.T) {
	bin, profile := t.TempDir(), t.TempDir()
	for name, body := range map[string]string{
		"powershell.exe": "#!/bin/sh\nprintf 'C:\\\\Users\\\\User'\n",
		"wslpath":        "#!/bin/sh\nprintf '%s\\n' \"$CAPPY_TEST_PROFILE\"\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("CAPPY_TEST_PROFILE", profile)
	root := filepath.Join(t.TempDir(), "vault")
	var out strings.Builder
	if err := linkWindowsVault(t.Context(), root, &out); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(root); err != nil || target != filepath.Join(profile, "vault") {
		t.Fatalf("%s links to %q, %v", root, target, err)
	}
	if !strings.Contains(out.String(), `C:\Users\User\vault`) {
		t.Errorf("setup does not name the Windows folder:\n%s", out.String())
	}
}
