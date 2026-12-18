// Package entra says who sent a request that reached `cappy-corpus serve` or
// the hosted worker's API around Google's Identity-Aware Proxy, on the
// gateway's ungated /entra/ path: it verifies the Microsoft Entra access
// token cappy sends as Authorization: Bearer and answers the address it
// names. A sibling of iap, platform for iap's reason: two listeners in two
// binaries verify it, and nothing may import a surface.
//
// The answer is the lowercased email claim, the same value an IAP assertion
// gives (the workforce pool maps google.email = assertion.email), so the
// roster, the employee domain and the vault's author check key on one
// address whichever way a caller came in. A tenant admin can change an
// email; the roster keyed on it before this package, so that is parity.
//
// Only a token minted for this API in this tenant is believed: RS256 under
// the tenant's published keys, v2.0, issued by and for the tenant, for the
// configured audience (the "Mario cappy" app's client id), carrying the
// mario scope, a non-empty oid and an email. Standard library only, for
// iap's reason.
package entra

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/iap"
)

// Scope is the delegated scope the app exposes as api://<client id>/mario,
// which an access token's scp names without its resource.
const Scope = "mario"

// skew is the clock difference tolerated on exp and nbf.
const skew = time.Minute

// keysAge and refetchFloor are iap's, for iap's reasons.
const (
	keysAge      = time.Hour
	refetchFloor = time.Minute
)

// ErrUnverified is every refusal, whatever the reason.
var ErrUnverified = errors.New("entra: the token does not verify")

// Verifier checks access tokens for one tenant and one audience.
type Verifier struct {
	tenant     string
	audience   string
	keysURL    string
	httpClient *http.Client
	now        func() time.Time

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	fetched time.Time
}

// Option configures a Verifier.
type Option func(*Verifier)

// New builds a verifier accepting only tokens tenant issued for audience.
func New(tenant, audience string, opts ...Option) *Verifier {
	v := &Verifier{
		tenant:     tenant,
		audience:   audience,
		keysURL:    "https://login.microsoftonline.com/" + tenant + "/discovery/v2.0/keys",
		httpClient: httpx.New(httpx.WithTimeout(5 * time.Second)),
		now:        time.Now,
	}
	for _, opt := range opts {
		opt(v)
	}
	return v
}

// Configured is the verifier CAPPY_ENTRA_TENANT and CAPPY_ENTRA_AUDIENCE
// describe: nil where both are empty, the Entra path being off, and an error
// where only one is set, because half a configuration verifies nobody.
func Configured(tenant, audience string, opts ...Option) (*Verifier, error) {
	tenant, audience = strings.TrimSpace(tenant), strings.TrimSpace(audience)
	switch {
	case tenant == "" && audience == "":
		return nil, nil
	case tenant == "" || audience == "":
		return nil, errors.New("CAPPY_ENTRA_TENANT and CAPPY_ENTRA_AUDIENCE are both needed for a bearer token to verify, and one is unset")
	}
	return New(tenant, audience, opts...), nil
}

type header struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type claims struct {
	Iss   string `json:"iss"`
	Aud   string `json:"aud"`
	Tid   string `json:"tid"`
	Ver   string `json:"ver"`
	Exp   int64  `json:"exp"`
	Nbf   int64  `json:"nbf"`
	Scp   string `json:"scp"`
	Oid   string `json:"oid"`
	Email string `json:"email"`
}

// Identify answers the address the request's bearer token names, lowercased,
// or an error wrapping ErrUnverified. The error never carries the token.
func (v *Verifier) Identify(r *http.Request) (string, error) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return "", fmt.Errorf("%w: no bearer token", ErrUnverified)
	}
	return v.Verify(r.Context(), strings.TrimSpace(token))
}

