package gcs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// tokenEndpoint exchanges a refresh token for an access token.
const tokenEndpoint = "https://oauth2.googleapis.com/token"

// ErrKeyFile is returned for a service-account key, which this deliberately
// will not load. See UserTokens.
var ErrKeyFile = errors.New("gcs: application default credentials are a service-account key")

// ErrLoginExpired is returned when the token endpoint refuses the refresh token
// on disk: invalid_grant for a revoked or expired login, invalid_rapt when a
// Workspace reauth policy has lapsed. It matches secrets.ErrNotFound, so every
// root exits 4 — the credential is unavailable, and cappy never got to try.
var ErrLoginExpired error = loginExpired{}

type loginExpired struct{}

func (loginExpired) Error() string {
	return "gcs: the application default login has expired (run gcloud auth application-default login)"
}

func (loginExpired) Is(target error) bool { return target == secrets.ErrNotFound }

// Remedy is the command cli.report prints in place of the error.
func (loginExpired) Remedy() string { return "gcloud auth application-default login" }

// UserTokens is the credential a workstation uses: the refresh token
// `gcloud auth application-default login` leaves on disk, exchanged for an
// access token and refreshed as it expires.
//
// MetadataTokens names the condition that would justify this — "a deployment
// target with no metadata server" — and a laptop is it. Capture belongs on a
// Google runtime where the metadata server answers; publication reads the same
// custody from a machine that holds the vault, and a one-off backfill pushes
// bytes that only exist locally. Neither can use a metadata server, and both run
// for longer than the hour a pasted `StaticTokens` survives.
//
// It still refuses a service-account key, which is the part worth keeping. The
// file this reads holds *a human's* refresh token, scoped to that person and
// revocable by them; a key file is a service identity in a file that has to be
// stored, rotated, and kept out of an image and a backup. Handing a workstation
// the second one is how a laptop ends up holding production's identity, so a
// key file is a clear error here rather than a fallback.
type UserTokens struct {
	path       string
	endpoint   string
	httpClient *http.Client

	mu     sync.Mutex
	token  string
	expiry time.Time
	now    func() time.Time
}

// UserOption configures a UserTokens.
type UserOption func(*UserTokens)

// NewUserTokens returns a token source backed by application default
// credentials. It reads no file until asked for a token, so constructing one on
// a machine that has none is not an error — running against a bucket is.
func NewUserTokens(opts ...UserOption) *UserTokens {
	u := &UserTokens{
		path:     defaultCredentialsPath(),
		endpoint: tokenEndpoint,
		// Google's token endpoint, not the local link: slower than the metadata
		// server and worth waiting for.
		httpClient: httpx.New(httpx.WithTimeout(30 * time.Second)),
		now:        time.Now,
	}
	for _, opt := range opts {
		opt(u)
	}
	return u
}

// defaultCredentialsPath is where gcloud writes the credential, and the
// environment variable that overrides it — the two places every Google client
// looks, so a cappy configured like everything else on the machine works.
func defaultCredentialsPath() string {
	if set := os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"); set != "" {
		return set
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "gcloud", "application_default_credentials.json")
}

// Token implements TokenSource, returning a cached token until shortly before
// it expires. The lock is held across the exchange for the same reason
// MetadataTokens holds its own.
func (u *UserTokens) Token(ctx context.Context) (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()

	if u.token != "" && u.now().Before(u.expiry.Add(-earlyRefresh)) {
		return u.token, nil
	}

	credential, err := u.read()
	if err != nil {
		return "", err
	}

	token, expiresIn, err := u.exchange(ctx, credential)
	if err != nil {
		return "", err
	}

	u.token = token
	u.expiry = u.now().Add(time.Duration(expiresIn) * time.Second)
	return token, nil
}

type userCredential struct {
	Type         string `json:"type"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RefreshToken string `json:"refresh_token"`
}

func (u *UserTokens) read() (userCredential, error) {
	if u.path == "" {
		return userCredential{}, errors.New("gcs: no application default credentials path")
	}

	data, err := os.ReadFile(u.path)
	if err != nil {
		// Named rather than wrapped bare, because the fix is one command and the
		// error is the only place a person will look for it.
		return userCredential{}, fmt.Errorf(
			"gcs: read %s: %w (run: gcloud auth application-default login)", u.path, err)
	}

	var credential userCredential
	if err := json.Unmarshal(data, &credential); err != nil {
		return userCredential{}, fmt.Errorf("gcs: decode %s: %w", u.path, err)
	}

	if credential.Type == "service_account" {
		return userCredential{}, fmt.Errorf("%s: %w", u.path, ErrKeyFile)
	}
	if credential.RefreshToken == "" || credential.ClientID == "" || credential.ClientSecret == "" {
		return userCredential{}, fmt.Errorf(
			"gcs: %s carries no user credential (type %q)", u.path, credential.Type)
	}
	return credential, nil
}

func (u *UserTokens) exchange(ctx context.Context, credential userCredential) (string, int, error) {
	form := url.Values{
		"client_id":     {credential.ClientID},
		"client_secret": {credential.ClientSecret},
		"refresh_token": {credential.RefreshToken},
		"grant_type":    {"refresh_token"},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, fmt.Errorf("gcs: build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := u.httpClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("gcs: reach the token endpoint: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if err != nil {
		return "", 0, fmt.Errorf("gcs: read the token endpoint's answer: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		// The body carries Google's own reason, quoted rather than reduced to a
		// status code; a refused login also names its one-command fix.
		if refusedLogin(body) {
			return "", 0, fmt.Errorf("%w: token endpoint refused (%d): %s",
				ErrLoginExpired, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		return "", 0, fmt.Errorf("gcs: token endpoint refused (%d): %s",
			resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var decoded struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return "", 0, fmt.Errorf("gcs: decode the token endpoint's answer: %w", err)
	}
	if decoded.AccessToken == "" {
		return "", 0, errors.New("gcs: the token endpoint returned no access_token")
	}
	if decoded.ExpiresIn <= 0 {
		decoded.ExpiresIn = int((10 * time.Minute).Seconds())
	}
	return decoded.AccessToken, decoded.ExpiresIn, nil
}

// refusedLogin reports whether the token endpoint's refusal is Google saying
// the refresh token itself is no longer good.
func refusedLogin(body []byte) bool {
	var refusal struct {
		Error   string `json:"error"`
		Subtype string `json:"error_subtype"`
	}
	if json.Unmarshal(body, &refusal) != nil {
		return false
	}
	return refusal.Error == "invalid_grant" || refusal.Error == "invalid_rapt" || refusal.Subtype == "invalid_rapt"
}
