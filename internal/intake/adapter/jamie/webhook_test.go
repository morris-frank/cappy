package jamie_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
)

// signJamie is Jamie's own recipe, written out from its docs rather than
// from the code under test: HMAC-SHA256 of "<t>.<raw body>", hex.
func signJamie(secret string, at time.Time, body string) string {
	t := fmt.Sprint(at.Unix())
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(t + "." + body))
	return "t=" + t + ",v0=" + hex.EncodeToString(mac.Sum(nil))
}

func TestAJamieSignatureVerifiesItsOwnBodyAlone(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	body := `{"metadata":{"event":"meeting.completed"}}`
	sig, err := jamie.ParseSignature(signJamie("whsecret", now, body), now)
	if err != nil {
		t.Fatalf("a signature Jamie made did not parse: %v", err)
	}
	if !sig.Verifies([]byte("whsecret"), []byte(body)) {
		t.Fatal("a signature Jamie made did not verify")
	}
	if sig.Verifies([]byte("whsecret"), []byte(body+" ")) {
		t.Error("a changed body verified")
	}
	if sig.Verifies([]byte("another"), []byte(body)) {
		t.Error("another secret verified")
	}
	if sig.Verifies(nil, []byte(body)) {
		t.Error("no secret verified")
	}
}

func TestAJamieSignatureReadsInEitherOrder(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	signed := signJamie("s", now, "{}")
	var ts, v0 string
	if _, err := fmt.Sscanf(signed, "t=%10s,v0=%64s", &ts, &v0); err != nil {
		t.Fatal(err)
	}
	sig, err := jamie.ParseSignature("v0="+v0+", t="+ts, now)
	if err != nil || !sig.Verifies([]byte("s"), []byte("{}")) {
		t.Fatalf("v0 before t did not verify: %v", err)
	}
}

func TestAJamieSignatureIsRefusedMissingMalformedOrStale(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for name, header := range map[string]string{
		"missing":          "",
		"an API key":       "sk_" + "not-a-signature",
		"no v0":            fmt.Sprintf("t=%d", now.Unix()),
		"no t":             "v0=" + hex.EncodeToString(make([]byte, sha256.Size)),
		"a t not a number": "t=yesterday,v0=" + hex.EncodeToString(make([]byte, sha256.Size)),
		"v0 not hex":       fmt.Sprintf("t=%d,v0=zz", now.Unix()),
		"v0 too short":     fmt.Sprintf("t=%d,v0=5f3d8a7b2c1e9f4a6b8c0d2e4f6a8b0c", now.Unix()),
		"301s old":         signJamie("s", now.Add(-301*time.Second), "{}"),
		"301s ahead":       signJamie("s", now.Add(301*time.Second), "{}"),
	} {
		if _, err := jamie.ParseSignature(header, now); err == nil {
			t.Errorf("%s: parsed, want refused", name)
		}
	}
	for _, skew := range []time.Duration{-300 * time.Second, 300 * time.Second} {
		if _, err := jamie.ParseSignature(signJamie("s", now.Add(skew), "{}"), now); err != nil {
			t.Errorf("t %v from now: %v, want parsed", skew, err)
		}
	}
}

func TestTheWebhookSecretIsNeverTheAPIKey(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CAPPY_JAMIE_WEBHOOK_SECRET", "")
	t.Setenv("CAPPY_JAMIE_API_KEY", "reads-every-meeting")
	if secret, err := jamie.WebhookSecret(); err == nil {
		t.Fatalf("the webhook secret resolved to %q with only the API key set", secret)
	}
	t.Setenv("CAPPY_JAMIE_WEBHOOK_SECRET", "signing")
	if secret, err := jamie.WebhookSecret(); err != nil || secret != "signing" {
		t.Fatalf("WebhookSecret = %q, %v; want signing", secret, err)
	}
}
