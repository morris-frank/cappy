// Package focus brings a coding-agent session to the front of the desktop.
//
// It is the half of a session pad that makes it worth pressing. What "go to
// that session" means is a fact about the machine rather than about cappy, and
// on this desktop it means two different things: a Claude Code session is a
// pane inside a terminal window, and a Codex session is a thread inside an
// application that already knows how to open one. So this package holds two
// strategies and picks by tool, rather than one mechanism bent to cover both.
//
// Neither strategy is guessed. The iTerm2 one reads the panes' own working
// directories through AppleScript; the Codex one uses the codex:// scheme the
// ChatGPT application registers in its Info.plist, whose threads/ form was read
// out of the shipped bundle rather than assumed, and a Claude session can
// instead be handed to the Claude application through its claude:// scheme,
// read out of that bundle the same way. Which one a harness gets is
// config.toml's [focus], defaulting to exactly that, and a pane nobody has open
// is a new one resuming the session, in iTerm2 or Terminal.app.
//
// A new one never takes over the terminal it was asked from: `cappy launch`
// runs in an iTerm2 hotkey window, and a session typed into that is the board
// gone. Where it opens is [focus]'s one open, OpenPane or OpenWindow, the same
// for every caller, because each is a port over this package and none chooses.
//
// All shell out, osascript and open, because each target is another
// application's: iTerm2 and Terminal.app answer only Apple Events, and a
// registered URL scheme is dispatched by LaunchServices — reaching either
// in-process is cgo against a framework nothing else here links.
package focus

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
	"strings"

	"github.com/morris-frank/cappy/internal/launchpad/app"
)

// Tools this package knows how to reach. A session of any other tool is not an
// error worth inventing a mechanism for -- it is reported as unreachable, which
// is true and says what to fix.
const (
	toolClaude = "claude"
	toolCodex  = "codex"
)

// The strategies a harness can be given in config.toml's [focus]. Any other
// value is the operator's own command template, which is the composition
// root's to run and not this package's.
const (
	ITerm2        = "iterm2"
	Terminal      = "terminal"
	CodexDesktop  = "codex-desktop"
	ClaudeDesktop = "claude-desktop"
)

// Where iTerm2 opens what it opens: a pane split off the window asked from,
// the hotkey window when that is where the board is, or a fresh normal
// window. A window is the default, being the one nothing ephemeral can hide.
const (
	OpenPane   = "pane"
	OpenWindow = "window"
)

// Known reports whether name is a strategy this package runs.
func Known(name string) bool {
	switch name {
	case ITerm2, Terminal, CodexDesktop, ClaudeDesktop:
		return true
	}
	return false
}

// defaults is today's behaviour: a Claude session is an iTerm2 pane, a Codex
// session a thread in the desktop application.
var defaults = map[string]string{toolClaude: ITerm2, toolCodex: CodexDesktop}

// ErrUnreachable is returned for a session this desktop has no way to open. The
// board turns it into a note, so a press still answers rather than failing
// silently. A failed automation -- osascript refused, iTerm2 not scriptable --
// is the runner's error and never this one, because the two are fixed in
// different places.
var ErrUnreachable = errors.New("focus: no way to reach this session on this desktop")

// Runner executes a command. It exists so the strategy choice and the arguments
// are testable without a desktop: everything this package decides is decided
// before the runner is called.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("focus: %s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// Desktop implements app.Focus for the machine cappy is running on.
type Desktop struct {
	run     Runner
	targets map[string]string
	open    string
}

// New builds a Desktop. A nil runner uses the real one; targets names a
// strategy per tool, and a tool it leaves out keeps its default; open is
// OpenPane or OpenWindow, empty being OpenWindow.
func New(r Runner, targets map[string]string, open string) *Desktop {
	if r == nil {
		r = run
	}
	merged := map[string]string{}
	for tool, strategy := range defaults {
		merged[tool] = strategy
	}
	for tool, strategy := range targets {
		merged[tool] = strategy
	}
	if open == "" {
		open = OpenWindow
	}
	return &Desktop{run: r, targets: merged, open: open}
}

// checkOpen refuses an open nobody can act on, before anything runs.
func (d *Desktop) checkOpen() error {
	if d.open != OpenPane && d.open != OpenWindow {
		return fmt.Errorf("focus: [focus] open = %q is neither %q nor %q", d.open, OpenPane, OpenWindow)
	}
	return nil
}

// OpenDir opens a shell in dir where a resumed session would open: in the
// terminal Claude sessions open in, Terminal.app where [focus] says so and
// iTerm2 otherwise.
func (d *Desktop) OpenDir(ctx context.Context, dir string) error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("%w: %s has no iTerm2", ErrUnreachable, runtime.GOOS)
	}
	if dir == "" {
		return fmt.Errorf("%w: no directory to open", ErrUnreachable)
	}
	return d.OpenLine(ctx, "cd "+quote(dir))
}

