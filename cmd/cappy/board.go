package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/morris-frank/cappy/internal/launchpad/adapter/focus"
	launchpadapp "github.com/morris-frank/cappy/internal/launchpad/app"
	"github.com/morris-frank/cappy/internal/platform/config"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// envFocus overrides how a session is reached.
//
// Unset, the desk uses what it can observe about this desktop: a Claude Code
// session is a terminal pane and is reached by selecting it, a Codex session is
// a thread in an application that registers a URL scheme for exactly that. Both
// are in internal/launchpad/adapter/focus, and both are macOS.
//
// This exists because that inference is a claim about one machine and will be
// wrong on the next one. config.toml's [focus] chooses per harness; this
// template is the escape hatch, and it wins over that when set: explicit
// configuration beats anything the desk worked out for itself.
//
// Placeholders: %d the session's directory, %t the tool, %i the session id.
//
// The operator's own command here is not a shell-out exception: a process that
// is the operation has nothing in-process that could stand in for it.
const envFocus = "CAPPY_LAUNCHPAD_FOCUS"

// focusTarget is one board session as the focus port takes it: the one
// conversion, so the launch's open badge and `cappy open` reach a session by
// the same directory.
func focusTarget(s workspacedomain.AgentSession) launchpadapp.Session {
	// The session's own directory where its store says, because that is the
	// path a pane running it reports, and Path is the checkout above it.
	dir := s.Dir
	if dir == "" {
		dir = s.Path
	}
	return launchpadapp.Session{
		Tool:      s.Agent(),
		ID:        s.SessionID,
		Dir:       dir,
		ConfigDir: s.ConfigDir,
		Ended:     s.Live == workspacedomain.LivenessDead,
	}
}

// focusCommand runs the operator's own command for a session.
type focusCommand struct{ template string }

// focusAction builds what a session press does.
//
// The template wins when it is set, because it is the operator saying what they
// want; otherwise config.toml's [focus] names a strategy or a template per
// harness, and a harness it leaves out gets the desktop adapter's default. It
// is never nil, which changes what a failed press means: it used to be
// "nothing is configured" and is now "this session could not be reached", and
// only the second one is worth telling somebody about.
func focusAction() launchpadapp.Focus {
	if template := strings.TrimSpace(os.Getenv(envFocus)); template != "" {
		return focusCommand{template: template}
	}
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return focusFailed{err: err}
	}
	return focusRoutes(cfg.Focus, nil)
}

// focusRoutes splits [focus] into what the desktop adapter runs and the
// templates the desk runs itself.
func focusRoutes(c config.Focus, r focus.Runner) focusByTool {
	targets := map[string]string{}
	templates := map[string]launchpadapp.Focus{}
	for tool, value := range map[string]string{"claude": c.Claude, "codex": c.Codex} {
		switch value = strings.TrimSpace(value); {
		case value == "":
		case focus.Known(value):
			targets[tool] = value
		default:
			templates[tool] = focusCommand{template: value}
		}
	}
	return focusByTool{desktop: focus.New(r, targets, strings.TrimSpace(c.Open)), templates: templates}
}

// focusByTool runs a harness's template where [focus] gave it one.
type focusByTool struct {
	desktop   *focus.Desktop
	templates map[string]launchpadapp.Focus
}

func (f focusByTool) Focus(ctx context.Context, s launchpadapp.Session) error {
	if t, ok := f.templates[s.Tool]; ok {
		return t.Focus(ctx, s)
	}
	return f.desktop.Focus(ctx, s)
}

// focusFailed answers every press with the config.toml that could not be read,
// rather than guessing a default past a file the operator wrote.
type focusFailed struct{ err error }

func (f focusFailed) Focus(context.Context, launchpadapp.Session) error { return f.err }

// OpenDir is enter's shell, opened by the desktop adapter where [focus]'s open
// says; a template names how to reach a session, and has no answer for it.
func (f focusByTool) OpenDir(ctx context.Context, dir string) error {
	return f.desktop.OpenDir(ctx, dir)
}

func (f focusFailed) OpenDir(context.Context, string) error { return f.err }

// OpenLine is a session on a remote worker, reached by ssh's line in a pane
// the desktop adapter opens where [focus]'s open says.
func (f focusByTool) OpenLine(ctx context.Context, line string) error {
	return f.desktop.OpenLine(ctx, line)
}

func (f focusFailed) OpenLine(context.Context, string) error { return f.err }

func (f focusCommand) Focus(ctx context.Context, s launchpadapp.Session) error {
	line := expandFocus(f.template, s)

	// Through a shell, deliberately: the useful values here are pipelines and
	// osascript one-liners, and an operator writing their own terminal
	// incantation should not have to discover cappy's argument splitting.
	cmd := exec.CommandContext(ctx, "sh", "-c", line)
	cmd.Dir = s.Dir
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("run %q: %w", line, err)
	}
	// Not waited on. The command's job is to raise or open a window and the
	// desk must not block on however long that window then lives.
	go func() { _ = cmd.Wait() }()
	return nil
}

func expandFocus(template string, s launchpadapp.Session) string {
	return strings.NewReplacer("%d", s.Dir, "%t", s.Tool, "%i", s.ID).Replace(template)
}
