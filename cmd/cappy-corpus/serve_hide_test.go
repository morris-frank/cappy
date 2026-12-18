package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// A reader hides an item from themselves alone: it leaves their listing,
// search, fetch, page and custody listing, while every other reader the rule
// grants it still reads it; nobody hides what they may not read.
func TestServeBehindIAPHidesAnItemForItsReaderAlone(t *testing.T) {
	adaMeeting, bobMeeting := seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	ada, eve := keys.assertion(t, "ada@acme.example"), keys.assertion(t, "eve@acme.example")

	slack := ""
	_, body := readerGet(t, addr, "/v1/documents", ada)
	for _, entry := range body["data"].(map[string]any)["documents"].([]any) {
		if entry := entry.(map[string]any); entry["source"] == "slack" {
			slack = entry["locator"].(string)
		}
	}
	if slack == "" {
		t.Fatalf("ada's listing %v holds no slack message", body)
	}

	if status, said := overridePost(t, addr, "/hide", url.Values{"item": {bobMeeting}}, ada); status != http.StatusNotFound {
		t.Errorf("ada hiding bob's meeting = %d %s, want 404, as reading it is", status, said)
	}
	for _, locator := range []string{adaMeeting, slack} {
		if status, said := overridePost(t, addr, "/hide", url.Values{"item": {locator}}, ada); status != http.StatusCreated {
			t.Fatalf("ada hiding %s = %d %s, want 201", locator, status, said)
		}
	}

	_, body = readerGet(t, addr, "/v1/search?query=nitrogen", ada)
	if got := strings.Join(hitTitles(body), " | "); !strings.Contains(got, "hubspot") || strings.Contains(got, "slack") || strings.Contains(got, "with ada") {
		t.Errorf("ada's hits after hiding = %q, want the hubspot message alone", got)
	}
	for _, locator := range []string{adaMeeting, slack} {
		if status, _ := readerGet(t, addr, "/v1/fetch?locator="+locator, ada); status != http.StatusNotFound {
			t.Errorf("ada fetching hidden %s = %d, want 404", locator, status)
		}
		if status, _, _ := pageGet(t, addr, "/show?locator="+locator, ada); status != http.StatusNotFound {
			t.Errorf("ada's page of hidden %s = %d, want 404", locator, status)
		}
	}
	_, body = readerGet(t, addr, "/v1/custody", ada)
	if documents, _ := body["data"].(map[string]any)["documents"].([]any); len(documents) != 0 {
		t.Errorf("ada's custody still lists %v, her one meeting hidden", documents)
	}

	// Eve reads the public message still: a hide is its reader's alone.
	_, body = readerGet(t, addr, "/v1/search?query=nitrogen", eve)
	if got := hitTitles(body); len(got) != 1 || !strings.HasPrefix(got[0], "slack") {
		t.Errorf("eve's hits = %v, want the public slack message she never hid", got)
	}
}
