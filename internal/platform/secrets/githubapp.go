package secrets

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/httpx"
)

// GitHubApp mints a GitHub App's installation tokens: a JWT the app's key
// signs (RS256, the client ID as iss, which GitHub accepts in place of the app
// ID) exchanged for a token that lives one hour. A token is reused, by every
// process reading Cache, until five minutes before it expires, so a git or gh
// call each asking for one mints a few an hour, not one apiece.
type GitHubApp struct {
	ClientID     string
	Installation string
	// Key is the app's private key, PEM, PKCS#1 as GitHub issues it or PKCS#8.
	Key []byte
	// Cache is an owner-only file holding the last token; "" keeps none.
	Cache string
	// API is GitHub's REST root; "" is api.github.com.
	API    string
	Client *http.Client
	Now    func() time.Time
}

// githubAppMargin is how long before its expiry a cached token is replaced,
// so a push starting on it does not outlive it.
const githubAppMargin = 5 * time.Minute

type githubAppToken struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Token is a token with at least five minutes left.
func (a GitHubApp) Token(ctx context.Context) (string, error) {
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	if a.Cache != "" {
		var held githubAppToken
		if raw, err := os.ReadFile(a.Cache); err == nil && json.Unmarshal(raw, &held) == nil &&
			held.Token != "" && now().Add(githubAppMargin).Before(held.ExpiresAt) {
			return held.Token, nil
		}
	}
	minted, err := a.mint(ctx, now())
	if err != nil {
		return "", err
	}
	if a.Cache != "" {
		raw, _ := json.Marshal(minted)
		// Unwritten is a token minted again next time, never a failure.
		_ = atomicfile.Replace(a.Cache, raw, 0o600)
	}
	return minted.Token, nil
}

func (a GitHubApp) mint(ctx context.Context, now time.Time) (githubAppToken, error) {
	jwt, err := a.jwt(now)
	if err != nil {
		return githubAppToken{}, err
	}
	api, client := a.API, a.Client
	if api == "" {
		api = "https://api.github.com"
	}
	if client == nil {
		client = httpx.New(httpx.WithTimeout(30 * time.Second))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"/app/installations/"+a.Installation+"/access_tokens", http.NoBody)
	if err != nil {
		return githubAppToken{}, fmt.Errorf("github app: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return githubAppToken{}, fmt.Errorf("github app: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return githubAppToken{}, fmt.Errorf("github app: installation %s: %s: %s", a.Installation, resp.Status, body)
	}
	var minted githubAppToken
	if err := json.NewDecoder(resp.Body).Decode(&minted); err != nil || minted.Token == "" {
		return githubAppToken{}, fmt.Errorf("github app: installation %s answered no token: %w", a.Installation, err)
	}
	return minted, nil
}

// jwt is the app's assertion, issued a minute back for clock drift and living
// nine minutes, under GitHub's ten.
func (a GitHubApp) jwt(now time.Time) (string, error) {
	block, _ := pem.Decode(a.Key)
	if block == nil {
		return "", errors.New("github app: the private key is no PEM")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		parsed, err8 := x509.ParsePKCS8PrivateKey(block.Bytes)
		var ok bool
		if key, ok = parsed.(*rsa.PrivateKey); err8 != nil || !ok {
			return "", fmt.Errorf("github app: the private key is no RSA key: %w", err)
		}
	}
	enc := base64.RawURLEncoding
	claims, err := json.Marshal(map[string]any{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": a.ClientID})
	if err != nil {
		return "", err
	}
	unsigned := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("github app: %w", err)
	}
	return unsigned + "." + enc.EncodeToString(sig), nil
}
