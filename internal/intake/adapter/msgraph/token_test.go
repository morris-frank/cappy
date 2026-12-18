package msgraph_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// clearGraphEnv blanks every name ResolveCredentials consults, so a developer
// machine with a real tenant configured runs the same test as CI.
func clearGraphEnv(t *testing.T) {
	t.Helper()

	for _, name := range []string{
		"CAPPY_MSGRAPH_TENANT_ID", "AZURE_TENANT_ID",
		"CAPPY_MSGRAPH_CLIENT_ID", "AZURE_CLIENT_ID",
		"CAPPY_MSGRAPH_APP_CLIENT_ID", "CAPPY_MSGRAPH_APP_CLIENT_SECRET", "AZURE_CLIENT_SECRET",
	} {
		t.Setenv(name, "")
	}
	t.Setenv("HOME", t.TempDir())
	// secrets.Resolve falls back to a .env in the working directory; run from
	// one that has none, so the repository's own .env cannot answer for the
	// environment.
	t.Chdir(t.TempDir())
}

func TestResolveCredentials(t *testing.T) {
	clearGraphEnv(t)
	t.Setenv("CAPPY_MSGRAPH_TENANT_ID", "tenant-id")
	t.Setenv("CAPPY_MSGRAPH_CLIENT_ID", "client-id")

	creds, err := msgraph.ResolveCredentials()
	if err != nil {
		t.Fatalf("ResolveCredentials() error = %v, want nil", err)
	}
	if creds != (msgraph.Credentials{TenantID: "tenant-id", ClientID: "client-id"}) {
		t.Errorf("ResolveCredentials() = %+v, want the configured values", creds)
	}
}

// The Python tools cappy replaces already have a working tenant configured
// under these names. Re-keying a .env to switch tools is how one secret ends up
// under two names that drift apart.
func TestResolveCredentialsAcceptsTheAzureNames(t *testing.T) {
	clearGraphEnv(t)
	t.Setenv("AZURE_TENANT_ID", "tenant-id")
	t.Setenv("AZURE_CLIENT_ID", "client-id")

	creds, err := msgraph.ResolveCredentials()
	if err != nil {
		t.Fatalf("ResolveCredentials() error = %v, want nil", err)
	}
	if creds.TenantID != "tenant-id" {
		t.Errorf("TenantID = %q, want the AZURE_* fallback to be read", creds.TenantID)
	}
}

func TestResolveCredentialsPrefersTheCappyNames(t *testing.T) {
	clearGraphEnv(t)
	t.Setenv("CAPPY_MSGRAPH_TENANT_ID", "mario-tenant")
	t.Setenv("AZURE_TENANT_ID", "azure-tenant")
	t.Setenv("CAPPY_MSGRAPH_CLIENT_ID", "client-id")

	creds, err := msgraph.ResolveCredentials()
	if err != nil {
		t.Fatalf("ResolveCredentials() error = %v, want nil", err)
	}
	if creds.TenantID != "mario-tenant" {
		t.Errorf("TenantID = %q, want the mario-specific name to win", creds.TenantID)
	}
}

// Exit 4 rather than exit 1: an operator who has set one of two values has a
// configuration problem, and finding that out before a network round trip is
// the difference between a fix and a diagnosis.
func TestResolveCredentialsReportsAMissingValueAsNotFound(t *testing.T) {
	clearGraphEnv(t)
	t.Setenv("AZURE_TENANT_ID", "tenant-id")

	_, err := msgraph.ResolveCredentials()
	if !errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("ResolveCredentials() error = %v, want it to wrap secrets.ErrNotFound", err)
	}
	if err != nil && !strings.Contains(err.Error(), "CLIENT_ID") {
		t.Errorf("error = %q, want it to name the value that is missing", err)
	}
}

