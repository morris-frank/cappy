package msgraph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// Environment variable names, most specific first. The AZURE_* fallbacks are
// the names the Python tools cappy replaces already use.
var (
	tenantNames = []string{"CAPPY_MSGRAPH_TENANT_ID", "AZURE_TENANT_ID"}
	clientNames = []string{"CAPPY_MSGRAPH_CLIENT_ID", "AZURE_CLIENT_ID"}
)

// Scopes is what the signed-in user delegates. Every read is the user's own:
// their calendar, the meetings on it, those meetings' transcripts and
// recordings, and their drive. App-only capture uses Graph's .default instead.
const Scopes = "offline_access User.Read Calendars.Read OnlineMeetings.Read " +
	"OnlineMeetingTranscript.Read.All OnlineMeetingRecording.Read.All Files.Read"

// HostedScopes is what a user delegates to the hosted confidential client when
// they opt in to Teams capture: no drive, and no application permission in
// this delegated sign-in, ever. The manual backfill's application permissions
// belong to its own registration (ResolveAppCredentials), never to this one.
// OnlineMeetings.ReadWrite is the hosted registration's, as the opt-in task
// named it.
const HostedScopes = "offline_access User.Read Calendars.Read OnlineMeetings.ReadWrite " +
	"OnlineMeetingTranscript.Read.All OnlineMeetingRecording.Read.All"

// TokenStore keeps the refresh token, one value replaced whole: Entra rotates
// it on every use, and the rotated one is the only one still good.
type TokenStore interface {
	// Read answers found false, and no error, where nobody has signed in.
	Read(ctx context.Context) (token string, found bool, err error)
	Write(ctx context.Context, token string) error
}

// Credentials name the client and where its refresh token is kept. A
// ClientSecret makes it a confidential client; AppOnly selects client
// credentials rather than a user's refresh token. Empty Scopes means Scopes.
type Credentials struct {
	TenantID     string
	ClientID     string
	ClientSecret secrets.Value
	Scopes       string
	Tokens       TokenStore
	AppOnly      bool
}

// ResolveCredentials reads the tenant and client from the environment or a
// .env file; where their refresh token is kept is the caller's to set. A
// missing value wraps secrets.ErrNotFound, which the CLI maps to exit 4.
func ResolveCredentials() (Credentials, error) {
	tenant, err := secrets.Resolve(tenantNames...)
	if err != nil {
		return Credentials{}, err
	}
	client, err := secrets.Resolve(clientNames...)
	if err != nil {
		return Credentials{}, err
	}
	return Credentials{TenantID: tenant, ClientID: client}, nil
}

// ResolveAppCredentials keeps the app-only registration separate from delegated
// sign-in. Its secret comes from the environment alone — the hosted job mounts
// it from Secret Manager — never a Keychain.
func ResolveAppCredentials() (Credentials, error) {
	tenant, err := secrets.Resolve(tenantNames...)
	if err != nil {
		return Credentials{}, err
	}
	client, err := secrets.Resolve("CAPPY_MSGRAPH_APP_CLIENT_ID")
	if err != nil {
		return Credentials{}, err
	}
	secret, err := secrets.Resolve("CAPPY_MSGRAPH_APP_CLIENT_SECRET")
	if err != nil {
		return Credentials{}, err
	}
	return Credentials{TenantID: tenant, ClientID: client, ClientSecret: secrets.Value(secret), AppOnly: true}, nil
}

// ErrSignedOut is no usable refresh token: none kept, or one Entra no longer
// honours. It wraps secrets.ErrNotFound, so it is exit 4 — signing in again,
// at serve's /teams, is the reader's to do.
var ErrSignedOut = fmt.Errorf("msgraph: not signed in to Graph; sign in again at serve's /teams: %w", secrets.ErrNotFound)

// tokenCache holds one access token and reuses it until shortly before it
// expires. Graph tokens last an hour; fetching a new one per request would add
// a round trip per call against an endpoint that rate-limits aggressively.
type tokenCache struct {
	mu     sync.Mutex
	token  string
	expiry time.Time
}

// tokenResponse is the successful half of the OAuth2 token response. The
// failure half is deliberately not modelled: its error_description carries an
// AADSTS code that is worth showing verbatim, which errorFromBody already does
// for every other endpoint.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

