package secrets_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// fakeApp is GitHub's installation-token endpoint: it checks the JWT against
// the app's public key and answers a token expiring an hour from now.
func fakeApp(t *testing.T, key *rsa.PrivateKey, now func() time.Time, minted *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/app/installations/177/access_tokens" {
			t.Errorf("%s %s, want POST /app/installations/177/access_tokens", r.Method, r.URL.Path)
		}
		jwt, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		parts := strings.Split(jwt, ".")
		if !ok || len(parts) != 3 {
			t.Fatalf("Authorization = %q, want a Bearer JWT", r.Header.Get("Authorization"))
		}
		var header struct{ Alg string }
		var claims struct {
			Iss      string
			Iat, Exp int64
		}
		decode(t, parts[0], &header)
		decode(t, parts[1], &claims)
		sig, err := base64.RawURLEncoding.DecodeString(parts[2])
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
			t.Errorf("the JWT's signature does not verify: %v", err)
		}
		if header.Alg != "RS256" || claims.Iss != "Iv23client" {
			t.Errorf("alg %q iss %q, want RS256 and the client ID", header.Alg, claims.Iss)
		}
		if life := claims.Exp - claims.Iat; life <= 0 || life > 600 || claims.Iat > now().Unix() {
			t.Errorf("iat %d exp %d: GitHub refuses a JWT living over ten minutes or issued ahead", claims.Iat, claims.Exp)
		}
		n := minted.Add(1)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":      "ghs_" + string(rune('a'-1+n)),
			"expires_at": now().Add(time.Hour).UTC().Format(time.RFC3339),
		})
	}))
}

func decode(t *testing.T, part string, v any) {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err == nil {
		err = json.Unmarshal(raw, v)
	}
	if err != nil {
		t.Fatalf("decode %q: %v", part, err)
	}
}

func appKey(t *testing.T) (*rsa.PrivateKey, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	// GitHub hands out PKCS#1 PEM.
	return key, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
}

// A token is minted once and reused until five minutes before it expires, by
// any process reading the same cache, then minted again.
func TestAGitHubAppTokenIsCachedUntilFiveMinutesBeforeItExpires(t *testing.T) {
	key, pemKey := appKey(t)
	clock := time.Date(2026, 10, 31, 9, 0, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	var minted atomic.Int32
	srv := fakeApp(t, key, now, &minted)
	defer srv.Close()
	cache := filepath.Join(t.TempDir(), "github-app-token.json")
	app := secrets.GitHubApp{ClientID: "Iv23client", Installation: "177", Key: pemKey, Cache: cache, API: srv.URL, Client: srv.Client(), Now: now}

	for _, step := range []struct {
		after time.Duration
		want  string
	}{
		{0, "ghs_a"},
		{30 * time.Minute, "ghs_a"},
		{24 * time.Minute, "ghs_a"}, // 54 minutes in: six left
		{2 * time.Minute, "ghs_b"},  // 56 minutes in: four left
	} {
		clock = clock.Add(step.after)
		got, err := app.Token(t.Context())
		if err != nil || got != step.want {
			t.Fatalf("at %s: Token = %q, %v; want %q", clock.Format(time.Kitchen), got, err, step.want)
		}
	}
	if info, err := os.Stat(cache); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the cache is %v, %v; want owner-only", info, err)
	}
}

// A refusal names its status and never a credential.
func TestAGitHubAppRefusalIsAnError(t *testing.T) {
	_, pemKey := appKey(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"message":"A JSON web token could not be decoded"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	app := secrets.GitHubApp{ClientID: "Iv23client", Installation: "177", Key: pemKey, API: srv.URL, Client: srv.Client()}
	if got, err := app.Token(t.Context()); err == nil || got != "" || !strings.Contains(err.Error(), "401") {
		t.Errorf("Token = %q, %v; want a 401 error and no token", got, err)
	}
	if _, err := (secrets.GitHubApp{ClientID: "c", Installation: "1", Key: []byte("not a key")}).Token(t.Context()); err == nil {
		t.Error("a key that is no PEM minted something")
	}
}
