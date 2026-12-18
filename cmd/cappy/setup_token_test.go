package main

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	notificationapp "github.com/morris-frank/cappy/internal/surface/notification/app"
)

// fakeClaude records what setup-token would have run and posted.
type fakeClaude struct {
	ran    []*exec.Cmd
	cards  []notificationapp.Card
	opened []string
}

func (f *fakeClaude) setup(t *testing.T, path string, tty bool) claudeSetup {
	t.Helper()
	c := claudeSetup{
		path: path,
		run:  func(cmd *exec.Cmd) error { f.ran = append(f.ran, cmd); return nil },
		notify: func(_ context.Context, card notificationapp.Card) error {
			f.cards = append(f.cards, card)
			return nil
		},
		workers: func() (workerSet, error) {
			return newWorkerSet(credentialEnv(map[string]string{envWorkerURL: "https://worker.example/"}), nil, "")
		},
		open: func(_ context.Context, page string) error { f.opened = append(f.opened, page); return nil },
	}
	if tty {
		var files [3]*os.File
		for i := range files {
			file, err := os.Create(filepath.Join(t.TempDir(), "tty"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = file.Close() })
			files[i] = file
		}
		c.terminal = &terminalFiles{in: files[0], out: files[1], err: files[2]}
	}
	return c
}

// With a terminal, setup-token runs on the terminal's own three files, so
// no pipe of cappy's ever carries the token.
func TestSetupTokenRunsOnTheTerminalsOwnFiles(t *testing.T) {
	var f fakeClaude
	var out bytes.Buffer
	s := setupIO{out: &out, errOut: &out, token: f.setup(t, "/opt/bin/claude", true)}
	if err := setupClaudeToken(t.Context(), s, bufio.NewReader(strings.NewReader("\n")), true); err != nil {
		t.Fatalf("setupClaudeToken: %v\n%s", err, out.String())
	}
	if len(f.ran) != 1 {
		t.Fatalf("ran %d processes, want 1:\n%s", len(f.ran), out.String())
	}
	cmd, tty := f.ran[0], s.token.terminal
	if got := strings.Join(cmd.Args, " "); cmd.Path != "/opt/bin/claude" || got != "/opt/bin/claude setup-token" {
		t.Errorf("ran %s %q, want claude setup-token", cmd.Path, got)
	}
	if cmd.Stdin != tty.in || cmd.Stdout != tty.out || cmd.Stderr != tty.err {
		t.Errorf("setup-token's files are %v %v %v, not the terminal's", cmd.Stdin, cmd.Stdout, cmd.Stderr)
	}
	if len(f.cards) != 0 {
		t.Errorf("posted %v beside a terminal", f.cards)
	}
	// The token goes from the terminal to the page by the dev's own hand: the
	// opener is handed the active worker's /token and nothing else.
	if len(f.opened) != 1 || f.opened[0] != "https://worker.example/token" {
		t.Errorf("opened %q, want the active worker's /token alone", f.opened)
	}
	if !strings.Contains(out.String(), "paste the token") {
		t.Errorf("never said where to paste the token:\n%s", out.String())
	}
}

func TestSetupTokenRunsNothingWhenDeclined(t *testing.T) {
	var f fakeClaude
	var out bytes.Buffer
	s := setupIO{out: &out, errOut: &out, token: f.setup(t, "/opt/bin/claude", true)}
	if err := setupClaudeToken(t.Context(), s, bufio.NewReader(strings.NewReader("n\n")), true); err != nil {
		t.Fatal(err)
	}
	if len(f.ran)+len(f.opened) != 0 || !strings.Contains(out.String(), "claude setup-token") {
		t.Errorf("a declined offer ran %d or never named the command:\n%s", len(f.ran), out.String())
	}
}

// With no terminal, nothing runs: the command is said as a notification.
func TestSetupTokenWithNoTerminalIsANotification(t *testing.T) {
	var f fakeClaude
	var out bytes.Buffer
	s := setupIO{out: &out, errOut: &out, token: f.setup(t, "/opt/bin/claude", false)}
	if err := setupClaudeToken(t.Context(), s, bufio.NewReader(strings.NewReader("")), true); err != nil {
		t.Fatal(err)
	}
	if len(f.ran) != 0 {
		t.Errorf("ran setup-token with no terminal")
	}
	if len(f.cards) != 1 || !strings.Contains(f.cards[0].Body, "claude setup-token") {
		t.Errorf("posted %v, want one card naming claude setup-token", f.cards)
	}
}

// Off, or with no claude to resolve, the step is a sentence and nothing else.
func TestSetupTokenSkipsWithoutClaudeCode(t *testing.T) {
	for name, c := range map[string]struct {
		path string
		on   bool
	}{"claude-code off": {"/opt/bin/claude", false}, "no claude": {"", true}} {
		t.Run(name, func(t *testing.T) {
			var f fakeClaude
			var out bytes.Buffer
			s := setupIO{out: &out, errOut: &out, token: f.setup(t, c.path, true)}
			if err := setupClaudeToken(t.Context(), s, bufio.NewReader(strings.NewReader("\n")), c.on); err != nil {
				t.Fatal(err)
			}
			if len(f.ran)+len(f.cards) != 0 || !strings.Contains(out.String(), "claude token: skipped") {
				t.Errorf("ran %d, posted %d, said %q", len(f.ran), len(f.cards), out.String())
			}
		})
	}
}
