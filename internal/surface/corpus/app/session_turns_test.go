package app

import (
	"strings"
	"testing"
)

// Each marker a harness writes at a user turn's start, in the shape stored
// sessions hold it (names and ids made up), is read as who wrote the turn;
// the words a person typed, a slash command or shell command among them,
// are theirs.
func TestAUserTurnNobodyTypedIsNamedByItsMarker(t *testing.T) {
	for _, c := range []struct{ text, label, typed string }{
		{"Fix the nitrate panel.", "", ""},
		{"Another Claude session sent a message:\n<teammate-message teammate_id=\"ws-alpha\" color=\"yellow\">\n{\"type\":\"idle_notification\",\"from\":\"ws-alpha\",\"idleReason\":\"available\"}\n</teammate-message>", "ws-alpha · idle", ""},
		{"Another Claude session sent a message:\n<teammate-message teammate_id=\"ws-beta\" color=\"cyan\" summary=\"beta workstream final report\">\nDone: 12 entries.\n</teammate-message>", "ws-beta · beta workstream final report", ""},
		{"<teammate-message teammate_id=\"ingest-2\">\n{\"type\":\"shutdown_request\"}\n</teammate-message>", "ingest-2 · shutdown request", ""},
		{"Another Claude session sent a message:\nplain words", "another session", ""},
		{"<cross-session-message from=\"desk\">\nrebase please\n</cross-session-message>", "desk · message", ""},
		{"<agent-message from=\"a1b2c3\">\n[Subagent hand-back] The text below is the final report of a subagent.\n</agent-message>", "subagent · hand-back", ""},
		{"<task-notification>\n<task-id>w1</task-id>\n<status>completed</status>\n<summary>Workflow completed</summary>\n</task-notification>", "task · completed", ""},
		{"<task-notification>\n<task-type>queued-remote-notifications</task-type>\n<summary>4 unread</summary>\n</task-notification>", "task notification", ""},
		{"[SYSTEM NOTIFICATION - NOT USER INPUT] A background task finished.", "system notification", ""},
		{"This session is being continued from a previous conversation that ran out of context. The summary below covers the earlier portion.", "compaction summary", ""},
		{"[Request interrupted by user for tool use]", "interrupted", ""},
		{"<turn_aborted>\nThe user interrupted the turn.\n</turn_aborted>", "interrupted", ""},
		{"<system-reminder>\nThe date changed.\n</system-reminder>", "system reminder", ""},
		{"Base directory for this skill: /skills/obsidian-note\n\n# Obsidian note", "skill expansion", ""},
		{"<local-command-stdout>Copied to clipboard</local-command-stdout>", "command output", ""},
		{"<bash-stdout>ok</bash-stdout><bash-stderr></bash-stderr>", "command output", ""},
		{"<command-message>next</command-message>\n<command-name>/next</command-name>", "", "/next"},
		{"<command-name>/copy</command-name>\n            <command-message>copy</command-message>\n            <command-args>2</command-args>", "", "/copy 2"},
		{"<bash-input>git status</bash-input>", "", "! git status"},
		{"<pasted_content id=\"a1\">\nTraceback (most recent call last):\n</pasted_content id=\"a1\">\n\nwhy?", "", ""},
		{"<environment_context>\n<cwd>/vault</cwd>\n</environment_context>", "Instructions", ""},
		{"# AGENTS.md instructions for /vault", "Instructions", ""},
	} {
		label, typed := userTurn(c.text)
		if label != c.label || typed != c.typed {
			t.Errorf("userTurn(%.50q) = %q, %q; want %q, %q", c.text, label, typed, c.label, c.typed)
		}
	}
}

const agentTurnsNote = `---
type: note
title: "Catalogue"
sessionId: "9d0e"
agent: claude-code
marioClaim: derived
---

<!-- mario:begin -->
# Catalogue

## user · 2026-11-17 18:00:00 UTC

Build the catalogue.

## user · 2026-11-17 18:08:07 UTC

Another Claude session sent a message:
<teammate-message teammate_id="ws-alpha" color="yellow">
{"type":"idle_notification","from":"ws-alpha"}
</teammate-message>

## user · 2026-11-17 18:09:00 UTC

<task-notification>
<status>completed</status>
</task-notification>

## assistant · 2026-11-17 18:10:00 UTC

Both are in.

## user · 2026-11-17 18:11:00 UTC

<command-message>next</command-message>
<command-name>/next</command-name>

## user · 2026-11-17 18:12:00 UTC

This session is being continued from a previous conversation that ran out of context.
<!-- mario:end -->
`

// The person's prompts stand out, a slash command as typed among them, and
// what other agents and the harness sent is folded under who sent it, a
// run of it as one fold.
func TestASessionsAgentMessagesFoldUnderTheirSender(t *testing.T) {
	body := showBody(t, Document{Source: "sessions", Title: "Catalogue", Locator: "claude-code/9d0e", Markdown: agentTurnsNote})
	for _, want := range []string{
		`<li class="turn turn-person"><div class="turn-head"><span class="turn-who">User</span>`,
		`<li class="turn turn-agent"><details><summary class="turn-head"><span class="turn-who">2 agent messages</span>`,
		`<details class="turn-part"><summary class="turn-head"><span class="turn-who">ws-alpha · idle</span>`,
		`<span class="turn-who">task · completed</span>`,
		`<p><code>/next</code></p>`,
		`<span class="turn-who">compaction summary</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s:\n%s", want, body)
		}
	}
	if n := strings.Count(body, `class="turn turn-person"`); n != 2 {
		t.Errorf("drew %d of the person's prompts, want 2: the request and the slash command", n)
	}
	_, conversation, _ := strings.Cut(body, `<ol class="conversation">`)
	if conversation, _, _ = strings.Cut(conversation, `</ol>`); strings.Contains(conversation, "command-name") {
		t.Errorf("the slash command's tags are drawn:\n%s", conversation)
	}
}

// A run of the same model's answers reads as one continuous reply: only its
// first turn names the model, the rest keep their time alone.
func TestAModelsConsecutiveAnswersShareOneHead(t *testing.T) {
	note := `---
type: note
title: "Run"
sessionId: "7a1b"
agent: claude-code
marioClaim: derived
---

<!-- mario:begin -->
# Run

## user · 2026-11-17 18:00:00 UTC

Go.

## assistant · 2026-11-17 18:01:00 UTC

First.

## assistant · 2026-11-17 18:02:00 UTC

Second.

## user · 2026-11-17 18:03:00 UTC

Again.

## assistant · 2026-11-17 18:04:00 UTC

Third.
<!-- mario:end -->
`
	body := showBody(t, Document{Source: "sessions", Title: "Run", Locator: "claude-code/7a1b", Markdown: note})
	if n := strings.Count(body, `class="turn turn-assistant"`); n != 2 {
		t.Errorf("drew %d assistant heads, want 2: one per run", n)
	}
	if n := strings.Count(body, `class="turn turn-assistant turn-more"`); n != 1 {
		t.Errorf("drew %d continued answers, want 1:\n%s", n, body)
	}
}
