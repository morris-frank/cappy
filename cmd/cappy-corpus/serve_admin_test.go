package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/runtime"
)

// Admin mode is a [[roster]] grant's alone, absent as a 404 to anyone else:
// it lists what a purge would remove and writes nothing, then purges and
// blocks only after the confirmation is typed.
func TestServeBehindIAPPurgesForTheCorpusAdminAlone(t *testing.T) {
	t.Setenv(runtime.EnvProfile, "job") // admin is hosted serve's, behind IAP
	_, bobMeeting := seedTeam(t, "[search]\npublic = [\"slack\"]\n\n[[roster]]\nemail = \"Ada@Acme.example\"\nentitlements = [\"corpus-admin\"]\n")
	t.Setenv(envBlocklistPepper, "a test pepper")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	ada, bob := keys.assertion(t, "ada@acme.example"), keys.assertion(t, "bob@acme.example")
	item := url.Values{"item": {bobMeeting}}

	if status, _, _ := pageGet(t, addr, adminPath, bob); status != http.StatusNotFound {
		t.Errorf("bob's admin page = %d, want 404: he holds no grant", status)
	}
	if status, _ := overridePost(t, addr, adminPath+"/purge", item, bob); status != http.StatusNotFound {
		t.Errorf("bob's purge = %d, want 404", status)
	}
	if status, _, body := pageGet(t, addr, adminPath, ada); status != http.StatusOK || !strings.Contains(body, `action="/admin/purge"`) {
		t.Fatalf("ada's admin page = %d, want 200 with the purge form: %s", status, body)
	}

	status, body := overridePost(t, addr, adminPath+"/purge", item, ada)
	if status != http.StatusOK || !strings.Contains(body, "document "+strings.TrimPrefix(bobMeeting, "sha256:")[:12]) {
		t.Fatalf("ada's dry run = %d, want 200 listing bob's meeting: %s", status, body)
	}
	if status, _ := readerGet(t, addr, "/v1/fetch?locator="+bobMeeting, bob); status != http.StatusOK {
		t.Fatalf("after a dry run bob's meeting = %d, want 200: a dry run removes nothing", status)
	}

	item.Set("confirm", "yes")
	if status, _ := overridePost(t, addr, adminPath+"/purge/confirm", item, ada); status != http.StatusBadRequest {
		t.Errorf("a purge confirmed with the wrong word = %d, want 400", status)
	}
	item.Set("confirm", "purge")
	if status, _ := overridePost(t, addr, adminPath+"/purge/confirm", item, bob); status != http.StatusNotFound {
		t.Errorf("bob's confirmed purge = %d, want 404", status)
	}
	if status, body := overridePost(t, addr, adminPath+"/purge/confirm", item, ada); status != http.StatusCreated {
		t.Fatalf("ada's confirmed purge = %d, want 201: %s", status, body)
	}
	if status, _ := readerGet(t, addr, "/v1/fetch?locator="+bobMeeting, bob); status != http.StatusNotFound {
		t.Errorf("after the purge bob's meeting = %d, want 404", status)
	}
}

// The corpus-admin grant reads every meeting, the debugging an operator's
// --operator gave on a workstation; anyone else is still held to the
// attendee rule.
func TestServeBehindIAPLetsTheCorpusAdminReadEveryMeeting(t *testing.T) {
	t.Setenv(runtime.EnvProfile, "job")
	_, bobMeeting := seedTeam(t, "[search]\npublic = [\"slack\"]\n\n[[roster]]\nemail = \"Ada@Acme.example\"\nentitlements = [\"corpus-admin\"]\n")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})

	if status, _ := readerGet(t, addr, "/v1/fetch?locator="+bobMeeting, keys.assertion(t, "ada@acme.example")); status != http.StatusOK {
		t.Errorf("the admin's read of bob's meeting = %d, want 200", status)
	}
	if status, _ := readerGet(t, addr, "/v1/fetch?locator="+bobMeeting, keys.assertion(t, "eve@acme.example")); status != http.StatusNotFound {
		t.Errorf("eve's read of bob's meeting = %d, want 404: she did not attend and holds no grant", status)
	}
}

// The corpus admin's /meetings opens on the meetings they attend, a
// Participant chip they may clear; a reader without the grant opens as before.
func TestServeBehindIAPOpensTheCorpusAdminsMeetingsOnTheirOwn(t *testing.T) {
	t.Setenv(runtime.EnvProfile, "job")
	seedTeam(t, "[search]\npublic = [\"slack\"]\n\n[[roster]]\nemail = \"Ada@Acme.example\"\nentitlements = [\"corpus-admin\"]\n")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})

	const chip = `aria-label="Clear the Participant filter"`
	if status, _, body := pageGet(t, addr, "/meetings", keys.assertion(t, "ada@acme.example")); status != http.StatusOK || !strings.Contains(body, chip) || !strings.Contains(body, "participant=any") {
		t.Errorf("the admin's /meetings = %d without their own participant chip: %s", status, body)
	}
	if status, _, body := pageGet(t, addr, "/meetings", keys.assertion(t, "bob@acme.example")); status != http.StatusOK || strings.Contains(body, chip) {
		t.Errorf("bob's /meetings = %d with a participant chosen for him: %s", status, body)
	}
}
