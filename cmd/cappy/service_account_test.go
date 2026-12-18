package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const workerAccount = "workbench-runtime@example-project.iam.gserviceaccount.com"

// fakeGoogle is the metadata server and IAM Credentials' signJwt: the JWT it
// signs is the claims it was asked to sign, so a test reads them back.
func fakeGoogle(t *testing.T) (*accountSession, *int) {
	t.Helper()
	signs := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == serviceAccount+"email" && r.Header.Get("Metadata-Flavor") == "Google":
			_, _ = io.WriteString(w, workerAccount)
		case r.URL.Path == serviceAccount+"token" && r.Header.Get("Metadata-Flavor") == "Google":
			_, _ = io.WriteString(w, `{"access_token":"metadata-access"}`)
		case r.URL.Path == "/sign/"+workerAccount && r.Header.Get("Authorization") == "Bearer metadata-access":
			var asked struct{ Payload string }
			_ = json.NewDecoder(r.Body).Decode(&asked)
			signs++
			_ = json.NewEncoder(w).Encode(map[string]string{"signedJwt": asked.Payload})
		default:
			http.Error(w, "unexpected "+r.URL.Path, http.StatusForbidden)
		}
	}))
	t.Cleanup(server.Close)
	return newAccountSession(server.URL, server.URL+"/sign/%s"), &signs
}

// The VM's account signs its own JWT for the host's origin, holds it until
// near its hour is out, signs one per host, and is sent to the IAP address.
func TestAServiceAccountSignsItsOwnJWTPerHostAndHoldsIt(t *testing.T) {
	a, signs := fakeGoogle(t)
	now := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return now }
	s := tokenSource{env: envCorpusToken, account: a}

	token, err := s.token(t.Context(), "https://corpus.example.com/v1/custody")
	var claims map[string]any
	if err != nil || json.Unmarshal([]byte(token), &claims) != nil {
		t.Fatalf("token = %q, %v", token, err)
	}
	if claims["aud"] != "https://corpus.example.com/*" || claims["iss"] != workerAccount || claims["sub"] != workerAccount ||
		claims["exp"].(float64)-claims["iat"].(float64) != time.Hour.Seconds() {
		t.Errorf("claims = %v, want the account's own, for the corpus origin, an hour long", claims)
	}
	if again, _ := s.token(t.Context(), "https://corpus.example.com/vault.git/info/refs"); again != token || *signs != 1 {
		t.Errorf("the same host signed %d times, want the JWT held", *signs)
	}
	if other, _ := s.token(t.Context(), "https://worker.example.com/v1/board"); !strings.Contains(other, "worker.example.com/*") {
		t.Errorf("another host's JWT = %q, want its own audience", other)
	}
	now = now.Add(56 * time.Minute)
	if _, err := s.token(t.Context(), "https://corpus.example.com/v1/custody"); err != nil || *signs != 3 {
		t.Errorf("near expiry signed %d times (%v), want a fresh JWT", *signs, err)
	}
	if email, err := s.email(t.Context()); err != nil || email != workerAccount {
		t.Errorf("email = %q, %v", email, err)
	}
	if got := s.hosted("https://corpus.example.com"); got != "https://corpus.example.com" {
		t.Errorf("hosted = %q, want the IAP address, never /entra", got)
	}
}

func TestLoginAsAServiceAccountOffGCEIsADependency(t *testing.T) {
	err := accountLogin(t.Context(), nil, "https://corpus.example.com", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "no service account") {
		t.Errorf("off GCE = %v, want exit 4 naming why", err)
	}
}
