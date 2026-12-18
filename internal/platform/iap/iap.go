// Package iap says who sent a request that reached `cappy-corpus serve` or the
// hosted worker's API through Google's Identity-Aware Proxy: it verifies the
// signed header IAP attaches, x-goog-iap-jwt-assertion, and answers the
// address it names. Platform rather than either surface's adapter, because
// two listeners in two binaries verify one gateway's assertion, and nothing
// may import a surface.
//
// The header is the only thing believed. IAP also sets
// x-goog-authenticated-user-email, but a header anybody could have sent is a
// claim and not a credential; the assertion is signed by Google, bound to one
// audience — this one backend — and verified here before any route runs, so a
// request that reached the container around the proxy names nobody.
//
// And only an employee: the assertion must carry the workforce_identity
// claim IAP adds under Workforce Identity Federation, naming the configured
// pool. A gated backend whose IAP sign-in source was left unset falls back to
// Google sign-in, and that assertion is just as validly signed while naming
// an account no directory of ours governs — refused by name here, as
// the platform's entra.ts refuses it. The email claim is the Entra
// email the pool maps (google.email = assertion.email), which is the address
// a Teams roster carries as its user principal name. IdentifyAccount is the
// one exception, a single named service account, admitted where its caller
// says.
//
// Standard library only, for googleid's reason: an IAP assertion is an ES256
// JWT, and verifying one is a JWKS fetch, one ecdsa.Verify and four claim
// comparisons. It accepts ES256 and nothing else.
package iap

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
)

// Header is where IAP puts the assertion.
const Header = "x-goog-iap-jwt-assertion"

// defaultKeysURL is where Google publishes the keys IAP signs with.
const defaultKeysURL = "https://www.gstatic.com/iap/verify/public_key-jwk"

// issuer is the one issuer an IAP assertion carries.
const issuer = "https://cloud.google.com/iap"

// skew is the clock difference tolerated on exp and iat.
const skew = time.Minute

// keysAge is how long a fetched key set is held. IAP rotates its keys slowly
// and publishes the next before signing with it; an unknown kid refetches.
const keysAge = time.Hour

// refetchFloor bounds how often an unknown key id sends this process back to
// Google, so a caller minting random kids cannot make it a fetch amplifier.
const refetchFloor = time.Minute

// ErrUnverified is every refusal, whatever the reason.
var ErrUnverified = errors.New("iap: the assertion does not verify")

// Verifier checks assertions for one audience: the backend's, which IAP
// states as /projects/<number>/global/backendServices/<id> behind a load
// balancer, or /projects/<number>/locations/<region>/services/<name> on a
// Cloud Run service with IAP enabled directly.
type Verifier struct {
	audience   string
	pool       string
	keysURL    string
	httpClient *http.Client
	now        func() time.Time

	mu      sync.Mutex
	keys    map[string]*ecdsa.PublicKey
	fetched time.Time
}

// Option configures a Verifier.
type Option func(*Verifier)

// WithKeysURL points at a key set other than Google's, which is how the
// tests sign an assertion this verifier trusts.
func WithKeysURL(raw string) Option { return func(v *Verifier) { v.keysURL = raw } }

// New builds a verifier accepting only assertions minted for audience, for a
// subject of the workforce pool named as locations/global/workforcePools/<id>.
func New(audience, pool string, opts ...Option) *Verifier {
	v := &Verifier{
		audience:   audience,
		pool:       pool,
		keysURL:    defaultKeysURL,
		httpClient: httpx.New(httpx.WithTimeout(5 * time.Second)),
		now:        time.Now,
	}
	for _, opt := range opts {
		opt(v)
	}
	return v
}

type header struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type claims struct {
	Iss       string `json:"iss"`
	Aud       string `json:"aud"`
	Exp       int64  `json:"exp"`
	Iat       int64  `json:"iat"`
	Email     string `json:"email"`
	Workforce *struct {
		IAMPrincipal string `json:"iam_principal"`
		Pool         string `json:"workforce_pool_name"`
	} `json:"workforce_identity"`
}

// Identify answers the address the request's assertion names, lowercased,
// or an error wrapping ErrUnverified. The error never carries the assertion.
func (v *Verifier) Identify(r *http.Request) (string, error) {
	token := r.Header.Get(Header)
	if token == "" {
		return "", fmt.Errorf("%w: no %s header", ErrUnverified, Header)
	}
	return v.Verify(r.Context(), token)
}

// Verify checks one compact-serialised assertion and answers its email.
func (v *Verifier) Verify(ctx context.Context, token string) (string, error) {
	claim, err := v.verified(ctx, token)
	if err != nil {
		return "", err
	}
	switch {
	case v.pool == "" || claim.Workforce == nil || claim.Workforce.Pool != v.pool ||
		!strings.HasPrefix(claim.Workforce.IAMPrincipal, "principal://iam.googleapis.com/"+v.pool+"/subject/"):
		return "", fmt.Errorf("%w: not a subject of the workforce pool", ErrUnverified)
	case strings.TrimSpace(claim.Email) == "":
		return "", fmt.Errorf("%w: names nobody", ErrUnverified)
	}
	return strings.ToLower(strings.TrimSpace(claim.Email)), nil
}

