package entra_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/entra"
	"github.com/morris-frank/cappy/internal/platform/iap"
)

const (
	tenant   = "6f1c2a3b-0000-4000-8000-000000000001"
	audience = "0b5e7d2c-0000-4000-8000-000000000002"
)

var now = time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)

// signer is a key set Entra never published: one key, served as its JWKS.
type signer struct {
	key *rsa.PrivateKey
	kid string
	url string
}

func newSigner(t *testing.T) *signer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := &signer{key: key, kid: "k1"}
	enc := base64.RawURLEncoding.EncodeToString
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kty": "RSA", "use": "sig", "kid": s.kid, "n": enc(key.N.Bytes()), "e": enc(big.NewInt(int64(key.E)).Bytes())},
		}})
	}))
	t.Cleanup(server.Close)
	s.url = server.URL
	return s
}

func (s *signer) sign(t *testing.T, alg string, claims map[string]any) string {
	t.Helper()
	enc := base64.RawURLEncoding.EncodeToString
	head, _ := json.Marshal(map[string]string{"alg": alg, "kid": s.kid, "typ": "JWT"})
	body, _ := json.Marshal(claims)
	signed := enc(head) + "." + enc(body)
	digest := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return signed + "." + enc(sig)
}

func claims(mutate func(map[string]any)) map[string]any {
	c := map[string]any{
		"iss": "https://login.microsoftonline.com/" + tenant + "/v2.0", "aud": audience, "tid": tenant, "ver": "2.0",
		"nbf": now.Add(-time.Minute).Unix(), "exp": now.Add(59 * time.Minute).Unix(),
		"scp": "openid mario", "oid": "a1b2c3d4", "email": "Ada@Acme.example",
	}
	if mutate != nil {
		mutate(c)
	}
	return c
}

func request(t *testing.T, authorization string) *http.Request {
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/tasks", nil)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	return req
}

func verifier(s *signer) *entra.Verifier {
	return entra.New(tenant, audience, entra.WithKeysURL(s.url), entra.WithClock(func() time.Time { return now }))
}

func TestAVerifiedTokenNamesItsLowercasedEmail(t *testing.T) {
	s := newSigner(t)
	got, err := verifier(s).Identify(request(t, "Bearer "+s.sign(t, "RS256", claims(nil))))
	if err != nil || got != "ada@acme.example" {
		t.Fatalf("Identify = %q, %v; want ada@acme.example", got, err)
	}
}

func TestEveryOtherTokenIsUnverified(t *testing.T) {
	s := newSigner(t)
	other := newSigner(t)
	set := func(k string, v any) func(map[string]any) { return func(c map[string]any) { c[k] = v } }
	for name, authorization := range map[string]string{
		"absent":           "",
		"not bearer":       "Basic " + s.sign(t, "RS256", claims(nil)),
		"garbage":          "Bearer a.b",
		"none":             "Bearer " + s.sign(t, "none", claims(nil)),
		"forged signature": "Bearer " + other.sign(t, "RS256", claims(nil)),
		"another tenant":   "Bearer " + s.sign(t, "RS256", claims(set("tid", "00000000-0000-0000-0000-000000000000"))),
		"another audience": "Bearer " + s.sign(t, "RS256", claims(set("aud", "00000003-0000-0000-c000-000000000000"))),
		"another issuer":   "Bearer " + s.sign(t, "RS256", claims(set("iss", "https://sts.windows.net/"+tenant+"/"))),
		"version 1.0":      "Bearer " + s.sign(t, "RS256", claims(set("ver", "1.0"))),
		"no mario scope":   "Bearer " + s.sign(t, "RS256", claims(set("scp", "openid User.Read"))),
		"expired":          "Bearer " + s.sign(t, "RS256", claims(set("exp", now.Add(-2*time.Minute).Unix()))),
		"not yet valid":    "Bearer " + s.sign(t, "RS256", claims(set("nbf", now.Add(2*time.Minute).Unix()))),
		"no object id":     "Bearer " + s.sign(t, "RS256", claims(set("oid", ""))),
		"missing email":    "Bearer " + s.sign(t, "RS256", claims(func(c map[string]any) { delete(c, "email") })),
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := verifier(s).Identify(request(t, authorization)); !errors.Is(err, entra.ErrUnverified) {
				t.Fatalf("Identify = %q, %v; want ErrUnverified", got, err)
			}
		})
	}
}

func TestHalfAConfigurationIsRefusedAndNoneIsOff(t *testing.T) {
	if v, err := entra.Configured("", ""); v != nil || err != nil {
		t.Errorf("Configured(\"\", \"\") = %v, %v; want off", v, err)
	}
	if _, err := entra.Configured(tenant, ""); err == nil {
		t.Error("a tenant with no audience was accepted")
	}
	if _, err := entra.Configured("", audience); err == nil {
		t.Error("an audience with no tenant was accepted")
	}
}

// iapStub stands in for IAP's verifier: an assertion of "valid" names bob.
type iapStub struct{}

func (iapStub) Identify(r *http.Request) (string, error) {
	if r.Header.Get(iap.Header) == "valid" {
		return "bob@acme.example", nil
	}
	return "", iap.ErrUnverified
}

// The assertion decides alone wherever it is present, valid or not, and a
// bearer is read only where none is: no credential is fallen back from.
func TestEitherJudgesTheAssertionFirstAndNeverFallsBack(t *testing.T) {
	s := newSigner(t)
	either := entra.Either{IAP: iapStub{}, Entra: verifier(s)}
	bearer := "Bearer " + s.sign(t, "RS256", claims(nil))
	for name, tc := range map[string]struct {
		assertion, authorization, want string
		entraRoute                     bool
	}{
		"a bearer alone":                            {"", bearer, "ada@acme.example", false},
		"an assertion alone":                        {"valid", "", "bob@acme.example", false},
		"both, the assertion valid":                 {"valid", bearer, "bob@acme.example", false},
		"both, the assertion invalid":               {"forged", bearer, "", false},
		"an invalid bearer with no assertion":       {"", "Bearer " + newSigner(t).sign(t, "RS256", claims(nil)), "", false},
		"neither":                                   {"", "", "", false},
		"on the entra route, the assertion ignored": {"valid", bearer, "ada@acme.example", true},
		"on the entra route, an assertion alone":    {"valid", "", "", true},
	} {
		t.Run(name, func(t *testing.T) {
			req := request(t, tc.authorization)
			if tc.assertion != "" {
				req.Header.Set(iap.Header, tc.assertion)
			}
			if tc.entraRoute {
				req.Header.Set(entra.RouteHeader, "entra")
			}
			got, err := either.Identify(req)
			if tc.want == "" && err == nil || tc.want != "" && (err != nil || got != tc.want) {
				t.Fatalf("Identify = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
