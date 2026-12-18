package domain

import (
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// SessionCapture is one capture of one session, as one sidecar holds it. Its
// interchange form is schemas/agent-session-sidecar.schema.json, mapped by
// internal/intake/contract.
type SessionCapture struct {
	agentlog.Identity
	Capture Capture
}

// Capture is what one source recorded about a session: its session file,
// Local.
type Capture struct {
	Source         agentlog.CaptureSource
	HarnessVersion string
	StartedAt      time.Time
	EndedAt        time.Time
	TurnCount      int
	Tokens         agentlog.Usage
	Local          *LocalFile
}

// LocalFile is a session file's own facts and its custody, which no other
// source has.
type LocalFile struct {
	Cwd        string
	ProfileDir string
	// Git is nil where the harness recorded no repository.
	Git *Git
	// ContentHash is the identity of the bytes as held, after redaction.
	ContentHash string
	Redaction   Redaction
	// Supersedes is the content hash of the capture of this same session file
	// held before this one, nil on a session's first capture.
	Supersedes *string
	// Client is what the session file records about the client that started
	// it, nil where it records nothing or the capture predates the field.
	Client *Client
}

// Client is what a session file says about the client that started it,
// verbatim; OriginOf is what reads it. Each field is empty where the harness
// did not record it.
type Client struct {
	// Entrypoint is Claude Code's first user record's entrypoint.
	Entrypoint string
	// Originator and Source are Codex's session_meta's, Source only where it
	// is a string.
	Originator string
	Source     string
	// Subagent is a Codex session_meta source keyed subagent: a thread another
	// thread spawned.
	Subagent bool
}

// SessionOrigin is who started an agent session: a person at a client, cappy
// launching it, or another agent spawning it — or unknown, where no record
// says. It is read from records, never guessed from a path, a prompt or a
// time of day.
type SessionOrigin string

const (
	// SessionPerson is a session the harness says an interactive client
	// started, and cappy's run log does not name.
	SessionPerson SessionOrigin = "person"
	// SessionCappy is a session a cappy run launched: the work loop, a saved
	// task, chat or a board key. A person may have asked cappy to, which the
	// run's member says and this does not.
	SessionCappy SessionOrigin = "mario"
	// SessionSubagent is a session the harness says another agent's thread
	// spawned.
	SessionSubagent SessionOrigin = "subagent"
	// SessionOriginUnknown is a session no record speaks for: a non-interactive
	// client no cappy run names, a capture held before its client was
	// recorded.
	SessionOriginUnknown SessionOrigin = "unknown"
)

// interactive is each client a person drives, by harness, as the session
// files read so far name them. Every other value — Claude Code's sdk-cli,
// which a desk app and `claude -p` both write, and Codex's exec — says
// nothing about who is behind it.
var interactive = map[agentlog.Harness]func(Client) bool{
	agentlog.HarnessClaudeCode: func(c Client) bool {
		return c.Entrypoint == "cli" || c.Entrypoint == "claude-desktop"
	},
	agentlog.HarnessCodex: func(c Client) bool {
		return c.Source == "cli" || c.Source == "vscode"
	},
}

// OriginOf is who started a session of harness, from what its file recorded
// about its client (nil where nothing) and whether a cappy run names it as
// the session it launched. The harness's own subagent mark wins, since a
// spawned thread is not one cappy's run named; then the run log, the only
// record of a launch; then an interactive client.
func OriginOf(harness agentlog.Harness, client *Client, launched bool) SessionOrigin {
	switch {
	case client != nil && client.Subagent:
		return SessionSubagent
	case launched:
		return SessionCappy
	case client != nil && interactive[harness] != nil && interactive[harness](*client):
		return SessionPerson
	default:
		return SessionOriginUnknown
	}
}

// Git is the repository a session recorded; each field is nil where the
// harness did not record it.
type Git struct {
	Branch *string
	Commit *string
	Origin *string
}

// Redaction is what was removed from a session's bytes before they were held.
type Redaction struct {
	Redactor string
	Version  string
	RuleSet  string
	// Findings counts removals per rule id.
	Findings map[string]int
}