func TestResolveAppCredentialsRequiresItsOwnRegistration(t *testing.T) {
	clearGraphEnv(t)
	t.Setenv("CAPPY_MSGRAPH_TENANT_ID", "tenant")
	t.Setenv("CAPPY_MSGRAPH_CLIENT_ID", "delegated-client")
	t.Setenv("CAPPY_MSGRAPH_CLIENT_SECRET", "delegated-secret")
	t.Setenv("AZURE_CLIENT_ID", "other-client")
	t.Setenv("AZURE_CLIENT_SECRET", "other-secret")

	if _, err := msgraph.ResolveAppCredentials(); !errors.Is(err, secrets.ErrNotFound) || !strings.Contains(err.Error(), "CAPPY_MSGRAPH_APP_CLIENT_ID") {
		t.Fatalf("app credentials without an app client ID = %v, want missing app client ID", err)
	}
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_ID", "app-client")
	if _, err := msgraph.ResolveAppCredentials(); !errors.Is(err, secrets.ErrNotFound) || !strings.Contains(err.Error(), "CAPPY_MSGRAPH_APP_CLIENT_SECRET") {
		t.Fatalf("app credentials without an app secret = %v, want missing app secret", err)
	}
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_SECRET", "app-secret")
	creds, err := msgraph.ResolveAppCredentials()
	if err != nil || creds.TenantID != "tenant" || creds.ClientID != "app-client" || creds.ClientSecret != "app-secret" || !creds.AppOnly {
		t.Fatalf("app credentials = %+v, %v; want the explicitly configured app registration", creds, err)
	}
}

// recorded is one request a stand-in endpoint saw, read whole before it answers.
type recorded struct {
	method, path, contentType, authorization string
	form                                     url.Values
	body                                     string
}

func record(t *testing.T, r *http.Request) recorded {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("read request body: %v", err)
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		t.Fatalf("request body is not a form: %v", err)
	}
	return recorded{
		method: r.Method, path: r.URL.Path,
		contentType: r.Header.Get("Content-Type"), authorization: r.Header.Get("Authorization"),
		form: form, body: string(body),
	}
}

// A code is redeemed by one form POST to the tenant's v2.0 token endpoint,
// carrying the client, its secret where it has one, and the hosted scopes it
// was given — never a bearer, which it is there to buy.
func TestSignInPostsTheGrantAsAForm(t *testing.T) {
	var seen []recorded
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, record(t, r))
		_, _ = io.WriteString(w, `{"access_token":"a","refresh_token":"r","expires_in":3600}`)
	}))
	t.Cleanup(login.Close)

	creds := msgraph.Credentials{
		TenantID: "ten ant", ClientID: "client", ClientSecret: "sauce",
		Scopes: msgraph.HostedScopes, Tokens: &memoryTokens{},
	}
	client := msgraph.New(creds, msgraph.WithLoginURL(login.URL+"/"))
	if err := client.SignIn(context.Background(), "the-code", "the-verifier", "https://back"); err != nil {
		t.Fatalf("SignIn() error = %v", err)
	}

	if len(seen) != 1 {
		t.Fatalf("token endpoint saw %d requests, want 1", len(seen))
	}
	got := seen[0]
	if got.method != http.MethodPost || got.path != "/ten ant/oauth2/v2.0/token" {
		t.Errorf("request = %s %s, want POST /ten ant/oauth2/v2.0/token", got.method, got.path)
	}
	if got.contentType != "application/x-www-form-urlencoded" || got.authorization != "" {
		t.Errorf("Content-Type = %q, Authorization = %q; want a form and no bearer", got.contentType, got.authorization)
	}
	want := url.Values{
		"grant_type": {"authorization_code"}, "code": {"the-code"}, "redirect_uri": {"https://back"},
		"code_verifier": {"the-verifier"}, "client_id": {"client"}, "scope": {msgraph.HostedScopes},
		"client_secret": {"sauce"},
	}
	if got.form.Encode() != want.Encode() {
		t.Errorf("form = %s, want %s", got.form.Encode(), want.Encode())
	}
}

