package msgraph_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// memoryTokens is a TokenStore holding one refresh token in memory.
type memoryTokens struct{ token string }

func (m *memoryTokens) Read(context.Context) (string, bool, error) {
	return m.token, m.token != "", nil
}
func (m *memoryTokens) Write(_ context.Context, token string) error { m.token = token; return nil }

func testCredentials() msgraph.Credentials {
	return msgraph.Credentials{TenantID: "tenant", ClientID: "client", Tokens: &memoryTokens{token: "shh-refresh"}}
}

// loginServer is a stand-in for Entra's token endpoint. It counts issuances so
// a test can prove the token cache is doing its job.
type loginServer struct {
	*httptest.Server
	issued int
}

func newLoginServer(t *testing.T, expiresIn int) *loginServer {
	t.Helper()

	login := &loginServer{}
	login.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login.issued++
		if err := r.ParseForm(); err != nil {
			t.Errorf("token request body did not parse: %v", err)
		}
		if got := r.PostForm.Get("grant_type"); got != "refresh_token" {
			t.Errorf("grant_type = %q, want refresh_token", got)
		}
		if got := r.PostForm.Get("scope"); got != msgraph.Scopes {
			t.Errorf("scope = %q, want the delegated scopes", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":"token-%d","expires_in":%d}`, login.issued, expiresIn)
	}))
	t.Cleanup(login.Close)
	return login
}

func newClient(t *testing.T, graphURL string, login *loginServer, opts ...msgraph.Option) *msgraph.Client {
	t.Helper()

	base := []msgraph.Option{msgraph.WithBaseURL(graphURL), msgraph.WithLoginURL(login.URL)}
	return msgraph.New(testCredentials(), append(base, opts...)...)
}

func TestGetJSONAuthenticates(t *testing.T) {
	var authorization string
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		_, _ = fmt.Fprint(w, `{"displayName":"Acme GmbH"}`)
	}))
	defer graph.Close()

	var out struct {
		DisplayName string `json:"displayName"`
	}
	if err := newClient(t, graph.URL, newLoginServer(t, 3600)).GetJSON(t.Context(), graph.URL+"/organization", &out); err != nil {
		t.Fatalf("GetJSON() error = %v, want nil", err)
	}

	if out.DisplayName != "Acme GmbH" {
		t.Errorf("decoded displayName = %q, want the body's value", out.DisplayName)
	}
	if authorization != "Bearer token-1" {
		t.Errorf("Authorization = %q, want the acquired bearer token", authorization)
	}
}

// A 40-organizer sweep issues hundreds of requests. One token covers them all;
// re-acquiring per request is the burst Entra throttles.
func TestTokenIsCachedAcrossRequests(t *testing.T) {
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"value":[]}`)
	}))
	defer graph.Close()

	login := newLoginServer(t, 3600)
	client := newClient(t, graph.URL, login)

	for range 3 {
		if _, err := client.GetPaged(t.Context(), graph.URL+"/users"); err != nil {
			t.Fatalf("GetPaged() error = %v, want nil", err)
		}
	}

	if login.issued != 1 {
		t.Errorf("token endpoint called %d times, want 1", login.issued)
	}
}

func TestTokenIsReacquiredBeforeExpiry(t *testing.T) {
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"value":[]}`)
	}))
	defer graph.Close()

	// A token that Entra says lasts five minutes is abandoned after three: the
	// two-minute early refresh covers clock skew plus the flight time of the
	// request the token is about to authenticate.
	now := time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC)
	login := newLoginServer(t, int((5 * time.Minute).Seconds()))
	client := newClient(t, graph.URL, login, msgraph.WithClock(func() time.Time { return now }))

	if _, err := client.GetPaged(t.Context(), graph.URL+"/users"); err != nil {
		t.Fatalf("GetPaged() error = %v, want nil", err)
	}
	now = now.Add(3 * time.Minute)
	if _, err := client.GetPaged(t.Context(), graph.URL+"/users"); err != nil {
		t.Fatalf("GetPaged() error = %v, want nil", err)
	}

	if login.issued != 2 {
		t.Errorf("token endpoint called %d times, want 2 — the near-expiry token was reused", login.issued)
	}
}

