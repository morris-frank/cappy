package hubspot

import (
	"net/http"
	"testing"
)

func TestNewClientDoesNotUseTheUnboundedDefaultClient(t *testing.T) {
	t.Parallel()

	// http.DefaultClient has no timeout of any kind, so a portal that accepted
	// a connection and then never answered would hang a capture forever. Every
	// adapter that leaves the process carries httpx's policy instead.
	if NewClient("token").httpClient == http.DefaultClient {
		t.Error("NewClient() uses http.DefaultClient; it must carry the httpx policy")
	}
}

func TestResolveTokenAcceptsTheEstateName(t *testing.T) {
	t.Setenv("CAPPY_HUBSPOT_TOKEN", "")
	t.Setenv("HUBSPOT_ACCESS_TOKEN", "from-the-estate")

	// The generic name is accepted because the n8n workflow that still reacts
	// to these conversations already exports it, and an operator who has it
	// should not have to learn a second name to run a capture.
	token, err := ResolveToken()
	if err != nil {
		t.Fatalf("ResolveToken: %v", err)
	}
	if token != "from-the-estate" {
		t.Errorf("ResolveToken() = %q, want the value of HUBSPOT_ACCESS_TOKEN", token)
	}
}

func TestResolveTokenPrefersCappyOwnName(t *testing.T) {
	t.Setenv("CAPPY_HUBSPOT_TOKEN", "mario-own")
	t.Setenv("HUBSPOT_ACCESS_TOKEN", "from-the-estate")

	token, err := ResolveToken()
	if err != nil {
		t.Fatalf("ResolveToken: %v", err)
	}
	if token != "mario-own" {
		t.Errorf("ResolveToken() = %q, want the value of CAPPY_HUBSPOT_TOKEN", token)
	}
}