func TestTokenRedemptionRedirects(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		for _, appOnly := range []bool{false, true} {
			for _, offOrigin := range []bool{false, true} {
				name := http.StatusText(status)
				if appOnly {
					name += "/client_credentials"
				} else {
					name += "/refresh_token"
				}
				if offOrigin {
					name += "/off_origin"
				} else {
					name += "/same_origin"
				}
				t.Run(name, func(t *testing.T) {
					first := make(chan recorded, 1)
					redirected := make(chan recorded, 1)
					callbacks := make(chan struct{}, 1)
					target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						redirected <- record(t, r)
						_, _ = io.WriteString(w, `{"access_token":"access","refresh_token":"rotated","expires_in":3600}`)
					}))
					t.Cleanup(target.Close)
					login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.URL.Path == "/redirected" {
							redirected <- record(t, r)
							_, _ = io.WriteString(w, `{"access_token":"access","refresh_token":"rotated","expires_in":3600}`)
							return
						}
						first <- record(t, r)
						location := "/redirected"
						if offOrigin {
							location = target.URL + location
						}
						http.Redirect(w, r, location, status)
					}))
					t.Cleanup(login.Close)
					graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Header.Get("Authorization") != "Bearer access" {
							t.Error("Graph did not receive the redeemed access token")
						}
						_, _ = io.WriteString(w, `{}`)
					}))
					t.Cleanup(graph.Close)

					tokens := &memoryTokens{token: "fake-refresh"}
					creds := msgraph.Credentials{TenantID: "tenant", ClientID: "client", ClientSecret: "fake-secret", Tokens: tokens, AppOnly: appOnly}
					httpClient := &http.Client{CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
						callbacks <- struct{}{}
						return nil
					}}
					client := msgraph.New(creds, msgraph.WithLoginURL(login.URL), msgraph.WithHTTPClient(httpClient))
					var out any
					err := client.GetJSON(t.Context(), graph.URL, &out)
					initial := <-first
					grant := "refresh_token"
					if appOnly {
						grant = "client_credentials"
					}
					if initial.method != http.MethodPost || initial.form.Get("grant_type") != grant || initial.form.Get("client_secret") != "fake-secret" || (!appOnly && initial.form.Get("refresh_token") != "fake-refresh") {
						t.Fatalf("initial request = %+v, want credential-bearing %s POST", initial, grant)
					}
					if offOrigin {
						if err == nil || !strings.Contains(err.Error(), "left the token origin") {
							t.Errorf("GetJSON() error = %v, want token-origin refusal", err)
						}
						select {
						case got := <-redirected:
							t.Errorf("off-origin server received request: %+v", got)
						default:
						}
						if tokens.token != "fake-refresh" {
							t.Errorf("refresh token changed to %q on refusal", tokens.token)
						}
						return
					}
					if err != nil {
						t.Fatalf("GetJSON() error = %v, want successful same-origin redirect", err)
					}
					select {
					case got := <-redirected:
						if got.method != initial.method || got.body != initial.body {
							t.Errorf("redirected request = %+v, want original POST and form", got)
						}
					default:
						t.Error("same-origin redirect not followed")
					}
					select {
					case <-callbacks:
					default:
						t.Error("custom redirect policy was not consulted")
					}
					if tokens.token != "rotated" {
						t.Errorf("refresh token = %q, want rotated", tokens.token)
					}
				})
			}
		}
	}
}

func TestConcurrentTokenRedemptions(t *testing.T) {
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/redirected" {
			http.Redirect(w, r, "/redirected", http.StatusTemporaryRedirect)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"access","refresh_token":"refresh","expires_in":3600}`)
	}))
	t.Cleanup(login.Close)
	client := msgraph.New(msgraph.Credentials{TenantID: "tenant", ClientID: "client", ClientSecret: "fake-secret"}, msgraph.WithLoginURL(login.URL))
	const requests = 12
	results := make(chan error, requests)
	for range requests {
		go func() {
			results <- client.SignIn(t.Context(), "code", "verifier", "https://back")
		}()
	}
	for range requests {
		if err := <-results; err != nil {
			t.Errorf("concurrent SignIn() error = %v", err)
		}
	}
}

// A refusal other than invalid_grant is the endpoint's own *Error, its status
// and AADSTS words kept, and is not mistaken for a sign-out.
func TestARefusedGrantIsAGraphError(t *testing.T) {
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"invalid_client","error_description":"AADSTS7000215: bad secret"}`)
	}))
	t.Cleanup(login.Close)

	client := msgraph.New(testCredentials(), msgraph.WithLoginURL(login.URL))
	err := client.SignIn(context.Background(), "code", "verifier", "https://back")
	if status, ok := msgraph.Status(err); !ok || status != http.StatusBadRequest {
		t.Fatalf("SignIn() error = %v, want a *msgraph.Error with HTTP 400", err)
	}
	if errors.Is(err, msgraph.ErrSignedOut) || !strings.Contains(err.Error(), "AADSTS7000215") {
		t.Errorf("error = %q, want the endpoint's words and not ErrSignedOut", err)
	}
}