// IdentifyAccount answers the account among accounts the request's assertion
// is, a Google service account's carrying no workforce claim, and an error
// wrapping ErrUnverified otherwise; an empty account verifies nothing. It is
// the one exception to the package's employees-only rule, and Identify never
// makes it: which route admits which accounts is the caller's to decide.
func (v *Verifier) IdentifyAccount(r *http.Request, accounts ...string) (string, error) {
	token := r.Header.Get(Header)
	if token == "" {
		return "", fmt.Errorf("%w: no %s header", ErrUnverified, Header)
	}
	claim, err := v.verified(r.Context(), token)
	if err != nil {
		return "", err
	}
	email := strings.ToLower(strings.TrimSpace(claim.Email))
	for _, account := range accounts {
		if account = strings.ToLower(strings.TrimSpace(account)); account != "" && claim.Workforce == nil && email == account {
			return account, nil
		}
	}
	return "", fmt.Errorf("%w: not an admitted service account", ErrUnverified)
}

// verified answers an assertion's claims once its signature, issuer,
// audience and lifetime hold, and nothing about whom it names.
func (v *Verifier) verified(ctx context.Context, token string) (claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return claims{}, fmt.Errorf("%w: not a compact JWT", ErrUnverified)
	}
	var head header
	if err := decodeSegment(parts[0], &head); err != nil {
		return claims{}, fmt.Errorf("%w: header: %w", ErrUnverified, err)
	}
	if head.Alg != "ES256" {
		return claims{}, fmt.Errorf("%w: alg %q", ErrUnverified, head.Alg)
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(signature) != 64 {
		return claims{}, fmt.Errorf("%w: signature encoding", ErrUnverified)
	}
	key, err := v.key(ctx, head.Kid)
	if err != nil {
		return claims{}, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r, s := new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])
	if !ecdsa.Verify(key, digest[:], r, s) {
		return claims{}, fmt.Errorf("%w: signature", ErrUnverified)
	}

	// Claims are read only once the signature holds.
	var claim claims
	if err := decodeSegment(parts[1], &claim); err != nil {
		return claims{}, fmt.Errorf("%w: claims: %w", ErrUnverified, err)
	}
	now := v.now()
	switch {
	case claim.Iss != issuer:
		return claims{}, fmt.Errorf("%w: issuer", ErrUnverified)
	case v.audience == "" || claim.Aud != v.audience:
		return claims{}, fmt.Errorf("%w: audience", ErrUnverified)
	case !now.Before(time.Unix(claim.Exp, 0).Add(skew)):
		return claims{}, fmt.Errorf("%w: expired", ErrUnverified)
	case time.Unix(claim.Iat, 0).After(now.Add(skew)):
		return claims{}, fmt.Errorf("%w: issued in the future", ErrUnverified)
	}
	return claim, nil
}

func decodeSegment(segment string, into any) error {
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

func (v *Verifier) key(ctx context.Context, kid string) (*ecdsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	now := v.now()
	key, held := v.keys[kid]
	stale := now.Sub(v.fetched) >= keysAge
	if held && !stale {
		return key, nil
	}
	if stale || now.Sub(v.fetched) >= refetchFloor {
		if err := v.fetch(ctx, now); err != nil {
			return nil, err
		}
		key, held = v.keys[kid]
	}
	if !held {
		return nil, fmt.Errorf("%w: unknown key id", ErrUnverified)
	}
	return key, nil
}

func (v *Verifier) fetch(ctx context.Context, now time.Time) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.keysURL, nil)
	if err != nil {
		return fmt.Errorf("iap: build the key request: %w", err)
	}
	resp, err := v.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("iap: fetch the signing keys: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("iap: the key set answered %d", resp.StatusCode)
	}
	var set struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			Crv string `json:"crv"`
			X   string `json:"x"`
			Y   string `json:"y"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&set); err != nil {
		return fmt.Errorf("iap: decode the key set: %w", err)
	}
	keys := map[string]*ecdsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "EC" || k.Crv != "P-256" {
			continue
		}
		x, errX := base64.RawURLEncoding.DecodeString(k.X)
		y, errY := base64.RawURLEncoding.DecodeString(k.Y)
		if errX != nil || errY != nil || len(x) != 32 || len(y) != 32 {
			continue
		}
		// Parsing refuses a point off the curve.
		key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
		if err != nil {
			continue
		}
		keys[k.Kid] = key
	}
	v.keys = keys
	v.fetched = now
	return nil
}