// Verify checks one compact-serialised access token and answers its email.
func (v *Verifier) Verify(ctx context.Context, token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("%w: not a compact JWT", ErrUnverified)
	}
	var head header
	if err := decodeSegment(parts[0], &head); err != nil {
		return "", fmt.Errorf("%w: header: %w", ErrUnverified, err)
	}
	if head.Alg != "RS256" {
		return "", fmt.Errorf("%w: alg %q", ErrUnverified, head.Alg)
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", fmt.Errorf("%w: signature encoding", ErrUnverified)
	}
	key, err := v.key(ctx, head.Kid)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) != nil {
		return "", fmt.Errorf("%w: signature", ErrUnverified)
	}

	// Claims are read only once the signature holds.
	var claim claims
	if err := decodeSegment(parts[1], &claim); err != nil {
		return "", fmt.Errorf("%w: claims: %w", ErrUnverified, err)
	}
	now := v.now()
	email := strings.ToLower(strings.TrimSpace(claim.Email))
	switch {
	case v.tenant == "" || claim.Tid != v.tenant:
		return "", fmt.Errorf("%w: tenant", ErrUnverified)
	case claim.Iss != "https://login.microsoftonline.com/"+v.tenant+"/v2.0":
		return "", fmt.Errorf("%w: issuer", ErrUnverified)
	case v.audience == "" || claim.Aud != v.audience:
		return "", fmt.Errorf("%w: audience", ErrUnverified)
	case claim.Ver != "2.0":
		return "", fmt.Errorf("%w: version %q", ErrUnverified, claim.Ver)
	case !now.Before(time.Unix(claim.Exp, 0).Add(skew)):
		return "", fmt.Errorf("%w: expired", ErrUnverified)
	case time.Unix(claim.Nbf, 0).After(now.Add(skew)):
		return "", fmt.Errorf("%w: not yet valid", ErrUnverified)
	case !slices.Contains(strings.Fields(claim.Scp), Scope):
		return "", fmt.Errorf("%w: no %s scope", ErrUnverified, Scope)
	case strings.TrimSpace(claim.Oid) == "":
		return "", fmt.Errorf("%w: no object id", ErrUnverified)
	case !strings.Contains(email, "@"):
		return "", fmt.Errorf("%w: names nobody", ErrUnverified)
	}
	return email, nil
}

func decodeSegment(segment string, into any) error {
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

func (v *Verifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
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
		return fmt.Errorf("entra: build the key request: %w", err)
	}
	resp, err := v.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("entra: fetch the signing keys: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("entra: the key set answered %d", resp.StatusCode)
	}
	var set struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&set); err != nil {
		return fmt.Errorf("entra: decode the key set: %w", err)
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if errN != nil || errE != nil || len(n) < 256 || len(e) == 0 || len(e) > 4 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	v.keys = keys
	v.fetched = now
	return nil
}

// Identifier is what Either chooses between: IAP's verifier, or whatever a
// listener wraps it in.
type Identifier interface {
	Identify(r *http.Request) (string, error)
}

// RouteHeader is the header the gateway's /entra/ backends set on every request.
const RouteHeader = "X-Mario-Route"

// Either identifies a request by the IAP assertion where it carries one and
// by an Entra bearer token otherwise. The assertion decides alone where
// present, valid or not: IAP may forward a caller's own Authorization header
// beside the assertion it signs, and a present-but-invalid credential is
// refused rather than fallen back from. The gateway's /entra/ backends add
// RouteHeader, since the URL map cannot drop an x-goog- header; a request
// carrying it is judged by its bearer alone, so an assertion sent along on
// that path is never believed. A caller adding it on a gated path only
// refuses its own assertion.
type Either struct {
	IAP   Identifier
	Entra *Verifier
}

// Identify answers the one credential the request is judged by.
func (e Either) Identify(r *http.Request) (string, error) {
	if r.Header.Get(RouteHeader) == "" && r.Header.Get(iap.Header) != "" {
		return e.IAP.Identify(r)
	}
	return e.Entra.Identify(r)
}