// earlyRefresh is how long before stated expiry a cached token is abandoned. It
// covers the clock skew between this machine and Entra plus the flight time of
// the request the token is about to authenticate.
const earlyRefresh = 2 * time.Minute

// token returns a cached token, else redeems the kept refresh token for one.
//
// The lock is held across the network call on purpose. Concurrent fetches
// would otherwise each see an empty cache and each redeem the refresh token,
// which is the exact burst Entra throttles — and, the token rotating on every
// use, all but one would spend a token already spent. Serializing the
// acquisition costs one round trip once an hour.
func (c *Client) token(ctx context.Context) (string, error) {
	c.tokens.mu.Lock()
	defer c.tokens.mu.Unlock()

	if c.tokens.token != "" && c.now().Before(c.tokens.expiry.Add(-earlyRefresh)) {
		return c.tokens.token, nil
	}

	form := url.Values{"grant_type": {"client_credentials"}}
	if !c.creds.AppOnly {
		var held string
		found := false
		if c.creds.Tokens != nil {
			var err error
			if held, found, err = c.creds.Tokens.Read(ctx); err != nil {
				return "", fmt.Errorf("msgraph: read the refresh token: %w", err)
			}
		}
		if !found {
			return "", ErrSignedOut
		}
		form = url.Values{"grant_type": {"refresh_token"}, "refresh_token": {held}}
	}
	decoded, err := c.redeem(ctx, form)
	if err != nil {
		return "", err
	}

	c.tokens.token = decoded.AccessToken
	// Round(0) strips the monotonic reading, which is what makes this deadline
	// comparable to the one Entra actually enforces. Go compares two
	// monotonic-bearing times by their monotonic reading, and on Darwin that
	// clock stops while the machine is asleep: a laptop that suspends for three
	// hours mid-refresh wakes believing minutes passed, and every fetch after
	// that presents a token Entra expired long ago. Entra states a wall-clock
	// lifetime; it is aged against a wall clock.
	c.tokens.expiry = c.now().Add(time.Duration(decoded.ExpiresIn) * time.Second).Round(0)
	return decoded.AccessToken, nil
}

// AuthorizeURL is where the browser signs in: the authorization code flow
// with PKCE, its code coming back to redirect.
func (c *Client) AuthorizeURL(redirect, challenge, state string) string {
	return c.authority() + "/authorize?" + url.Values{
		"client_id":             {c.creds.ClientID},
		"response_type":         {"code"},
		"response_mode":         {"query"},
		"redirect_uri":          {redirect},
		"scope":                 {c.scopes()},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}.Encode()
}

// SignIn redeems the code the browser brought back, keeps the refresh token
// it buys and caches the access token beside it.
func (c *Client) SignIn(ctx context.Context, code, verifier, redirect string) error {
	decoded, err := c.redeem(ctx, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirect},
		"code_verifier": {verifier},
	})
	if err != nil {
		return err
	}
	if decoded.RefreshToken == "" {
		return fmt.Errorf("msgraph: Entra answered no refresh token; is offline_access granted?")
	}
	c.tokens.mu.Lock()
	defer c.tokens.mu.Unlock()
	c.tokens.token = decoded.AccessToken
	c.tokens.expiry = c.now().Add(time.Duration(decoded.ExpiresIn) * time.Second).Round(0)
	return nil
}