// Revocation is one bodiless POST to /me/revokeSignInSessions under the user's
// bearer, sent once whatever it answers: a retry is the user signed out twice.
func TestRevokeSignInSessionsPostsOnceUnderTheBearer(t *testing.T) {
	for _, tc := range []struct {
		status  int
		wantErr bool
	}{
		{http.StatusOK, false},
		{http.StatusNoContent, false},
		{http.StatusServiceUnavailable, true},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			var seen []recorded
			graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = append(seen, record(t, r))
				w.WriteHeader(tc.status)
			}))
			t.Cleanup(graph.Close)

			err := newClient(t, graph.URL, newLoginServer(t, 3600)).RevokeSignInSessions(context.Background())
			if len(seen) != 1 {
				t.Fatalf("Graph saw %d requests, want exactly 1", len(seen))
			}
			got := seen[0]
			if got.method != http.MethodPost || got.path != "/me/revokeSignInSessions" {
				t.Errorf("request = %s %s, want POST /me/revokeSignInSessions", got.method, got.path)
			}
			if got.authorization != "Bearer token-1" || got.body != "" {
				t.Errorf("Authorization = %q, body = %q; want the bearer and no body", got.authorization, got.body)
			}
			if !tc.wantErr {
				if err != nil {
					t.Errorf("RevokeSignInSessions() error = %v, want nil", err)
				}
				return
			}
			if status, ok := msgraph.Status(err); !ok || status != tc.status {
				t.Errorf("RevokeSignInSessions() error = %v, want a *msgraph.Error with HTTP %d", err, tc.status)
			}
		})
	}
}

// A transport failure names the operation and wraps the dial's own error,
// httpx.RedactErr having unwrapped the *url.Error that would quote the whole URL.
func TestRevokeSignInSessionsWrapsATransportFailure(t *testing.T) {
	graph := httptest.NewServer(http.NotFoundHandler())
	graphURL := graph.URL
	graph.Close()

	err := newClient(t, graphURL, newLoginServer(t, 3600)).RevokeSignInSessions(context.Background())
	var dial *net.OpError
	if !errors.As(err, &dial) || !strings.HasPrefix(err.Error(), "msgraph: revoke sign-in sessions: ") {
		t.Errorf("RevokeSignInSessions() error = %v, want the wrapped dial error naming the revocation", err)
	}
}

// failingTokens holds a refresh token but cannot keep the rotated one.
type failingTokens struct{}

func (failingTokens) Read(context.Context) (string, bool, error) { return "held", true, nil }
func (failingTokens) Write(context.Context, string) error        { return errors.New("disk full") }

// A token response that cannot be used is refused in words naming why, and a
// rotated refresh token that cannot be kept fails the redemption rather than
// leaving the next one to spend a token already spent.
func TestAnUnusableTokenResponseIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		tokens     msgraph.TokenStore
		want       string
	}{
		{"undecodable", `not json`, &memoryTokens{token: "held"}, "msgraph: decode token response: "},
		{"no access token", `{"refresh_token":"r","expires_in":3600}`, &memoryTokens{token: "held"}, "msgraph: token response carried no access_token"},
		{"refresh token not kept", `{"access_token":"a","refresh_token":"r","expires_in":3600}`, failingTokens{}, "msgraph: keep the refresh token: disk full"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(login.Close)

			client := msgraph.New(msgraph.Credentials{TenantID: "tenant", ClientID: "client", Tokens: tc.tokens},
				msgraph.WithLoginURL(login.URL))
			err := client.GetJSON(t.Context(), "https://graph.invalid/me", new(struct{}))
			if err == nil || !strings.HasPrefix(err.Error(), tc.want) {
				t.Fatalf("GetJSON() error = %v, want it to start %q", err, tc.want)
			}
		})
	}
}

// A token response without expires_in is the shortest token Entra issues, ten
// minutes, never one cached forever.
func TestAMissingExpiryIsTenMinutes(t *testing.T) {
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(graph.Close)
	issued := 0
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		issued++
		_, _ = io.WriteString(w, `{"access_token":"a"}`)
	}))
	t.Cleanup(login.Close)

	now := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	client := msgraph.New(testCredentials(), msgraph.WithBaseURL(graph.URL), msgraph.WithLoginURL(login.URL),
		msgraph.WithClock(func() time.Time { return now }))
	for _, at := range []time.Duration{0, 7 * time.Minute, 9 * time.Minute} {
		now = time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC).Add(at)
		if err := client.GetJSON(t.Context(), graph.URL+"/me", new(struct{})); err != nil {
			t.Fatalf("GetJSON() at +%v error = %v", at, err)
		}
	}
	// Reused at +7m, inside ten minutes less the early refresh; renewed at +9m.
	if issued != 2 {
		t.Errorf("token endpoint called %d times, want 2", issued)
	}
}
