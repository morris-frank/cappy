package gcs_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs"
)

func credentialFile(t *testing.T, contents any) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "application_default_credentials.json")
	data, err := json.Marshal(contents)
	if err != nil {
		t.Fatalf("marshal credential: %v", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write credential: %v", err)
	}
	return path
}

func user() map[string]string {
	return map[string]string{
		"type":          "authorized_user",
		"client_id":     "mario-test.apps.googleusercontent.com",
		"client_secret": "client-secret",
		"refresh_token": "refresh-token-on-disk",
	}
}

func TestUserTokensExchangesTheRefreshTokenAndCachesTheResult(t *testing.T) {
	t.Parallel()

	var calls int
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		if got := r.PostForm.Get("grant_type"); got != "refresh_token" {
			t.Errorf("grant_type = %q, want refresh_token", got)
		}
		if got := r.PostForm.Get("refresh_token"); got != "refresh-token-on-disk" {
			t.Errorf("refresh_token = %q, want the one on disk", got)
		}
		_, _ = w.Write([]byte(`{"access_token":"exchanged-token","expires_in":3600}`))
	}))
	defer endpoint.Close()

	tokens := gcs.NewUserTokens(
		gcs.WithCredentialsPath(credentialFile(t, user())),
		gcs.WithTokenEndpoint(endpoint.URL),
	)

	for range 3 {
		token, err := tokens.Token(context.Background())
		if err != nil {
			t.Fatalf("Token() error = %v, want nil", err)
		}
		if token != "exchanged-token" {
			t.Errorf("Token() = %q, want the exchanged token", token)
		}
	}
	// An hour's token fetched once, not once per object: a backfill puts
	// thousands of requests through this.
	if calls != 1 {
		t.Errorf("exchanges = %d, want 1 — the token is cached until it nears expiry", calls)
	}
}

// A service-account key is the thing this deliberately does not accept. A
// workstation holding one is a laptop holding a service identity, and the error
// has to say so rather than fail somewhere further in as a 401.
func TestUserTokensRefusesAServiceAccountKey(t *testing.T) {
	t.Parallel()

	tokens := gcs.NewUserTokens(gcs.WithCredentialsPath(credentialFile(t, map[string]string{
		"type":         "service_account",
		"client_email": "someone@example-project.iam.gserviceaccount.com",
		"private_key":  "-----BEGIN PRIVATE KEY-----",
	})))

	_, err := tokens.Token(context.Background())
	if !errors.Is(err, gcs.ErrKeyFile) {
		t.Errorf("Token() error = %v, want ErrKeyFile", err)
	}
}

func TestUserTokensSaysHowToFixAMissingCredential(t *testing.T) {
	t.Parallel()

	tokens := gcs.NewUserTokens(gcs.WithCredentialsPath(filepath.Join(t.TempDir(), "absent.json")))

	_, err := tokens.Token(context.Background())
	if err == nil {
		t.Fatal("Token() error = nil, want a refusal")
	}
	// The fix is one command, and this error is the only place anyone will look.
	if !strings.Contains(err.Error(), "gcloud auth application-default login") {
		t.Errorf("error = %q, want it to name the command that fixes it", err)
	}
}

// Google's own reason travels out. invalid_grant is a revoked or expired login
// and means "log in again", which a bare 400 does not.
func TestUserTokensCarriesTheEndpointsReason(t *testing.T) {
	t.Parallel()

	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`))
	}))
	defer endpoint.Close()

	tokens := gcs.NewUserTokens(
		gcs.WithCredentialsPath(credentialFile(t, user())),
		gcs.WithTokenEndpoint(endpoint.URL),
	)

	_, err := tokens.Token(context.Background())
	if err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Errorf("error = %v, want it to carry invalid_grant", err)
	}
}

// A Workspace reauth policy expires the refresh token and Google answers
// invalid_rapt; a revoked login answers invalid_grant. Either is a login to
// redo, not a capability failure, so the error names the command and the
// process exits 4.
func TestUserTokensNamesTheRemedyForAnExpiredLogin(t *testing.T) {
	t.Parallel()

	for _, reason := range []string{"invalid_rapt", "invalid_grant"} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()

			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"reauth related error (` + reason + `)","error_subtype":"` + reason + `"}`))
			}))
			defer endpoint.Close()

			tokens := gcs.NewUserTokens(
				gcs.WithCredentialsPath(credentialFile(t, user())),
				gcs.WithTokenEndpoint(endpoint.URL),
			)

			_, err := tokens.Token(context.Background())
			if !errors.Is(err, gcs.ErrLoginExpired) {
				t.Fatalf("Token() error = %v, want ErrLoginExpired", err)
			}
			if !strings.Contains(err.Error(), "run gcloud auth application-default login") {
				t.Errorf("error = %q, want it to name the remedy", err)
			}
			if !strings.Contains(err.Error(), reason) {
				t.Errorf("error = %q, want it to keep Google's reason", err)
			}
			if got := cli.ExitCode(context.Background(), err); got != cli.ExitDependencyUnavailable {
				t.Errorf("ExitCode = %d, want %d", got, cli.ExitDependencyUnavailable)
			}
		})
	}
}
