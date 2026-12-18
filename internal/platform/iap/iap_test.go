package iap_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/iap"
)

const audience = "/projects/123456789012/locations/europe-west3/services/mario-corpus"

const pool = "locations/global/workforcePools/example-pool"

var now = time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)

// signer is a key set IAP never published: one key, served as its JWKS.
type signer struct {
	key *ecdsa.PrivateKey
	kid string
	url string
}

func newSigner(t *testing.T) *signer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := &signer{key: key, kid: "k1"}
	point, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kty": "EC", "crv": "P-256", "kid": s.kid, "alg": "ES256", "x": enc(point[1:33]), "y": enc(point[33:])},
		}})
	}))
	t.Cleanup(server.Close)
	s.url = server.URL
	return s
}

func (s *signer) sign(t *testing.T, alg string, claims map[string]any) string {
	t.Helper()
	enc := base64.RawURLEncoding.EncodeToString
	head, _ := json.Marshal(map[string]string{"alg": alg, "kid": s.kid})
	body, _ := json.Marshal(claims)
	signed := enc(head) + "." + enc(body)
	digest := sha256.Sum256([]byte(signed))
	r, sv, err := ecdsa.Sign(rand.Reader, s.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	sv.FillBytes(sig[32:])
	return signed + "." + enc(sig)
}

func claims(mutate func(map[string]any)) map[string]any {
	c := map[string]any{
		"iss": "https://cloud.google.com/iap", "aud": audience,
		"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(9 * time.Minute).Unix(),
		"email": "Ada@Acme.example",
		"workforce_identity": map[string]string{
			"iam_principal":       "principal://iam.googleapis.com/" + pool + "/subject/5042bce4",
			"workforce_pool_name": pool,
		},
	}
	if mutate != nil {
		mutate(c)
	}
	return c
}

func request(t *testing.T, assertion string) *http.Request {
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/search?query=x", nil)
	if assertion != "" {
		req.Header.Set(iap.Header, assertion)
	}
	// The unsigned header IAP also sets, forged: never believed.
	req.Header.Set("X-Goog-Authenticated-User-Email", "accounts.google.com:boss@acme.example")
	return req
}

func TestAVerifiedAssertionNamesItsLowercasedEmail(t *testing.T) {
	s := newSigner(t)
	v := iap.New(audience, pool, iap.WithKeysURL(s.url), iap.WithClock(func() time.Time { return now }))
	got, err := v.Identify(request(t, s.sign(t, "ES256", claims(nil))))
	if err != nil || got != "ada@acme.example" {
		t.Fatalf("Identify = %q, %v; want ada@acme.example", got, err)
	}
}

func TestEveryOtherAssertionIsUnverified(t *testing.T) {
	s := newSigner(t)
	other := newSigner(t)
	clock := iap.WithClock(func() time.Time { return now })
	for name, assertion := range map[string]string{
		"absent":           "",
		"garbage":          "a.b",
		"HS256":            s.sign(t, "HS256", claims(nil)),
		"another key":      other.sign(t, "ES256", claims(nil)),
		"another audience": s.sign(t, "ES256", claims(func(c map[string]any) { c["aud"] = "/projects/1/global/backendServices/2" })),
		"another issuer":   s.sign(t, "ES256", claims(func(c map[string]any) { c["iss"] = "https://accounts.google.com" })),
		"expired":          s.sign(t, "ES256", claims(func(c map[string]any) { c["exp"] = now.Add(-2 * time.Minute).Unix() })),
		"from the future":  s.sign(t, "ES256", claims(func(c map[string]any) { c["iat"] = now.Add(2 * time.Minute).Unix() })),
		"nobody":           s.sign(t, "ES256", claims(func(c map[string]any) { c["email"] = "" })),
		"a Google account": s.sign(t, "ES256", claims(func(c map[string]any) { delete(c, "workforce_identity") })),
		"another pool": s.sign(t, "ES256", claims(func(c map[string]any) {
			c["workforce_identity"] = map[string]string{"iam_principal": "principal://iam.googleapis.com/locations/global/workforcePools/other/subject/1", "workforce_pool_name": "locations/global/workforcePools/other"}
		})),
	} {
		t.Run(name, func(t *testing.T) {
			v := iap.New(audience, pool, iap.WithKeysURL(s.url), clock)
			if got, err := v.Identify(request(t, assertion)); !errors.Is(err, iap.ErrUnverified) {
				t.Fatalf("Identify = %q, %v; want ErrUnverified", got, err)
			}
		})
	}
}

func TestAnEmptyAudienceVerifiesNothing(t *testing.T) {
	s := newSigner(t)
	v := iap.New("", pool, iap.WithKeysURL(s.url), iap.WithClock(func() time.Time { return now }))
	if _, err := v.Identify(request(t, s.sign(t, "ES256", claims(func(c map[string]any) { c["aud"] = "" })))); !errors.Is(err, iap.ErrUnverified) {
		t.Fatalf("Identify = %v; want ErrUnverified", err)
	}
}

func TestAnEmptyPoolVerifiesNothing(t *testing.T) {
	s := newSigner(t)
	v := iap.New(audience, "", iap.WithKeysURL(s.url), iap.WithClock(func() time.Time { return now }))
	if _, err := v.Identify(request(t, s.sign(t, "ES256", claims(nil)))); !errors.Is(err, iap.ErrUnverified) {
		t.Fatalf("Identify = %v; want ErrUnverified", err)
	}
}

const account = "mario-worker@example-project.iam.gserviceaccount.com"

// serviceAccount is the assertion IAP mints for a Google service account
// calling programmatically: no workforce_identity, its own address.
func serviceAccount(c map[string]any) {
	delete(c, "workforce_identity")
	c["email"] = "Mario-Worker@example-project.iam.gserviceaccount.com"
}

func TestTheNamedServiceAccountIsIdentifiedByIdentifyAccountAlone(t *testing.T) {
	s := newSigner(t)
	v := iap.New(audience, pool, iap.WithKeysURL(s.url), iap.WithClock(func() time.Time { return now }))
	assertion := s.sign(t, "ES256", claims(serviceAccount))
	if got, err := v.IdentifyAccount(request(t, assertion), account); err != nil || got != account {
		t.Fatalf("IdentifyAccount = %q, %v; want %s", got, err, account)
	}
	if got, err := v.Identify(request(t, assertion)); !errors.Is(err, iap.ErrUnverified) {
		t.Fatalf("Identify = %q, %v; want ErrUnverified: a service account is no employee", got, err)
	}
}

func TestIdentifyAccountRefusesEveryOtherAssertion(t *testing.T) {
	s := newSigner(t)
	other := newSigner(t)
	for name, tc := range map[string]struct{ assertion, account string }{
		"no account configured": {s.sign(t, "ES256", claims(serviceAccount)), ""},
		"another account":       {s.sign(t, "ES256", claims(serviceAccount)), "someone@example-project.iam.gserviceaccount.com"},
		"an employee":           {s.sign(t, "ES256", claims(nil)), "ada@acme.example"},
		"another key":           {other.sign(t, "ES256", claims(serviceAccount)), account},
		"another audience": {s.sign(t, "ES256", claims(func(c map[string]any) {
			serviceAccount(c)
			c["aud"] = "/projects/1/global/backendServices/2"
		})), account},
		"expired": {s.sign(t, "ES256", claims(func(c map[string]any) {
			serviceAccount(c)
			c["exp"] = now.Add(-2 * time.Minute).Unix()
		})), account},
	} {
		t.Run(name, func(t *testing.T) {
			v := iap.New(audience, pool, iap.WithKeysURL(s.url), iap.WithClock(func() time.Time { return now }))
			if got, err := v.IdentifyAccount(request(t, tc.assertion), tc.account); !errors.Is(err, iap.ErrUnverified) {
				t.Fatalf("IdentifyAccount = %q, %v; want ErrUnverified", got, err)
			}
		})
	}
}
