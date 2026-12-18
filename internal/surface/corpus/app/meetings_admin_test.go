package app

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// adminMeetings is a corpus an admin reads whole: ada attends two of its
// meetings, cy the third.
func adminMeetings() *Page {
	corpus := &fakeCorpus{docs: []Document{
		meeting("standup", "sha256:aa", "teams", "2026-10-01", "ada@acme.example", "bo@acme.example"),
		meeting("review", "sha256:bb", "onedrive", "2026-10-14", "ada@acme.example"),
		meeting("board", "sha256:cc", "zoom", "2026-10-02", "cy@acme.example"),
	}}
	return NewPage(NewAnswers(corpus, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
}

func getAsAdmin(t *testing.T, page *Page, reader, target string) string {
	t.Helper()
	ctx := WithCorpusAdmin(WithReader(t.Context(), reader))
	rec := httptest.NewRecorder()
	page.Handler().ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, target, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", target, rec.Code)
	}
	return rec.Body.String()
}

// An admin opening /meetings with no filter of their own is drawn only the
// meetings they attend, the participant chip naming them and its × reaching
// every meeting; a month link keeps the default.
func TestMeetingsOpensAnAdminOnTheirOwnMeetings(t *testing.T) {
	for _, target := range []string{"/meetings", "/meetings?month=2026-10"} {
		body := getAsAdmin(t, adminMeetings(), "Ada@Acme.example", target)
		if !strings.Contains(body, ">standup<") || !strings.Contains(body, ">review<") {
			t.Errorf("%s does not draw the admin's own meetings:\n%s", target, body)
		}
		if strings.Contains(body, ">board<") {
			t.Errorf("%s draws a meeting the admin did not attend", target)
		}
		if !inOrder(body, `<ul class="filter-chips" aria-label="Filters">`, `<span class="chip-word">Participant</span>`, `participant=any`, `aria-label="Clear the Participant filter"`) {
			t.Errorf("%s does not draw the default as a removable Participant chip:\n%s", target, body)
		}
	}
	all := getAsAdmin(t, adminMeetings(), "ada@acme.example", "/meetings?participant=any&month=2026-10")
	for _, want := range []string{">standup<", ">review<", ">board<"} {
		if !strings.Contains(all, want) {
			t.Errorf("?participant=any does not draw %s:\n%s", want, all)
		}
	}
	if strings.Contains(all, `<span class="chip-word">Participant</span>`) {
		t.Errorf("?participant=any still draws a Participant chip")
	}
	// The cleared default survives a move to another month.
	if !strings.Contains(all, "participant=any") {
		t.Errorf("?participant=any is not carried on the page's links:\n%s", all)
	}
}

// A participant, or a filter line, the request carries wins over the default.
func TestAnAdminsExplicitFilterWinsOverTheirOwnMeetings(t *testing.T) {
	body := getAsAdmin(t, adminMeetings(), "ada@acme.example", "/meetings?month=2026-10&participant=cy@acme.example")
	if !strings.Contains(body, ">board<") || strings.Contains(body, ">standup<") {
		t.Errorf("an explicit participant does not win:\n%s", body)
	}
	body = getAsAdmin(t, adminMeetings(), "ada@acme.example", "/meetings?month=2026-10&query=source:zoom")
	if !strings.Contains(body, ">board<") {
		t.Errorf("a filter line does not win over the default:\n%s", body)
	}
}

// A reader the context does not mark admin opens /meetings as before: every
// meeting they may read, no participant chosen for them.
func TestMeetingsOpensANonAdminUnchanged(t *testing.T) {
	body := getAs(t, adminMeetings(), "ada@acme.example", "/meetings?month=2026-10").Body.String()
	for _, want := range []string{">standup<", ">review<", ">board<"} {
		if !strings.Contains(body, want) {
			t.Errorf("a non-admin's /meetings does not draw %s:\n%s", want, body)
		}
	}
	if strings.Contains(body, `<span class="chip-word">Participant</span>`) {
		t.Errorf("a non-admin's /meetings is drawn a Participant chip")
	}
}

func TestCorpusAdminFromIsFalseUnlessMarked(t *testing.T) {
	if CorpusAdminFrom(t.Context()) {
		t.Error("an unmarked context reads as admin")
	}
	if !CorpusAdminFrom(WithCorpusAdmin(t.Context())) {
		t.Error("a marked context does not read as admin")
	}
}
