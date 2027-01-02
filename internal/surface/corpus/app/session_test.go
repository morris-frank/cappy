package app

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

// A prompt's owner is named by the name readable meetings pair with their
// address, as an attendee's is, and by the address where none does.
func TestASessionsPromptsAreNamedByTheOwnersMatchedName(t *testing.T) {
	doc := sessionDoc()
	corpus := &listedCorpus{fakeCorpus: fakeCorpus{docs: []Document{doc}}, listed: []Entry{
		{Source: "teams", Locator: "sha256:aa", Names: map[string]string{"ada@acme.example": "Ada Lovelace"}},
	}}
	page := NewPage(NewAnswers(corpus, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	body := getAs(t, page, "", "/show?locator="+doc.Locator).Body.String()
	if !strings.Contains(body, `<li class="turn turn-person"><div class="turn-head"><span class="turn-who">Ada Lovelace</span>`) {
		t.Errorf("the prompt is not named by the owner's matched name:\n%s", body)
	}
}

// sessionNote is an agent session's note as publish.RenderSession writes it.
const sessionNote = `---
type: note
title: "Nitrate panel review"
sessionId: "3f6c2a1e"
agent: claude-code
model:
  - "claude-opus-5-5"
repository: "mario"
cwd: "/home/operator/code/mario"
branch: "feat/nitrate-panel"
startedAt: 2026-08-04T09:00:00Z
endedAt: 2026-08-04T10:12:30Z
owner: "ada@acme.example"
marioClaim: derived
marioNote: "sha256:fe"
---

<!-- mario:begin -->
# Nitrate panel review

## user · 2026-08-04 09:00:00 UTC

Check the **nitrate** panel against the July trial.

## assistant · 2026-08-04 09:00:07 UTC

Reading the panel first.

- ` + "`Read`" + ` trials/2026-07/nitrate.csv
- ` + "`Bash`" + ` go test ./internal/trial/...

## tool Bash failed · 2026-08-04 09:00:31 UTC

## assistant · 2026-08-04 10:12:30 UTC

The lower block responded only where phosphorus was already low.
<!-- mario:end -->
`

func sessionDoc() Document {
	return Document{Source: "sessions", Title: "Nitrate panel review", Locator: "claude-code/3f6c2a1e", Markdown: sessionNote}
}

// The document listing carries a session's counts and exact boundaries; the
// browser can therefore list every owner without fetching every transcript.
func TestASessionListingCarriesFactsAndTimestamps(t *testing.T) {
	result, err := NewAnswers(&fakeCorpus{docs: []Document{sessionDoc()}}, nil).List(WithReader(t.Context(), "ada@acme.example"), "")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(result.Data)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Reader    string `json:"reader"`
		Documents []struct {
			Participants []string      `json:"participants"`
			StartedAt    string        `json:"startedAt"`
			EndedAt      string        `json:"endedAt"`
			Session      *SessionFacts `json:"session"`
		} `json:"documents"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Reader != "ada@acme.example" {
		t.Errorf("reader = %q, want the verified reader for cache scoping", payload.Reader)
	}
	got := payload.Documents[0]
	if len(got.Participants) != 1 || got.Participants[0] != "ada@acme.example" || got.StartedAt != "2026-08-04T09:00:00Z" || got.EndedAt != "2026-08-04T10:12:30Z" {
		t.Errorf("session listing = %s, want owner and exact timestamps", data)
	}
	if got.Session == nil || got.Session.Turns != 4 || got.Session.UserTurns == nil || *got.Session.UserTurns != 1 || got.Session.Prompts == nil || *got.Session.Prompts != 1 || got.Session.Bytes != len(sessionNote) {
		t.Errorf("session facts = %+v, want four turns, one user turn and one typed prompt", got.Session)
	}
}

// A fetch names the same verified reader as the listing for cache scoping.
func TestASessionFetchNamesTheVerifiedReader(t *testing.T) {
	result, err := NewAnswers(&fakeCorpus{docs: []Document{sessionDoc()}}, nil).Fetch(WithReader(t.Context(), "ada@acme.example"), "claude-code/3f6c2a1e")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(result.Data)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Reader string `json:"reader"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Reader != "ada@acme.example" {
		t.Errorf("reader = %q, want ada@acme.example", payload.Reader)
	}
}

// An index written before user turns were counted stays unknown, not zero.
func TestAnOldSessionFactsRecordKeepsUserTurnsUnknown(t *testing.T) {
	var facts SessionFacts
	if err := json.Unmarshal([]byte(`{"turns":4,"bytes":10}`), &facts); err != nil {
		t.Fatal(err)
	}
	if facts.UserTurns != nil {
		t.Errorf("UserTurns = %d, want nil for an old index", *facts.UserTurns)
	}
}

// A session is dated by when it started, and its row counts its turns
// rather than saying when, which its date column already does.
func TestASessionsRowIsDatedAndCountsItsTurns(t *testing.T) {
	entry := sessionDoc().Entry()
	if entry.Date != "2026-08-04" {
		t.Errorf("Date = %q, want the day it started", entry.Date)
	}
	if got := entry.RowMeta(); got != "4 turns" {
		t.Errorf("RowMeta = %q, want its turns alone", got)
	}
	body := indexBody(t, "/sessions", sessionDoc())
	for _, want := range []string{`<span class="row-title">Nitrate panel review</span>`, `<time class="num" datetime="2026-08-04" title="2026-08-04">`} {
		if !strings.Contains(body, want) {
			t.Errorf("the listing lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, ">undated<") {
		t.Errorf("a session that started is drawn undated:\n%s", body)
	}
}

// The index holds only a document's lead, so the facts counted from its
// whole note ride beside it.
func TestASessionsCountedFactsOutliveItsLead(t *testing.T) {
	doc := sessionDoc()
	doc.Session = SessionFactsOf(doc.Markdown)
	doc.Markdown = Lead(doc.Markdown)
	if got := doc.Entry().RowMeta(); got != "4 turns" {
		t.Errorf("RowMeta over the lead = %q, want the counted turns", got)
	}
}

// A session's page is a conversation: who said each turn and when, its
// words rendered, the tools it called compact, and its facts in the aside,
// none of them under its title.
func TestASessionsPageIsAConversation(t *testing.T) {
	body := showBody(t, sessionDoc())
	head, rest, _ := strings.Cut(body, `<div class="show-main">`)
	_, aside, _ := strings.Cut(rest, `<aside class="lane lane-aside show-side"`)
	for _, want := range []string{
		// Date is when it started alone; how long it ran is its own row.
		`<dt>Date</dt><dd><time class="num" datetime="2026-08-04T09:00:00Z" title="2026-08-04 09:00 UTC">Aug 4` + ofYear(2026) + `, 09:00</time></dd>`,
		`<dt>Duration</dt><dd><span class="num">1 h 12 min</span></dd>`,
		`<dt>Turns</dt><dd><span class="num">4</span></dd>`,
		// A bare directory names no remote, so repository and branch are one plain row.
		`<dt>Repository</dt><dd>mario @ feat/nitrate-panel</dd>`,
		`<dt>Agent</dt><dd><svg class="icon icon-anthropic"`,
		`Claude Code</dd>`,
		`<dt>Model</dt><dd>Claude Opus 5.5</dd>`,
		`<dt>Owner</dt><dd><a href="/sessions?participant=ada%40acme.example">ada@acme.example</a></dd>`,
		// Claude Code resumes a session only from where it ran: an action to copy.
		`<span class="action" role="button" tabindex="0" data-copy="cd /home/operator/code/mario &amp;&amp; claude --resume 3f6c2a1e"`,
	} {
		if !strings.Contains(aside, want) {
			t.Errorf("the session's aside lacks %q:\n%s", want, aside)
		}
	}
	for _, gone := range []string{`class="when-line"`, `class="pills"`} {
		if strings.Contains(head, gone) {
			t.Errorf("the session's head still draws %s:\n%s", gone, head)
		}
	}
	if strings.Contains(aside, `<dt>Locator</dt>`) || strings.Contains(aside, `<dt>sessionId</dt>`) || strings.Contains(aside, `<dt>cwd</dt>`) {
		t.Errorf("the aside draws the session's id twice:\n%s", aside)
	}
	// The record reads what ran, where, whose, which, then when.
	var order []string
	for _, dt := range strings.Split(aside, "<dt>")[1:] {
		label, _, _ := strings.Cut(dt, "</dt>")
		order = append(order, label)
	}
	if got, want := strings.Join(order, ", "), "Source, Agent, Model, Repository, Owner, Session, Date, Duration, Turns, Prompts, Size"; got != want {
		t.Errorf("the record's rows are %s, want %s", got, want)
	}
	for _, want := range []string{
		// The person who typed a prompt is the session's owner, by address
		// where no name is known.
		`<li class="turn turn-person"><div class="turn-head"><span class="turn-who">ada@acme.example</span>`,
		`<h1>Nitrate panel review</h1>`,
		`<span class="turn-who"><svg class="icon icon-anthropic"`,
		`</svg>Claude Opus 5.5</span>`,
		`class="turn turn-person"`,
		`<strong>nitrate</strong>`,
		`class="turn turn-assistant"`,
		`<summary>2 tool calls</summary>`,
		`<code>Read</code> trials/2026-07/nitrate.csv`,
		`class="turn turn-tool"`,
		`Bash failed`,
		`<time datetime="2026-08-04T09:00:07Z"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the session's page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, ">user · ") {
		t.Errorf("the page draws the note's turn headings raw:\n%s", body)
	}
}

// codexNote is a Codex session as publish writes one: the harness's
// instructions first, then a prompt, and calls made one turn each.
const codexNote = `---
type: note
title: "Vault sync"
sessionId: "01a1fe89-6e95-7a91-904c-01b30ffdc352"
agent: codex
model:
  - "gpt-6.2-sol"
repository: "vault"
startedAt: 2026-01-21T14:36:00Z
endedAt: 2026-01-21T14:38:00Z
owner: "mara@acme.example"
marioClaim: derived
---

<!-- mario:begin -->
# Vault sync

## developer · 2026-01-21 14:36:00 UTC

You are Codex, a sandboxed agent.

## developer · 2026-01-21 14:36:00 UTC

Approval policy: never.

## user · 2026-01-21 14:36:01 UTC

# AGENTS.md instructions for /vault

## user · 2026-01-21 14:36:05 UTC

Sync the vault.

## assistant · 2026-01-21 14:37:00 UTC

- ` + "`exec_command`" + ` git status

## assistant · 2026-01-21 14:37:10 UTC

- ` + "`exec_command`" + ` git pull

## assistant · 2026-01-21 14:37:20 UTC

- ` + "`exec_command`" + ` git push

## assistant · 2026-01-21 14:38:00 UTC

Synced.
<!-- mario:end -->
`

func codexDoc() Document {
	return Document{Source: "sessions", Title: "Vault sync", Locator: "codex/01a1fe89-6e95-7a91-904c-01b30ffdc352", Markdown: codexNote}
}

// A Codex session is OpenAI's: its mark and its model head its answers,
// never the bare harness; its id is drawn short and copied whole; and the
// command reopening it is one click from the terminal.
func TestACodexSessionIsBrandedAndResumable(t *testing.T) {
	body := showBody(t, codexDoc())
	const id = "01a1fe89-6e95-7a91-904c-01b30ffdc352"
	for _, want := range []string{
		`<span class="turn-who"><svg class="icon icon-openai"`,
		`</svg>GPT-6.2 Sol</span>`,
		// OpenAI ships Codex under ChatGPT's name and mark.
		`<dt>Agent</dt><dd><svg class="icon icon-openai"`,
		`</svg>ChatGPT Codex</dd>`,
		`<dt>Model</dt><dd>GPT-6.2 Sol</dd>`,
		`<dt>Session</dt><dd><span class="copy id" data-copy="` + id + `"`,
		`<code>0ffdc352</code>`,
		`<dt>Owner</dt><dd><a href="/sessions?participant=mara%40acme.example">mara@acme.example</a></dd>`,
		`data-copy="codex resume ` + id + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the Codex session's page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `class="turn-who">Codex<`) || strings.Contains(body, `</svg>Codex</dd>`) {
		t.Errorf("the page names the bare harness, not ChatGPT:\n%s", body)
	}
}

// Claude Code resumes from the directory a session ran in, quoted where the
// shell would split it; Codex resumes from anywhere.
func TestResumeCommandChangesToTheSessionsDirectory(t *testing.T) {
	for _, c := range []struct{ harness, cwd, want string }{
		{"claude-code", "", "claude --resume x"},
		{"claude-code", "/home/operator/code/mario", "cd /home/operator/code/mario && claude --resume x"},
		{"claude-code", "/home/operator/My Code/it's", `cd '/home/operator/My Code/it'\''s' && claude --resume x`},
		{"codex", "/home/operator/code/mario", "codex resume x"},
	} {
		if got := resumeCommand(c.harness, "x", c.cwd); got != c.want {
			t.Errorf("resumeCommand(%q, x, %q) = %q, want %q", c.harness, c.cwd, got, c.want)
		}
	}
}

// A run of the harness's instructions is one fold, and a run of turns that
// only called tools is one list of every call.
func TestASessionsRunsFoldIntoOne(t *testing.T) {
	body := showBody(t, codexDoc())
	for _, want := range []string{`3 instructions`, `<summary>3 tool calls</summary>`, `<code>exec_command</code> git push`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q:\n%s", want, body)
		}
	}
	if n := strings.Count(body, `<li class="turn `); n != 4 {
		t.Errorf("drew %d turns, want 4: the instructions, the prompt, the calls and the answer", n)
	}
}

func TestModelNamesAreTheirMakers(t *testing.T) {
	for id, want := range map[string]string{
		"gpt-6.2-sol":                "GPT-6.2 Sol",
		"gpt-5-codex":                "GPT-5 Codex",
		"claude-opus-5-5":            "Claude Opus 5.5",
		"claude-sonnet-4-5-20250929": "Claude Sonnet 4.5",
		"o3":                         "o3",
	} {
		if got := modelName(id); got != want {
			t.Errorf("modelName(%q) = %q, want %q", id, got, want)
		}
	}
}

// The sessions listing orders by turns or by size where asked, most first,
// and newest first otherwise.
func TestTheSessionsListingSortsByTurnsAndSize(t *testing.T) {
	newer, larger := sessionDoc(), codexDoc() // 4 turns in August; 8, and more bytes, in January
	for target, first := range map[string]string{
		"/sessions":              newer.Title,
		"/sessions?order=newest": newer.Title,
		"/sessions?order=turns":  larger.Title,
		"/sessions?order=size":   larger.Title,
	} {
		body := indexBody(t, target, newer, larger)
		_, rows, _ := strings.Cut(body, `<ul class="list">`)
		if !strings.HasPrefix(rows[strings.Index(rows, `<span class="row-title">`):], `<span class="row-title">`+first) {
			t.Errorf("%s does not list %q first:\n%s", target, first, rows)
		}
		if !strings.Contains(body, `href="sessions?order=turns"`) || !strings.Contains(body, `href="sessions?order=size"`) {
			t.Errorf("%s offers no order by turns and size:\n%s", target, body)
		}
	}
}

// spawnedDoc is a session another agent started: its one prompt is a
// teammate's message, so nobody typed into it.
func spawnedDoc() Document {
	note := strings.Replace(sessionNote, "Check the **nitrate** panel against the July trial.", "<teammate-message teammate_id=\"team-lead\">\nCheck the panel.\n</teammate-message>", 1)
	note = strings.Replace(note, `title: "Nitrate panel review"`, `title: "Panel check by a teammate"`, 1)
	return Document{Source: "sessions", Title: "Panel check by a teammate", Locator: "claude-code/5b5b5b5b", Markdown: note}
}

// The sessions listing opens on the sessions a person typed into, an agent's
// spawned ones a filter away, and a session whose prompts were never counted
// is kept and said to be uncounted rather than taken for either.
func TestTheSessionsListingOpensOnThoseAPersonTypedInto(t *testing.T) {
	uncounted := sessionDoc()
	uncounted.Title, uncounted.Locator = "Counted before prompts were", "claude-code/7c7c7c7c"
	uncounted.Session = &SessionFacts{Turns: 4, Bytes: 10}
	uncounted.Markdown = strings.Replace(Lead(uncounted.Markdown), `"Nitrate panel review"`, `"Counted before prompts were"`, 1)
	docs := []Document{sessionDoc(), spawnedDoc(), uncounted}

	opened := indexBody(t, "/sessions", docs...)
	for _, want := range []string{">Nitrate panel review<", ">Counted before prompts were<", `<span class="menu-word">Typed by a person</span>`, `<span class="menu-word">Not counted</span>`, `href="sessions?input=any"`} {
		if !strings.Contains(opened, want) {
			t.Errorf("/sessions lacks %q:\n%s", want, opened)
		}
	}
	if strings.Contains(opened, ">Panel check by a teammate<") {
		t.Errorf("/sessions lists a session nobody typed into by default:\n%s", opened)
	}
	if all := indexBody(t, "/sessions?input=any", docs...); !strings.Contains(all, ">Panel check by a teammate<") || !strings.Contains(all, ">Nitrate panel review<") {
		t.Errorf("?input=any does not list every session:\n%s", all)
	}
	if none := indexBody(t, "/sessions?input=none", docs...); !strings.Contains(none, ">Panel check by a teammate<") || strings.Contains(none, ">Nitrate panel review<") {
		t.Errorf("?input=none does not keep the spawned sessions alone:\n%s", none)
	}
	if front := indexBody(t, "/", docs...); !strings.Contains(front, ">Panel check by a teammate<") {
		t.Errorf("the front hides a spawned session it never offered to filter:\n%s", front)
	}
}
