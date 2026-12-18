package app

import (
	"strings"
	"testing"
)

// The record counts the prompts a person typed beside every turn, by the
// rule SessionFactsOf counts them: a typed request and a slash command are
// prompts; an agent's message, a task notification, a compaction summary, a
// blank user turn and the assistant's answers are not.
func TestASessionsRecordCountsTheTypedPrompts(t *testing.T) {
	note := strings.Replace(agentTurnsNote, "## user · 2026-11-17 18:12:00 UTC", "## user · 2026-11-17 18:11:30 UTC\n\n   \n\n## user · 2026-11-17 18:12:00 UTC", 1)
	if got := *SessionFactsOf(note).Prompts; got != 2 {
		t.Fatalf("SessionFactsOf counts %d prompts, want 2", got)
	}
	body := showBody(t, Document{Source: "sessions", Title: "Catalogue", Locator: "claude-code/9d0e", Markdown: note})
	for _, want := range []string{
		`<dt>Turns</dt><dd><span class="num">7</span></dd>`,
		`<dt>Prompts</dt><dd><span class="num">2</span></dd>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the record lacks %s:\n%s", want, body)
		}
	}
	if !inOrder(body, "<dt>Turns</dt>", "<dt>Prompts</dt>", "<dt>Size</dt>") {
		t.Errorf("Prompts does not sit between Turns and Size:\n%s", body)
	}
}
