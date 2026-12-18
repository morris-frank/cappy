package app

import (
	"strings"
	"testing"
)

// A session's row on /sessions leads with its harness maker's mark, titled
// by the harness's name; one whose harness cappy knows no mark of keeps the
// sessions glyph rather than a guessed mark.
func TestASessionRowLeadsWithItsHarnessMark(t *testing.T) {
	claude := Entry{Source: "sessions", Title: "Panel check", Locator: "claude-code/1", Date: "2026-11-22"}
	codex := Entry{Source: "sessions", Title: "Vault sync", Locator: "codex/2", Date: "2026-11-21"}
	other := Entry{Source: "sessions", Title: "Elsewhere", Locator: "aider/3", Date: "2026-11-20"}
	body := listingOf(t, "/sessions", claude, codex, other)
	for title, want := range map[string]string{
		"Panel check": `<span class="row-lead" title="Claude Code"><svg class="icon icon-anthropic"`,
		"Vault sync":  `<span class="row-lead" title="ChatGPT Codex"><svg class="icon icon-openai"`,
		"Elsewhere":   `<span class="row-lead" title="sessions">`,
	} {
		row := rowOf(t, body, title)
		if !strings.Contains(row, want) {
			t.Errorf("%s's row lacks %q:\n%s", title, want, row)
		}
	}
	if row := rowOf(t, body, "Elsewhere"); strings.Contains(row, "icon-anthropic") || strings.Contains(row, "icon-openai") {
		t.Errorf("an unknown harness's row draws a guessed mark:\n%s", row)
	}
}

// A sessions listing whose harnesses cappy knows no mark of draws as it
// did, and no other source's row bears a harness mark.
func TestOnlyAKnownHarnessMarksARow(t *testing.T) {
	if got := (Entry{Source: "sessions", Locator: "aider/3"}).Mark(); got != "" {
		t.Errorf("an unknown harness's mark = %q, want none", got)
	}
	if got := (Entry{Source: "sessions", Locator: "sessions/a"}).Mark(); got != "" {
		t.Errorf("a locator naming no harness's mark = %q, want none", got)
	}
	if got := (Entry{Source: "slack", Locator: "claude-code/1"}).Mark(); got != "" {
		t.Errorf("a non-session's mark = %q, want none", got)
	}
	body := listingOf(t, "/sessions", Entry{Source: "sessions", Title: "Elsewhere", Locator: "aider/3"}, Entry{Source: "sessions", Title: "Again", Locator: "aider/4"})
	if strings.Contains(body, `class="row-lead"`) {
		t.Errorf("a listing of one kind and no marks leads its rows:\n%s", rowOf(t, body, "Elsewhere"))
	}
}

// rowOf is the listing row titled title.
func rowOf(t *testing.T, body, title string) string {
	t.Helper()
	for _, row := range strings.Split(body, "<li>") {
		if strings.HasPrefix(row, `<a class="row"`) && strings.Contains(row, `<span class="row-title">`+title+"<") {
			return row
		}
	}
	t.Fatalf("no row titled %q:\n%s", title, body)
	return ""
}