// RevokeSignInSessions asks Graph to invalidate every refresh token and
// session cookie the signed-in user holds, everywhere, not only cappy's. It
// is not retried: a POST sent twice is the user signed out twice.
func (c *Client) RevokeSignInSessions(ctx context.Context) error {
	token, err := c.token(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, c.jsonTimeout)
	defer cancel()
	endpoint := c.baseURL + "/me/revokeSignInSessions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return fmt.Errorf("msgraph: build revocation: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("msgraph: revoke sign-in sessions: %w", httpx.RedactErr(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		return errorFromBody(resp.StatusCode, endpoint, body)
	}
	return nil
}

func (c *Client) scopes() string {
	if c.creds.AppOnly {
		return "https://graph.microsoft.com/.default"
	}
	if c.creds.Scopes != "" {
		return c.creds.Scopes
	}
	return Scopes
}

func (c *Client) authority() string {
	return strings.TrimSuffix(c.loginURL, "/") + "/" + url.PathEscape(c.creds.TenantID) + "/oauth2/v2.0"
}

// redeem posts one grant and keeps the refresh token Entra rotates, so each
// is spent once. invalid_grant — expired, revoked or already spent — is
// ErrSignedOut.
func (c *Client) redeem(ctx context.Context, form url.Values) (tokenResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, c.jsonTimeout)
	defer cancel()

	c.fillGrant(form)
	endpoint := c.authority() + "/token"
	req, err := grantRequest(ctx, endpoint, form)
	if err != nil {
		return tokenResponse{}, err
	}
	body, err := c.postGrant(req, endpoint)
	if err != nil {
		return tokenResponse{}, err
	}
	decoded, err := decodeGrant(body)
	if err != nil {
		return tokenResponse{}, err
	}
	if err := c.keepRefreshToken(ctx, decoded.RefreshToken); err != nil {
		return tokenResponse{}, err
	}
	if decoded.ExpiresIn <= 0 {
		// Entra always states expires_in. A response without one is treated as
		// the shortest token Entra issues rather than as a permanent token,
		// because caching an unbounded token is the failure that outlasts the
		// deploy that caused it.
		decoded.ExpiresIn = int((10 * time.Minute).Seconds())
	}
	return decoded, nil
}

// fillGrant names the client, its scopes and, for a confidential client, its
// secret on a grant.
func (c *Client) fillGrant(form url.Values) {
	form.Set("client_id", c.creds.ClientID)
	form.Set("scope", c.scopes())
	if c.creds.ClientSecret != "" {
		form.Set("client_secret", string(c.creds.ClientSecret))
	}
}

func grantRequest(ctx context.Context, endpoint string, form url.Values) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("msgraph: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return req, nil
}

// postGrant sends a grant and answers the body of Entra's 200. Any other
// status is the endpoint's *Error, or ErrSignedOut where it is invalid_grant.
func (c *Client) postGrant(req *http.Request, endpoint string) ([]byte, error) {
	resp, err := c.sameOriginClient(req.URL).Do(req)
	if err != nil {
		// The URL is not included: the request body holds the refresh token,
		// and must never reach a message a transport error could quote back.
		return nil, fmt.Errorf("msgraph: acquire token: %w", httpx.RedactErr(err))
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if err != nil {
		return nil, fmt.Errorf("msgraph: read token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		graphErr := errorFromBody(resp.StatusCode, endpoint, body)
		var refused *Error
		if errors.As(graphErr, &refused) && refused.Code == "invalid_grant" {
			return nil, fmt.Errorf("%w (%s)", ErrSignedOut, refused.Message)
		}
		return nil, graphErr
	}
	return body, nil
}

// sameOriginClient is c.httpClient refusing any redirect away from origin:
// unlike a bearer header, a 307 or 308 replays the grant's credential-bearing
// body. Origin is checked before and after the client's own policy, which may
// rewrite the next request.
func (c *Client) sameOriginClient(origin *url.URL) *http.Client {
	client := *c.httpClient
	checkRedirect := client.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if !sameOrigin(next.URL, origin) {
			return errors.New("msgraph: token redirect left the token origin")
		}
		if err := checkRedirect(next, via); err != nil {
			return err
		}
		if !sameOrigin(next.URL, origin) {
			return errors.New("msgraph: token redirect left the token origin")
		}
		return nil
	}
	return &client
}

func decodeGrant(body []byte) (tokenResponse, error) {
	var decoded tokenResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return tokenResponse{}, fmt.Errorf("msgraph: decode token response: %w", err)
	}
	if decoded.AccessToken == "" {
		return tokenResponse{}, fmt.Errorf("msgraph: token response carried no access_token")
	}
	return decoded, nil
}

// keepRefreshToken replaces the kept refresh token with the one Entra rotated
// in, where it rotated one and there is a store to keep it.
func (c *Client) keepRefreshToken(ctx context.Context, rotated string) error {
	if rotated == "" || c.creds.Tokens == nil {
		return nil
	}
	if err := c.creds.Tokens.Write(ctx, rotated); err != nil {
		return fmt.Errorf("msgraph: keep the refresh token: %w", err)
	}
	return nil
}