func TestGetPagedFollowsNextLink(t *testing.T) {
	var graph *httptest.Server
	graph = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			_, _ = fmt.Fprint(w, `{"value":[{"id":"c"}]}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"value":[{"id":"a"},{"id":"b"}],"@odata.nextLink":%q}`, graph.URL+"/users?page=2")
	}))
	defer graph.Close()

	items, err := newClient(t, graph.URL, newLoginServer(t, 3600)).GetPaged(t.Context(), graph.URL+"/users")
	if err != nil {
		t.Fatalf("GetPaged() error = %v, want nil", err)
	}

	var ids []string
	for _, item := range items {
		var record struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(item, &record); err != nil {
			t.Fatalf("unmarshal item: %v", err)
		}
		ids = append(ids, record.ID)
	}
	if strings.Join(ids, ",") != "a,b,c" {
		t.Errorf("GetPaged() ids = %v, want every page in order", ids)
	}
}

// A nextLink is a URL chosen by the response. Following one off-host would send
// a tenant-scoped bearer token wherever the body asked.
func TestGetPagedRefusesAnOffHostNextLink(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("the off-host nextLink was followed")
	}))
	defer elsewhere.Close()

	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"value":[],"@odata.nextLink":%q}`, elsewhere.URL+"/steal")
	}))
	defer graph.Close()

	_, err := newClient(t, graph.URL, newLoginServer(t, 3600)).GetPaged(t.Context(), graph.URL+"/users")
	if err == nil || !strings.Contains(err.Error(), "left the Graph host") {
		t.Errorf("GetPaged() error = %v, want a refusal to leave the Graph host", err)
	}
}

// The same host over plaintext http is a different origin, and following one
// would put the bearer token on the wire in the clear.
func TestGetPagedRefusesANextLinkThatDowngradesToHTTP(t *testing.T) {
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"value":[],"@odata.nextLink":"https://%s/steal"}`, r.Host)
	}))
	defer graph.Close()

	_, err := newClient(t, graph.URL, newLoginServer(t, 3600)).GetPaged(t.Context(), graph.URL+"/users")
	if err == nil || !strings.Contains(err.Error(), "left the Graph host") {
		t.Errorf("GetPaged() error = %v, want a refusal to change scheme", err)
	}
}

func TestGetContentRefusesAnOffHostURL(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("content request left the Graph host")
	}))
	defer elsewhere.Close()
	graph := httptest.NewServer(http.NotFoundHandler())
	defer graph.Close()

	body, err := newClient(t, graph.URL, newLoginServer(t, 3600)).GetContent(t.Context(), elsewhere.URL+"/content", "")
	if err == nil {
		_ = body.Close()
		t.Error("GetContent() accepted an off-host URL")
	}
}

// A redirect that keeps the host but drops to http would hand the token over in
// plaintext. Two httptest servers cannot reproduce it — they never share a host
// and a port — so the hop is played out through a stub transport.
func TestGetContentDropsTheBearerTokenOnASchemeDowngrade(t *testing.T) {
	stub := &downgradeTransport{}
	client := msgraph.New(testCredentials(), msgraph.WithHTTPClient(&http.Client{Transport: stub}))

	body, err := client.GetContent(t.Context(), msgraph.BaseURL+"/content", "text/vtt")
	if err != nil {
		t.Fatalf("GetContent() error = %v, want nil", err)
	}
	defer func() { _ = body.Close() }()
	if _, err := io.ReadAll(body); err != nil {
		t.Fatalf("read content: %v", err)
	}

	if !stub.sawPlaintext {
		t.Fatal("the downgraded redirect was not followed")
	}
	if stub.plaintextAuth != "" {
		t.Errorf("the plaintext hop received Authorization = %q, want it dropped", stub.plaintextAuth)
	}
}