// OpenLine opens a shell typing line where OpenDir opens one: a session on
// another machine is reached by a line, ssh's, and never found in a pane here.
func (d *Desktop) OpenLine(ctx context.Context, line string) error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("%w: %s has no iTerm2", ErrUnreachable, runtime.GOOS)
	}
	if d.targets[toolClaude] == Terminal {
		_, err := d.run(ctx, "osascript", "-e", terminalScript, line)
		return err
	}
	if err := d.checkOpen(); err != nil {
		return err
	}
	_, err := d.run(ctx, "osascript", "-e", itermScript, "", "", line, d.open)
	return err
}

// Focus implements app.Focus.
func (d *Desktop) Focus(ctx context.Context, s app.Session) error {
	if runtime.GOOS != "darwin" {
		return fmt.Errorf("%w: %s has no iTerm2 or Codex application", ErrUnreachable, runtime.GOOS)
	}
	strategy, ok := d.targets[s.Tool]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnreachable, s.Tool)
	}
	switch strategy {
	case CodexDesktop:
		if s.Tool != toolCodex {
			return fmt.Errorf("%w: %s has no desktop thread", ErrUnreachable, s.Tool)
		}
		return d.codex(ctx, s)
	case ClaudeDesktop:
		if s.Tool != toolClaude {
			return fmt.Errorf("%w: %s has no Claude desktop session", ErrUnreachable, s.Tool)
		}
		return d.claude(ctx, s)
	case ITerm2:
		return d.iterm(ctx, s)
	case Terminal:
		return d.terminal(ctx, s)
	default:
		return fmt.Errorf("%w: %s is no strategy for %s", ErrUnreachable, strategy, s.Tool)
	}
}

// codex hands the thread to the application that owns it.
//
// The id in a Codex rollout header is the thread id, which is what this scheme
// addresses. `open` returning cleanly means the URL was routed and the app was
// brought forward; it does not prove the thread existed, and there is no
// channel back through which it could -- a deep link is a request, not a query.
func (d *Desktop) codex(ctx context.Context, s app.Session) error {
	if s.ID == "" {
		return fmt.Errorf("%w: the session has no thread id", ErrUnreachable)
	}
	_, err := d.run(ctx, "open", "codex://threads/"+s.ID)
	return err
}

// claude hands a session the CLI created to the Claude application.
//
// Read out of Claude.app 2.7032.0's app.asar (2026-09-26): claude://resume
// takes one parameter, session, which must be a UUID -- the CLI's own id -- and
// imports that transcript as the application's local_<id> session, then shows
// it; a second press finds it "already imported" and shows it again. The
// claude://code/continue and needs-input links do not do this: their session
// is `last` or the application's own local_ id, so a CLI id is refused as
// invalid. The import reads the directory from the transcript, and trusts it
// in the application if it was not already.
//
// The gap, as with codex: `open` returning cleanly says the URL was routed,
// not that the import succeeded -- a missing transcript or a signed-out app is
// only in Claude's own log. And nothing stops a message typed there resuming a
// session a terminal is still running; the application starts no agent until
// one is sent, which is the operator's act and not this package's.
func (d *Desktop) claude(ctx context.Context, s app.Session) error {
	if s.ID == "" {
		return fmt.Errorf("%w: the session has no id", ErrUnreachable)
	}
	_, err := d.run(ctx, "open", "claude://resume?session="+url.QueryEscape(s.ID))
	return err
}

// resumeLine is the shell line a new pane types to reopen the session, or ""
// where it has no id or was not measured ended. A hidden iTerm2 hotkey window
// is absent from AppleScript, so a scan can miss a pane that is running the
// session (measured 2026-09-25), and reopening it would be a second agent.
func resumeLine(s app.Session) string {
	if s.ID == "" || !s.Ended {
		return ""
	}
	resume := "claude -r "
	if s.Tool == toolCodex {
		resume = "codex resume "
	} else if s.ConfigDir != "" {
		resume = "CLAUDE_CONFIG_DIR=" + quote(s.ConfigDir) + " " + resume
	}
	return "cd " + quote(s.Dir) + " && " + resume + quote(s.ID)
}

