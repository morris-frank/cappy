package main

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

// A session's owner shares it with the team from its page: everyone on the
// roster then reads it, nobody off the roster does, nobody but the owner
// shares or unshares it, and an unshare makes it the owner's alone again.
func TestServeBehindIAPSharesASessionWithTheTeam(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n\n[[roster]]\nemail = \"ada@acme.example\"\n\n[[roster]]\nemail = \"operator@example.com\"\n")
	storeSessionAs(t, localfs.New(os.Getenv("CAPPY_DATA_DIR")), intakedomain.SourceKindSessions, "claude-code", "b1", func(a *intakedomain.Association) {
		a.Participants = []intakedomain.Participant{{Handle: "operator@example.com", Role: "sender"}}
	})
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	owner, ada, eve := keys.assertion(t, "operator@example.com"), keys.assertion(t, "ada@acme.example"), keys.assertion(t, "eve@acme.example")

	session := ""
	_, body := readerGet(t, addr, "/v1/documents", owner)
	for _, entry := range body["data"].(map[string]any)["documents"].([]any) {
		if entry := entry.(map[string]any); entry["source"] == "sessions" {
			session = entry["locator"].(string)
		}
	}
	if session == "" {
		t.Fatalf("the owner's listing %v holds no session", body)
	}
	reads := func(who string) bool {
		status, _ := readerGet(t, addr, "/v1/fetch?locator="+url.QueryEscape(session), who)
		return status == http.StatusOK
	}
	if reads(ada) {
		t.Fatal("ada reads the owner's session before it is shared")
	}
	if _, _, page := pageGet(t, addr, "/show?locator="+url.QueryEscape(session), owner); !strings.Contains(page, "Share with team") {
		t.Error("the owner's session page offers no share")
	}
	if status, _ := overridePost(t, addr, "/share", url.Values{"item": {session}, "shared": {"1"}}, ada); status != http.StatusNotFound {
		t.Errorf("ada sharing the owner's session = %d, want 404", status)
	}

	if status, said := overridePost(t, addr, "/share", url.Values{"item": {session}, "shared": {"1"}}, owner); status != http.StatusCreated {
		t.Fatalf("the owner sharing = %d %s, want 201", status, said)
	}
	if !reads(ada) || reads(eve) {
		t.Errorf("after sharing ada reads = %v, eve (off the roster) reads = %v; want true, false", reads(ada), reads(eve))
	}
	if _, _, page := pageGet(t, addr, "/show?locator="+url.QueryEscape(session), ada); strings.Contains(page, `action="/share"`) {
		t.Error("ada's page of the shared session offers its share")
	}
	if status, _ := overridePost(t, addr, "/share", url.Values{"item": {session}, "shared": {"0"}}, ada); status != http.StatusNotFound {
		t.Errorf("ada unsharing the owner's session = %d, want 404", status)
	}

	if status, said := overridePost(t, addr, "/share", url.Values{"item": {session}, "shared": {"0"}}, owner); status != http.StatusCreated {
		t.Fatalf("the owner unsharing = %d %s, want 201", status, said)
	}
	if reads(ada) || !reads(owner) {
		t.Errorf("after unsharing ada reads = %v, the owner reads = %v; want false, true", reads(ada), reads(owner))
	}
}