// downgradeTransport answers the token call, redirects the first Graph request
// to the same host over http, and records what the plaintext hop was sent.
type downgradeTransport struct {
	sawPlaintext  bool
	plaintextAuth string
}

func (t *downgradeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}
	switch {
	case req.URL.Host == "login.microsoftonline.com":
		resp.Body = io.NopCloser(strings.NewReader(`{"access_token":"token","expires_in":3600}`))
	case req.URL.Scheme == "https":
		resp.StatusCode = http.StatusFound
		resp.Header.Set("Location", "http://graph.microsoft.com/v1.0/blob")
	default:
		t.sawPlaintext = true
		t.plaintextAuth = req.Header.Get("Authorization")
		resp.Body = io.NopCloser(strings.NewReader("WEBVTT"))
	}
	return resp, nil
}

// Graph answers a content request with a 302 to storage on another host. The
// bearer token must not follow it: storage would reject it anyway, and the
// redirect target is a URL Graph chose, so sending a tenant-scoped credential
// there is a leak in every case where it is not merely useless.
func TestGetContentDropsTheBearerTokenAcrossHosts(t *testing.T) {
	var storageAuth string
	var storageSaw bool
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		storageSaw = true
		storageAuth = r.Header.Get("Authorization")
		_, _ = fmt.Fprint(w, "WEBVTT\r\n\r\n")
	}))
	defer storage.Close()

	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, storage.URL+"/blob?sig=pre-authenticated", http.StatusFound)
	}))
	defer graph.Close()

	body, err := newClient(t, graph.URL, newLoginServer(t, 3600)).
		GetContent(t.Context(), graph.URL+"/content", "text/vtt")
	if err != nil {
		t.Fatalf("GetContent() error = %v, want nil", err)
	}
	defer func() { _ = body.Close() }()

	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read content: %v", err)
	}

	if !storageSaw {
		t.Fatal("the redirect to storage was not followed")
	}
	if storageAuth != "" {
		t.Errorf("storage received Authorization = %q, want it dropped on the cross-host hop", storageAuth)
	}
	if string(data) != "WEBVTT\r\n\r\n" {
		t.Errorf("GetContent() = %q, want the redirect target's bytes", data)
	}
}

func TestGetContentSendsAccept(t *testing.T) {
	var accept string
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accept = r.Header.Get("Accept")
		_, _ = fmt.Fprint(w, "WEBVTT")
	}))
	defer graph.Close()

	body, err := newClient(t, graph.URL, newLoginServer(t, 3600)).
		GetContent(t.Context(), graph.URL+"/content", "text/vtt")
	if err != nil {
		t.Fatalf("GetContent() error = %v, want nil", err)
	}
	_ = body.Close()

	if accept != "text/vtt" {
		t.Errorf("Accept = %q, want text/vtt — Graph returns JSON without it", accept)
	}
}

func TestErrorCarriesStatusAndGraphDetail(t *testing.T) {
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `{"error":{"code":"Forbidden","message":"Application is not authorized to perform this operation."}}`)
	}))
	defer graph.Close()

	err := newClient(t, graph.URL, newLoginServer(t, 3600)).
		GetJSON(t.Context(), graph.URL+"/users/x/onlineMeetings", new(struct{}))

	status, ok := msgraph.Status(err)
	if !ok || status != http.StatusForbidden {
		t.Fatalf("Status(%v) = %d, %v; want 403, true", err, status, ok)
	}
	if !strings.Contains(err.Error(), "Forbidden") ||
		!strings.Contains(err.Error(), "not authorized") {
		t.Errorf("error = %q, want it to carry Graph's own code and message", err)
	}
}

