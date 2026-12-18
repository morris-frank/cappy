package msgraph_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

const user = "00000000-0000-0000-0000-00000000000a"

// staticGoogle is an access token for the fixture KMS.
type staticGoogle struct{}

func (staticGoogle) Token(context.Context) (string, error) { return "google", nil }

// fixtureKMS seals by XOR and refuses a decrypt whose aad is not the one the
// bytes were sealed under, as Cloud KMS does.
func fixtureKMS(t *testing.T) *msgraph.KMS {
	t.Helper()
	const key = "projects/p/locations/l/keyRings/r/cryptoKeys/k"
	kms := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		if r.Header.Get("Authorization") != "Bearer google" || json.NewDecoder(r.Body).Decode(&in) != nil {
			http.Error(w, "refused", http.StatusBadRequest)
			return
		}
		aad, _ := base64.StdEncoding.DecodeString(in["additionalAuthenticatedData"])
		xor := func(b []byte) []byte {
			for i := range b {
				b[i] ^= 0x5a
			}
			return b
		}
		switch r.URL.Path {
		case "/v1/" + key + ":encrypt":
			plain, _ := base64.StdEncoding.DecodeString(in["plaintext"])
			sealed := append(append(aad, 0), xor(plain)...)
			_ = json.NewEncoder(w).Encode(map[string]string{"ciphertext": base64.StdEncoding.EncodeToString(sealed)})
		case "/v1/" + key + ":decrypt":
			sealed, _ := base64.StdEncoding.DecodeString(in["ciphertext"])
			bound, body, ok := bytes.Cut(sealed, []byte{0})
			if !ok || !bytes.Equal(bound, aad) {
				http.Error(w, "Decryption failed", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"plaintext": base64.StdEncoding.EncodeToString(xor(body))})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(kms.Close)
	return msgraph.NewKMS(key, staticGoogle{}, msgraph.WithKMSBaseURL(kms.URL))
}

func enabledUserTokens(t *testing.T) (*msgraph.UserTokens, *objectstoretest.Memory) {
	t.Helper()
	bucket := objectstoretest.NewMemory()
	return msgraph.NewUserTokens(msgraph.UserTokensConfig{
		TenantID: "tenant", ClientID: "client", Objects: bucket, Cipher: fixtureKMS(t),
	}), bucket
}

func acknowledge(t *testing.T, store *msgraph.UserTokens) {
	t.Helper()
	if err := store.Acknowledge(t.Context(), msgraph.Consent{
		UserObjectID: user, UPN: "ada@example.com", WordingVersion: "v1",
		AcknowledgedAt: time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Acknowledge() error = %v", err)
	}
}

func TestUserTokensAreOffUntilConfigured(t *testing.T) {
	store := msgraph.NewUserTokens(msgraph.UserTokensConfig{})
	if store.Enabled() {
		t.Error("Enabled() = true for the zero config")
	}
	if _, found, err := store.For(user).Read(t.Context()); found || err != nil {
		t.Errorf("Read() = found %v, %v; want nothing and no error", found, err)
	}
	if err := store.For(user).Write(t.Context(), "r"); !errors.Is(err, msgraph.ErrUserTokensDisabled) || !errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("Write() error = %v, want ErrUserTokensDisabled, exit 4", err)
	}

	client := msgraph.New(msgraph.Credentials{TenantID: "tenant", ClientID: "client", Tokens: store.For(user)})
	if err := client.GetJSON(t.Context(), "http://127.0.0.1:0/me", new(struct{})); !errors.Is(err, msgraph.ErrSignedOut) {
		t.Errorf("GetJSON() error = %v, want ErrSignedOut", err)
	}
}

func TestAUserTokenIsKeptOnlyUnderTheirConsent(t *testing.T) {
	store, bucket := enabledUserTokens(t)

	if err := store.For(user).Write(t.Context(), "r1"); !errors.Is(err, msgraph.ErrNoConsent) {
		t.Fatalf("Write() before consent error = %v, want ErrNoConsent", err)
	}
	if keys, _ := bucket.List(t.Context(), ""); len(keys) != 0 {
		t.Fatalf("bucket = %v after a refused write, want empty", keys)
	}

	acknowledge(t, store)
	if err := store.For(user).Write(t.Context(), "secret-r1"); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if err := store.For(user).Write(t.Context(), "secret-r2"); err != nil {
		t.Fatalf("Write() of the rotation error = %v", err)
	}

	got, found, err := store.For(user).Read(t.Context())
	if err != nil || !found || got != "secret-r2" {
		t.Errorf("Read() = %q, %v, %v; want the rotated token", got, found, err)
	}
	keys, _ := bucket.List(t.Context(), "")
	want := []string{"graph/tenant/client/" + user + "/consent.json", "graph/tenant/client/" + user + "/refresh-token"}
	if fmt.Sprint(keys) != fmt.Sprint(want) {
		t.Errorf("bucket = %v, want %v", keys, want)
	}
	for _, key := range keys {
		object, _ := bucket.Get(t.Context(), key)
		if strings.Contains(string(object.Data), "secret-r") {
			t.Errorf("%s holds the refresh token in the clear", key)
		}
	}

	consent, found, err := store.Consent(t.Context(), user)
	if err != nil || !found || consent.UPN != "ada@example.com" || consent.WordingVersion != "v1" {
		t.Errorf("Consent() = %+v, %v, %v", consent, found, err)
	}
}

func TestASealedTokenUnderAnotherUserIsRefused(t *testing.T) {
	store, bucket := enabledUserTokens(t)
	acknowledge(t, store)
	if err := store.For(user).Write(t.Context(), "r1"); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	const other = "00000000-0000-0000-0000-00000000000b"
	if err := store.Acknowledge(t.Context(), msgraph.Consent{UserObjectID: other, WordingVersion: "v1", AcknowledgedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	sealed, _ := bucket.Get(t.Context(), "graph/tenant/client/"+user+"/refresh-token")
	if err := bucket.Create(t.Context(), "graph/tenant/client/"+other+"/refresh-token", bytes.NewReader(sealed.Data)); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.For(other).Read(t.Context()); err == nil || found {
		t.Errorf("Read() of a copied token = found %v, %v; want refused", found, err)
	}
}

func TestOptingOutDeletesTokenAndConsent(t *testing.T) {
	store, bucket := enabledUserTokens(t)
	acknowledge(t, store)
	if err := store.For(user).Write(t.Context(), "r1"); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	if err := store.OptOut(t.Context(), user); err != nil {
		t.Fatalf("OptOut() error = %v", err)
	}
	if keys, _ := bucket.List(t.Context(), ""); len(keys) != 0 {
		t.Errorf("bucket = %v after opting out, want empty", keys)
	}
	if _, found, err := store.For(user).Read(t.Context()); found || err != nil {
		t.Errorf("Read() = found %v, %v; want signed out", found, err)
	}
	if err := store.OptOut(t.Context(), user); err != nil {
		t.Errorf("OptOut() again error = %v, want nil", err)
	}
}

func TestAUserIdCannotLeaveItsDirectory(t *testing.T) {
	store, _ := enabledUserTokens(t)
	for _, id := range []string{"", "..", "a/b"} {
		if err := store.Acknowledge(t.Context(), msgraph.Consent{UserObjectID: id, WordingVersion: "v1", AcknowledgedAt: time.Now()}); err == nil {
			t.Errorf("Acknowledge(%q) error = nil, want refused", id)
		}
	}
}

// The client spends a user's token and keeps the one Entra rotates in its place.
func TestTheClientRotatesAUsersToken(t *testing.T) {
	store, _ := enabledUserTokens(t)
	acknowledge(t, store)
	if err := store.For(user).Write(t.Context(), "spent"); err != nil {
		t.Fatal(err)
	}
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ParseForm() != nil || r.PostForm.Get("refresh_token") != "spent" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprint(w, `{"access_token":"a","refresh_token":"rotated","expires_in":3600}`)
	}))
	defer login.Close()
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, `{}`) }))
	defer graph.Close()

	client := msgraph.New(msgraph.Credentials{TenantID: "tenant", ClientID: "client", Tokens: store.For(user)}, msgraph.WithLoginURL(login.URL))
	if err := client.GetJSON(t.Context(), graph.URL+"/me", new(struct{})); err != nil {
		t.Fatalf("GetJSON() error = %v", err)
	}
	if got, _, _ := store.For(user).Read(t.Context()); got != "rotated" {
		t.Errorf("kept token = %q, want the rotated one", got)
	}
}

func TestRegisteredListsEveryConsentAndNothingElse(t *testing.T) {
	store, bucket := enabledUserTokens(t)
	acknowledge(t, store)
	if err := store.For(user).Write(t.Context(), "refresh"); err != nil {
		t.Fatal(err)
	}
	// Another client's register is not this one's.
	if err := bucket.Create(t.Context(), "graph/tenant/other/u/consent.json", strings.NewReader(`{}`)); err != nil {
		t.Fatal(err)
	}
	got, err := store.Registered(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].UserObjectID != user || got[0].UPN != "ada@example.com" {
		t.Errorf("Registered = %+v, want ada's one consent", got)
	}

	if err := store.OptOut(t.Context(), user); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Registered(t.Context()); err != nil || len(got) != 0 {
		t.Errorf("after an opt-out Registered = %+v, %v, want none", got, err)
	}
	if got, err := msgraph.NewUserTokens(msgraph.UserTokensConfig{}).Registered(t.Context()); err != nil || got != nil {
		t.Errorf("a disabled store's register = %+v, %v, want none", got, err)
	}
}
