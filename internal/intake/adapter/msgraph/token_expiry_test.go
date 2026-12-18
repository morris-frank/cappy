package msgraph

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestCachedExpiryIsWallClock is in-package because the defect it pins is
// invisible from outside: an expiry carrying a monotonic reading compares
// correctly in every test that injects a clock, and fails only on a machine
// that suspends mid-run — which is how a whole overnight refresh came back
// with "the token is expired" on every account after the lid closed.
func TestCachedExpiryIsWallClock(t *testing.T) {
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"t","expires_in":3600}`))
	}))
	defer login.Close()

	client := New(Credentials{TenantID: "tenant", Tokens: heldToken{}}, WithLoginURL(login.URL))
	if _, err := client.token(t.Context()); err != nil {
		t.Fatalf("token() error = %v, want nil", err)
	}

	if expiry := client.tokens.expiry; expiry != expiry.Round(0) {
		t.Error("the cached expiry carries a monotonic reading; a suspend would freeze it")
	}
	if client.tokens.expiry.IsZero() {
		t.Fatal("no expiry was recorded")
	}
}

type heldToken struct{}

func (heldToken) Read(context.Context) (string, bool, error) { return "held", true, nil }
func (heldToken) Write(context.Context, string) error        { return nil }