// The pre-authenticated storage URL carries its credential in the query string.
// An error that quotes the URL whole publishes that credential into the
// terminal, the run log, and whatever collects them.
func TestErrorRedactsTheQueryString(t *testing.T) {
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"error":{"code":"NotFound","message":"Not found."}}`)
	}))
	defer graph.Close()

	_, err := newClient(t, graph.URL, newLoginServer(t, 3600)).
		GetContent(t.Context(), graph.URL+"/content?sig=super-secret-signature&sv=2024", "")

	if err == nil {
		t.Fatal("GetContent() error = nil, want a 404")
	}
	if strings.Contains(err.Error(), "super-secret-signature") {
		t.Errorf("error = %q, want the credential-bearing query redacted", err)
	}
	if !strings.Contains(err.Error(), "/content") {
		t.Errorf("error = %q, want the path retained so the failure is diagnosable", err)
	}
}

// A transport failure stringifies through *url.Error, which quotes the full URL
// — reintroducing one wrap out exactly what httpx.RedactURL removed.
func TestTransportErrorRedactsTheQueryString(t *testing.T) {
	graph := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {}))
	graph.Close() // Closed: the connection is refused.

	_, err := newClient(t, graph.URL, newLoginServer(t, 3600)).
		GetContent(t.Context(), graph.URL+"/content?sig=super-secret-signature", "")

	if err == nil {
		t.Fatal("GetContent() error = nil, want a transport failure")
	}
	if strings.Contains(err.Error(), "super-secret-signature") {
		t.Errorf("error = %q, want the credential-bearing query redacted", err)
	}
}

// The refresh token is in the token request's body. Nothing that goes wrong
// there may quote it back.
func TestTokenFailureDoesNotLeakTheRefreshToken(t *testing.T) {
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"error":"invalid_client","error_description":"AADSTS7000218: The request body must contain client_assertion."}`)
	}))
	defer login.Close()

	client := msgraph.New(testCredentials(),
		msgraph.WithBaseURL("https://graph.invalid"), msgraph.WithLoginURL(login.URL))

	err := client.GetJSON(t.Context(), "https://graph.invalid/organization", new(struct{}))
	if err == nil {
		t.Fatal("GetJSON() error = nil, want the token acquisition to fail")
	}
	if strings.Contains(err.Error(), "shh-refresh") {
		t.Errorf("error = %q, want no refresh token in it", err)
	}
	if !strings.Contains(err.Error(), "AADSTS7000218") {
		t.Errorf("error = %q, want Entra's AADSTS code, which is what names the actual fix", err)
	}
}

func TestJSONTimeoutBoundsAHangingCall(t *testing.T) {
	graph := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer graph.Close()

	client := newClient(t, graph.URL, newLoginServer(t, 3600), msgraph.WithJSONTimeout(50*time.Millisecond))

	start := time.Now()
	err := client.GetJSON(t.Context(), graph.URL+"/users", new(struct{}))
	if err == nil {
		t.Fatal("GetJSON() error = nil, want the deadline to fire")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("GetJSON() took %v, want it bounded by the JSON timeout", elapsed)
	}
}

func TestContextCancellationPropagates(t *testing.T) {
	graph := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer graph.Close()

	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	_, err := newClient(t, graph.URL, newLoginServer(t, 3600)).GetContent(ctx, graph.URL+"/content", "")
	if err == nil {
		t.Fatal("GetContent() error = nil, want the cancellation")
	}
}

// A collection read is one call per page and not one per collection: a sweep
// that took four minutes over eleven organizers is a different problem
// depending on whether that was eleven round trips or four hundred.
func TestEveryPageIsOneObservedCall(t *testing.T) {
	var graph *httptest.Server
	graph = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			_, _ = fmt.Fprint(w, `{"value":[{"id":"c"}]}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"value":[{"id":"a"}],"@odata.nextLink":%q}`, graph.URL+"/users?page=2")
	}))
	defer graph.Close()

	var calls int
	client := newClient(t, graph.URL, newLoginServer(t, 3600),
		msgraph.WithCallObserver(func() { calls++ }))

	if _, err := client.GetPaged(t.Context(), graph.URL+"/users"); err != nil {
		t.Fatalf("GetPaged() error = %v, want nil", err)
	}
	if calls != 2 {
		t.Errorf("observed %d calls, want 2: one per page", calls)
	}
}