// quote is POSIX single quoting: the line is typed into a shell, and a
// directory is not something to hand a shell unquoted.
func quote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// itermScript finds the pane and selects it, in two passes, and opens a new one
// resuming the session where neither finds it. Handed no job it searches for
// nothing: an ended session has no pane running it, and a directory none.
//
// The first pass wants a pane in the session's directory that is also running
// the tool; the second accepts any pane in that directory. Two passes rather
// than one because several panes routinely share a working directory and only
// one of them is the agent, and because a session whose agent has since exited
// is still worth landing you in the right place. Where two panes are running
// the same tool in the same directory this picks the first, and nothing here
// can do better: the agent does not publish which pane it is in.
//
// The tool is read from `session.commandLine`'s first word as well as
// `session.jobName`, because Claude Code sets its process title to its version:
// measured 2026-09-25, every Claude pane's job name was "2.1.282", so the first
// pass never matched and a press landed on whichever pane was first in the
// directory -- `cappy-corpus launch`, on this desk.
//
// Four things about the shape are load-bearing, all measured against this
// desktop rather than reasoned about:
//
//   - activate, reveal, then wait. A floating hotkey window is not merely
//     absent from the `windows` collection, it is absent from AppleScript
//     entirely while hidden -- `current window` throws. Activating alone did
//     not bring it back once another iTerm2 window had been in front; `reveal
//     hotkey window` on `window 1` did, though the dictionary says it wants a
//     hotkey window, so it is tried and never relied on. The delay is for the
//     reveal animation, without which the scan finds nothing.
//   - `current window` is scanned separately from `windows`, because a hotkey
//     window never appears in the latter. On this machine `count of windows`
//     answered 0 while `current window` held eight panes.
//   - Nothing is collected into a list. A window or tab specifier stored in a
//     list, or concatenated out of `tabs of current window`, loses the context
//     it was resolved against and fails later with "Can't get tab 1" -- so the
//     scan stays inside nested tell blocks and only ever passes a session to a
//     handler.
//   - What opens is a pane split off the current window's session under
//     OpenPane, falling back to a new window, and a new window under
//     OpenWindow, and the line is typed with `write text` into the new shell
//     only: `command` would exec the words without one, and `cd` is a builtin.
//     A split and not a tab: on this desk iTerm2 3.7.1beta1 answered `create
//     tab` in the hotkey window with -10000, or put the tab in a new window.
//     A new window first hides a hotkey window in front: the board's floats,
//     and a window created under it was never seen (2026-10-04).
const itermScript = `on run argv
	global targetPath, targetJob
	set targetPath to item 1 of argv
	set targetJob to item 2 of argv
	set openLine to item 3 of argv
	set openMode to item 4 of argv
	tell application "iTerm2"
		activate
		if targetJob is not "" then
			if my scan() is "ok" then return "ok"
		end if
		if openLine is "" then return "miss"
		if openMode is "pane" then
			try
				tell current session of current window to set s to (split vertically with default profile)
				tell s to write text openLine
				return "opened"
			end try
		end if
		try
			if is hotkey window of current window then hide hotkey window (current window)
		end try
		set w to (create window with default profile)
		tell current session of w to write text openLine
		return "opened"
	end tell
end run

on scan()
	tell application "iTerm2"
		try
			reveal hotkey window (window 1)
		end try
		delay 0.4
		repeat with pass from 1 to 2
			try
				tell current window
					repeat with t in tabs
						repeat with s in sessions of t
							if my matches(s, pass) then
								select t
								select s
								return "ok"
							end if
						end repeat
					end repeat
				end tell
			end try
			repeat with w in windows
				tell w
					repeat with t in tabs
						repeat with s in sessions of t
							if my matches(s, pass) then
								select w
								select t
								select s
								return "ok"
							end if
						end repeat
					end repeat
				end tell
			end repeat
		end repeat
	end tell
	return "miss"
end scan

on matches(s, pass)
	global targetPath, targetJob
	set p to ""
	set j to ""
	set c to ""
	tell application "iTerm2"
		try
			tell s to set p to (get variable named "session.path")
		end try
		try
			tell s to set j to (get variable named "session.jobName")
		end try
		try
			tell s to set c to (get variable named "session.commandLine")
		end try
	end tell
	if p is not targetPath then return false
	if pass is 2 then return true
	return (j is targetJob) or (c is targetJob) or (c starts with (targetJob & " "))
end matches`

// iterm selects the pane the session is running in and brings iTerm2 forward,
// or opens one resuming it.
func (d *Desktop) iterm(ctx context.Context, s app.Session) error {
	if s.Dir == "" {
		return fmt.Errorf("%w: the session has no directory to match a pane by", ErrUnreachable)
	}
	if err := d.checkOpen(); err != nil {
		return err
	}
	job, line := s.Tool, resumeLine(s)
	if line != "" {
		job = ""
	}
	out, err := d.run(ctx, "osascript", "-e", itermScript, s.Dir, job, line, d.open)
	if err != nil {
		return err
	}
	switch strings.TrimSpace(string(out)) {
	case "ok", "opened":
		return nil
	}
	return fmt.Errorf("%w: no iTerm2 pane is in %s, and the session is not one ended with an id to resume", ErrUnreachable, s.Dir)
}

// terminalScript opens a Terminal.app window typing the line. Terminal.app
// publishes no pane's working directory, so there is nothing to find first.
const terminalScript = `on run argv
	tell application "Terminal"
		activate
		do script (item 1 of argv)
	end tell
end run`

// terminal opens a Terminal.app window resuming the session.
func (d *Desktop) terminal(ctx context.Context, s app.Session) error {
	line := resumeLine(s)
	if s.Dir == "" || line == "" {
		return fmt.Errorf("%w: Terminal.app opens only an ended session with a directory and an id", ErrUnreachable)
	}
	_, err := d.run(ctx, "osascript", "-e", terminalScript, line)
	return err
}
