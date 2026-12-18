package app

import (
	"bytes"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// A context pack is the selected items' Markdown downloads in one file, each
// under a header naming its source, title, link and provenance, over what the
// reader may read alone: an id the corpus does not answer them — unknown or
// MayRead's refusal, one answer by design — is listed as skipped, never dropped.
func TestTheContextPackBundlesWhatTheReaderMayReadAndListsTheRest(t *testing.T) {
	page := dashboardPage(nil)
	rec := getAs(t, page, "ada@acme.example", "/pack?locator=sha256:aa&locator=sha256:cc&locator=sha256:bb&locator=sha256:zz&locator=sha256:aa")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d:\n%s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/markdown; charset=utf-8" {
		t.Errorf("Content-Type %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, `attachment; filename="context-pack-`) || !strings.HasSuffix(got, `.md"`) {
		t.Errorf("Content-Disposition %q", got)
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, "# Context pack\n\n2 items, 2 skipped") {
		t.Errorf("the pack does not open with its count:\n%s", body)
	}
	for _, want := range []string{
		"- `sha256:cc`: not found, or not yours to read\n",
		"- `sha256:zz`: not found, or not yours to read\n",
		// No record holds its provenance: the line is left out, never filled.
		"## standup\n\n- Source: teams\n- Link: http://example.com/show?locator=sha256%3Aaa\n\nsoil standup\n",
		"\n\nsoil standup\n",
		"## review\n",
		"\n\nsoil review\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the pack lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "Provenance:") {
		t.Errorf("the pack writes a provenance line no record holds:\n%s", body)
	}
	if strings.Contains(body, "soil board") {
		t.Errorf("the pack carries a meeting ada may not read:\n%s", body)
	}
	if strings.Count(body, "## standup") != 1 || strings.Index(body, "## standup") > strings.Index(body, "## review") {
		t.Errorf("the pack does not hold each item once, in the order asked:\n%s", body)
	}
	if rec := getAs(t, page, "ada@acme.example", "/pack"); rec.Code != http.StatusBadRequest {
		t.Errorf("an empty pack answers %d, want 400", rec.Code)
	}
}

// One item is counted as one, not as "1 items".
func TestTheContextPackCountsOneItemInTheSingular(t *testing.T) {
	body := getAs(t, dashboardPage(nil), "ada@acme.example", "/pack?locator=sha256:aa").Body.String()
	if !strings.HasPrefix(body, "# Context pack\n\n1 item, 0 skipped") {
		t.Errorf("the pack miscounts one item:\n%s", body)
	}
}

// Every listed row carries the checkbox that selects it, and the shown item a
// Select toggle among its actions, both drawn only once page.js keeps the
// selection; the header holds the pack's link, drawn once something is picked.
func TestSelectionIsDrawnForTheScriptToReveal(t *testing.T) {
	page := dashboardPage(nil)
	body := getAs(t, page, "ada@acme.example", "/").Body.String()
	if !strings.Contains(body, `</a><input class="pick" type="checkbox" value="sha256:aa" aria-label="Select standup"></li>`) {
		t.Errorf("a row lacks its pick:\n%s", body)
	}
	header := between(body, `<header class="shell-header">`, `</header>`)
	if !strings.Contains(header, `<span class="pack"><a class="control pack-get" href="pack" download>Context pack · <span class="num pack-count">0</span></a><button class="control control-secondary pack-clear" type="button" aria-label="Clear the selection">×</button></span>`) {
		t.Errorf("the header lacks the pack:\n%s", header)
	}
	shown := getAs(t, page, "ada@acme.example", "/show?locator=sha256:aa").Body.String()
	if !strings.Contains(between(shown, `<section class="actions chrome" aria-label="Actions">`, "</section>"), `<button class="action pick-open" type="button" value="sha256:aa" aria-pressed="false" data-key="x" title="Select for a pack (x)"><svg`) {
		t.Errorf("the shown item lacks its Select toggle:\n%s", shown)
	}
	for _, want := range []string{":root:not([data-picks]) .pick,:root:not([data-picks]) .pick-open,:root:not([data-picked]) .shell-header .pack{display:none}"} {
		if !strings.Contains(body, want) {
			t.Errorf("the sheet lacks %q", want)
		}
	}
	for _, want := range []string{"localStorage", `".pick"`, `"pack?"`, `"data-picks"`} {
		if !strings.Contains(servedScript(t), want) {
			t.Errorf("page.js lacks %q", want)
		}
	}
}

// Every list a reader picks from carries the same pick: the agenda's meeting
// rows and a search's hits too, each valued by the locator /pack reads.
func TestAgendaRowsAndSearchHitsCarryThePick(t *testing.T) {
	page := dashboardPage(nil)
	agenda := getAs(t, page, "ada@acme.example", "/meetings?month=2026-10").Body.String()
	if !strings.Contains(agenda, `</a><input class="pick" type="checkbox" value="sha256:aa" aria-label="Select standup"></li>`) {
		t.Errorf("an agenda row lacks its pick:\n%s", agenda)
	}
	hits := getAs(t, page, "ada@acme.example", "/?query=soil").Body.String()
	if !strings.Contains(hits, `</a><input class="pick" type="checkbox" value="sha256:aa" aria-label="Select standup"><p class="excerpt`) {
		t.Errorf("a hit lacks its pick:\n%s", hits)
	}
}

// The pack names a claim in the page's words, never its stored kind.
func TestThePackNamesProvenanceInThePagesWords(t *testing.T) {
	got := packProvenance(Document{Metadata: &Metadata{Claim: provenance.Derived, Inputs: []string{"sha256:in"}}})
	if got != "computed, from sha256:in" {
		t.Errorf("provenance reads %q", got)
	}
}

// An undated meeting's row counts its attendees as the agenda's does: the
// people mark and a number, never the words.
func TestAnUndatedMeetingRowCountsItsAttendeesShort(t *testing.T) {
	listed := []Entry{{Source: "teams", Title: "sync", Locator: "sha256:aa", Participants: []string{"ada@acme.example", "bo@acme.example", "cy@acme.example", "di@acme.example"}}}
	page := NewPage(NewAnswers(&listedCorpus{listed: listed}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	body := getAs(t, page, "", "/undated").Body.String()
	if !strings.Contains(body, `<span class="row-meta row-count" title="4 attendees"><svg`) || strings.Contains(body, "4 attendees<") {
		t.Errorf("the undated row does not count its attendees short:\n%s", body)
	}
}