// Bytes are not a list. A recording is one call and several hundred megabytes,
// and counting it beside the metadata reads would make the count useless for
// the thing it exists to separate.
func TestAContentDownloadIsNotAnObservedCall(t *testing.T) {
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "WEBVTT")
	}))
	defer graph.Close()

	var calls int
	client := newClient(t, graph.URL, newLoginServer(t, 3600),
		msgraph.WithCallObserver(func() { calls++ }))

	body, err := client.GetContent(t.Context(), graph.URL+"/content", "text/vtt")
	if err != nil {
		t.Fatalf("GetContent() error = %v, want nil", err)
	}
	_ = body.Close()

	if calls != 0 {
		t.Errorf("observed %d calls, want 0", calls)
	}
}

// A refresh token Entra no longer honours is the operator's to renew, so it
// is exit 4 naming the sign-in, not a failed call.
func TestARefusedRefreshTokenAsksForASignIn(t *testing.T) {
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprint(w, `{"error":"invalid_grant","error_description":"AADSTS700082: The refresh token has expired."}`)
	}))
	defer login.Close()

	client := msgraph.New(testCredentials(), msgraph.WithLoginURL(login.URL))
	err := client.GetJSON(t.Context(), "https://graph.invalid/me", new(struct{}))
	if !errors.Is(err, secrets.ErrNotFound) || !strings.Contains(err.Error(), "/teams") {
		t.Errorf("GetJSON() error = %v, want a not-signed-in exit 4 naming the login", err)
	}
}

// Entra rotates the refresh token on every use; the rotated one is the only
// one still good, so it replaces the one spent.
func TestTheRotatedRefreshTokenIsKept(t *testing.T) {
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"access_token":"a","refresh_token":"rotated","expires_in":3600}`)
	}))
	defer login.Close()
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{}`)
	}))
	defer graph.Close()

	tokens := &memoryTokens{token: "spent"}
	client := msgraph.New(msgraph.Credentials{TenantID: "tenant", ClientID: "client", Tokens: tokens}, msgraph.WithLoginURL(login.URL))
	if err := client.GetJSON(t.Context(), graph.URL+"/me", new(struct{})); err != nil {
		t.Fatalf("GetJSON() error = %v", err)
	}
	if tokens.token != "rotated" {
		t.Errorf("kept refresh token = %q, want the rotated one", tokens.token)
	}
}

// The auto-record pass's client redeems for HostedScopes and PATCHes one
// body; a refusal is a status a caller can branch on.
func TestPatchJSONUnderHostedScopes(t *testing.T) {
	var scope string
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		scope = r.PostForm.Get("scope")
		_, _ = fmt.Fprint(w, `{"access_token":"token","expires_in":3600}`)
	}))
	defer login.Close()
	var method, body string
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		read, _ := io.ReadAll(r.Body)
		body = string(read)
		if r.URL.Path == "/refused" {
			http.Error(w, `{"error":{"code":"Forbidden"}}`, http.StatusForbidden)
		}
	}))
	defer graph.Close()

	creds := testCredentials()
	creds.Scopes = msgraph.HostedScopes
	client := msgraph.New(creds, msgraph.WithBaseURL(graph.URL), msgraph.WithLoginURL(login.URL))
	if err := client.PatchJSON(t.Context(), graph.URL+"/me/onlineMeetings/m", map[string]bool{"recordAutomatically": true}); err != nil {
		t.Fatalf("PatchJSON() error = %v, want nil", err)
	}
	if scope != msgraph.HostedScopes || method != http.MethodPatch || body != `{"recordAutomatically":true}` {
		t.Errorf("scope %q, %s %s; want HostedScopes and one PATCH of one field", scope, method, body)
	}
	if status, _ := msgraph.Status(client.PatchJSON(t.Context(), graph.URL+"/refused", map[string]bool{})); status != http.StatusForbidden {
		t.Errorf("a refused PATCH's status = %d, want 403", status)
	}
}
