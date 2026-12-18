package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/surface/notification/adapter/usernotifications"
	notificationapp "github.com/morris-frank/cappy/internal/surface/notification/app"
)

// bareOpen is what a bare cappy does.
type bareOpen int

const (
	// openLaunch is the board, at a terminal or as a bare executable.
	openLaunch bareOpen = iota
	// openSetup is Cappy.app opened from Finder before it was ever set up:
	// opening the app is then the consent `cappy setup` and `cappy install`
	// would ask for.
	openSetup
	// openDesk is Cappy.app opened from Finder with the desk installed: the
	// menu's Quit booted its agent out, and opening the app is how a Mac
	// starts it again. The board needs a terminal it does not have, so
	// opening launch there did nothing at all (2026-10-19).
	openDesk
)

// opens decides a bare cappy from its executable, whether a terminal is
// attached, and whether the desk's plist exists.
func opens(exe string, terminal bool, plist string) bareOpen {
	if !inBundle(exe) || terminal {
		return openLaunch
	}
	if _, err := os.Stat(plist); errors.Is(err, os.ErrNotExist) {
		return openSetup
	}
	return openDesk
}

// startDesk loads the installed desk agent, or, when it is loaded already,
// starts it if it is not running; the agent's KeepAlive does the rest.
func startDesk(ctx context.Context, plist string) error {
	domain := "gui/" + strconv.Itoa(os.Getuid())
	if err := launchctl(ctx, "bootstrap", domain, plist); err == nil {
		return nil
	}
	return launchctl(ctx, "kickstart", domain+"/"+deskLabel)
}

// firstOpenStep is one step of first-open setup: what it is called on its
// cards, and the step, saying what it did to out.
type firstOpenStep struct {
	name string
	run  func(ctx context.Context, out io.Writer) error
}

// firstOpen runs each step in order, posting every line a step says as a
// card, and a refusal as one before stopping: with no terminal, a stderr line
// is one nobody reads. Setup itself is not one of them: openSetupTerminal
// hands it to a Terminal window, where its questions can be answered.
func firstOpen(ctx context.Context, steps []firstOpenStep, post func(context.Context, notificationapp.Card) error) error {
	for _, s := range steps {
		if err := s.run(ctx, cardWriter{ctx: ctx, step: s.name, post: post}); err != nil {
			card := notificationapp.Card{Title: "Cappy setup stopped", Subtitle: s.name, Body: err.Error()}
			if perr := post(ctx, card); perr != nil {
				slog.WarnContext(ctx, "first open: the refusal could not be posted", "step", s.name, "err", perr)
			}
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}
	return nil
}

// cardWriter posts each line written to it as a card under its step.
type cardWriter struct {
	ctx  context.Context
	step string
	post func(context.Context, notificationapp.Card) error
}

func (w cardWriter) Write(p []byte) (int, error) {
	for line := range strings.SplitSeq(strings.TrimSpace(string(p)), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		if err := w.post(w.ctx, notificationapp.Card{Title: "Cappy setup", Subtitle: w.step, Body: line}); err != nil {
			slog.WarnContext(w.ctx, "first open: a step's line could not be posted", "step", w.step, "line", line, "err", err)
		}
	}
	return len(p), nil
}

// localFirstOpen is first-open setup on this Mac: the move into
// ~/Applications first, since it re-execs and everything after it would run
// twice; then `cappy setup` in a Terminal window, where its progress, its
// questions and the browser sign-in are seen and answered.
func localFirstOpen(cmd *cobra.Command) error {
	ctx := cmd.Context()
	post := func(ctx context.Context, c notificationapp.Card) error {
		slog.InfoContext(ctx, "first open", "step", c.Subtitle, "said", c.Body)
		return nil
	}
	if poster, err := usernotifications.New(); err == nil {
		post = poster.Post
	} else {
		slog.WarnContext(ctx, "first open: no notification centre; the steps are logged only", "err", err)
	}
	steps := []firstOpenStep{
		{"Install into ~/Applications", func(_ context.Context, out io.Writer) error { return setupBundle(out) }},
		{"Open setup in Terminal", func(ctx context.Context, _ io.Writer) error { return openSetupTerminal(ctx) }},
	}
	return firstOpen(ctx, steps, post)
}

// openSetupTerminal opens Terminal on a .command running this executable's
// setup. The window stays until return is pressed, so its last lines are read.
func openSetupTerminal(ctx context.Context) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "cappy-setup-*.command")
	if err != nil {
		return err
	}
	if _, err := f.WriteString(setupScript(exe)); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(f.Name(), 0o700); err != nil {
		return err
	}
	return exec.CommandContext(ctx, "open", "-a", "Terminal", f.Name()).Run()
}

// bareOpens is opens for this process, with the desk plist it read.
func bareOpens(cmd *cobra.Command) (bareOpen, string) {
	exe, err := os.Executable()
	if err != nil {
		return openLaunch, ""
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return openLaunch, ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return openLaunch, ""
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", deskLabel+".plist")
	return opens(exe, isTerminalFile(cmd.InOrStdin()) || isTerminal(cmd.OutOrStdout()), plist), plist
}

// isTerminalFile is isTerminal for a stream read rather than written.
func isTerminalFile(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && isTerminal(f)
}

// setupScript is the .command openSetupTerminal writes: exe's setup, then a
// wait for return.
func setupScript(exe string) string {
	quoted := "'" + strings.ReplaceAll(exe, "'", `'\''`) + "'"
	return "#!/bin/bash\nclear\n" + quoted + " setup\n" +
		"echo\nread -r -p 'Cappy setup is done. Press return to close this window. '\n"
}
