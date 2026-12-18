// Package app is what the desk shares with the Launchpad board that used to
// live here: the session a focus reaches, the triggers that reach a catalogued
// operation, the dictation and explain ports, the worker switch's reading and
// the quota readings the worker's board row carries.
//
// The board itself, its controls and its device adapters live in the private
// repository morris-frank/launchpad-status-grid, which reads the worker's board
// API; nothing here draws a pad.
package app

import "context"

// Session is one local coding-agent session, as a focus reaches it.
type Session struct {
	// Tool is the agent that owns the session, lowercase: "claude", "codex".
	Tool string
	// ID is the agent's own identifier for the session, which is what lets a
	// focus act on this one rather than on whatever is newest.
	ID string
	// Dir is the working directory the session was started in.
	Dir string
	// ConfigDir is the CLAUDE_CONFIG_DIR holding the session, empty for the
	// default: resumed under another, claude finds no such session.
	ConfigDir string
	// Ended is true only where the process behind the session was measured
	// gone. A focus may reopen an ended session; one running or unmeasured is
	// never reopened, because two agents in one session is a second writer.
	Ended bool
}

// Focus brings a session's terminal forward.
type Focus interface {
	Focus(ctx context.Context, s Session) error
}
