package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/surface/notification/adapter/usernotifications"
	notificationapp "github.com/morris-frank/cappy/internal/surface/notification/app"
)

// claudeSetup is what the claude-code token step needs: claude's path, ""
// where none resolves; the terminal setup runs on, nil where there is none;
// how a process runs; how a card is posted, nil with no notification
// centre; the workers whose active one's /token page takes the token; and
// how that page is opened in the browser.
type claudeSetup struct {
	path     string
	terminal *terminalFiles
	run      func(*exec.Cmd) error
	notify   func(context.Context, notificationapp.Card) error
	workers  func() (workerSet, error)
	open     func(context.Context, string) error
}

// terminalFiles are the three files of the terminal setup was started on.
type terminalFiles struct{ in, out, err *os.File }

func newClaudeSetup(cmd *cobra.Command) claudeSetup {
	c := claudeSetup{run: (*exec.Cmd).Run, workers: func() (workerSet, error) { return loadWorkerSet(os.Getenv) }, open: openAudio}
	if path, err := exec.LookPath("claude"); err == nil {
		c.path = path
	}
	in, inOK := cmd.InOrStdin().(*os.File)
	out, outOK := cmd.OutOrStdout().(*os.File)
	errOut, errOK := cmd.ErrOrStderr().(*os.File)
	if inOK && outOK && errOK && isTerminal(in) && isTerminal(out) && isTerminal(errOut) {
		c.terminal = &terminalFiles{in: in, out: out, err: errOut}
	}
	if poster, err := usernotifications.New(); err == nil {
		c.notify = poster.Post
	}
	return c
}

// setupClaudeToken offers `claude setup-token`, Claude Code's own sign-in
// for a long-lived token. Its gap: the token is minted by Anthropic's OAuth
// flow inside the claude CLI, which no API of cappy's reproduces, so the
// process is the operation. It runs on the terminal's own three files, so
// cappy never reads, captures or stores the token and no pipe of cappy's
// carries it; with no terminal it runs nothing and says the command instead.
func setupClaudeToken(ctx context.Context, s setupIO, answers *bufio.Reader, on bool) error {
	const line = "claude setup-token"
	c := s.token
	switch {
	case !on:
		cli.Writef(s.out, "claude token: skipped, since claude-code is left out\n")
		return nil
	case c.path == "":
		cli.Writef(s.out, "claude token: skipped, since no claude is on PATH\n")
		return nil
	case c.terminal == nil:
		cli.Writef(s.out, "claude token: no terminal to sign in on; run `%s` in one\n", line)
		if c.notify != nil {
			card := notificationapp.Card{Title: "Cappy setup", Body: "Run `" + line + "` in a terminal to sign Claude Code in."}
			if err := c.notify(ctx, card); err != nil {
				cli.Writef(s.out, "claude token: the notification could not be posted: %v\n", err)
			}
		}
		return nil
	case !ask(s, answers, "Sign Claude Code in with `"+line+"`?", true):
		cli.Writef(s.out, "claude token: not set up; `%s` does it whenever you like\n", line)
		return nil
	}
	run := exec.CommandContext(ctx, c.path, "setup-token") //nolint:gosec // claude as PATH resolved it, run on the dev's own terminal
	run.Stdin, run.Stdout, run.Stderr = c.terminal.in, c.terminal.out, c.terminal.err
	if err := c.run(run); err != nil {
		cli.Writef(s.out, "claude token: `%s` failed: %v; run it again whenever you like\n", line, err)
		return nil
	}
	cli.Writef(s.out, "claude token: set up by claude itself; cappy kept none of it\n")
	openTokenPage(ctx, s)
	return nil
}

// openTokenPage opens the active worker's /token page, where the dev pastes
// the token setup-token printed: it travels from their clipboard to the
// worker in their browser, never through cappy, which holds no credential of
// cappy's. A page that cannot be opened is said, with its address.
func openTokenPage(ctx context.Context, s setupIO) {
	set, err := s.token.workers()
	if err != nil {
		cli.Writef(s.out, "claude token: no worker to paste it into: %v\n", err)
		return
	}
	page := set.active().base.JoinPath("token").String()
	if err := s.token.open(ctx, page); err != nil {
		cli.Writef(s.out, "claude token: could not open %s (%v); open it and paste the token there\n", page, err)
		return
	}
	cli.Writef(s.out, "claude token: paste the token claude printed into %s, now open in your browser\n", page)
}
