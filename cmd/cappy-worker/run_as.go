package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	agentrunadapter "github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
)

// newRunAsCmd is `cappy-worker session start [slot] [-- args…]`. The catalogue says it
// takes at most one argument, and it does: everything after `--` is the
// harness's, not cappy-worker's, so a surplus word before the dash is still exit 2.
// With no slot it takes a subscription's: see pickSlot.
func newRunAsCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "session-start")
	optional := cmd.Args
	cmd.Args = func(cmd *cobra.Command, args []string) error {
		if dash := cmd.ArgsLenAtDash(); dash >= 0 {
			args = args[:dash]
		}
		return optional(cmd, args)
	}
	// The harness takes the terminal over and draws its own frame.
	cmd.Annotations = map[string]string{cli.AnnotationBanner: cli.BannerNone}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if cmd.ArgsLenAtDash() != 0 && len(args) > 0 {
			return runAs(cmd, args[0], args[1:])
		}
		slot, err := pickSlot(cmd)
		if err != nil {
			return err
		}
		return runAs(cmd, slot, args)
	}
	return cmd
}

// pickSlot is the first usable row of the measured subscription rotation, most
// headroom first under the pins. A stored token's entry is its owner's
// alone (credential.go), so it is never picked for a terminal; an
// unmeasured entry stays a candidate because unread is not spent. The choice
// is said on stderr, the harness owning stdout.
func pickSlot(cmd *cobra.Command) (string, error) {
	for _, row := range subscriptionQuotaRows(cmd.Context()) {
		if row.Owner != "" || row.out() {
			continue
		}
		cli.Writef(cmd.ErrOrStderr(), "starting as %s\n", row.Name)
		return row.Name, nil
	}
	return "", cli.NewExitError(exitDependencyUnavailable, fmt.Errorf("no rotation entry is usable: every one is spent, refused or owned; see cappy-worker account show"))
}

// runAs runs the harness of the rotation entry called slot — `claude` under
// CLAUDE_CONFIG_DIR, `codex` under CODEX_HOME — with this terminal's stdin,
// stdout and stderr, and exits as it exits. It writes nothing, copies no
// token, changes no login and records no run: the directory is the login, and
// the variable reaches this one child and no other process.
//
// It runs a process because running that process is the operation: there is
// no library to call in its place, so this is the shell-out's doc comment and
// its whole exception. A child rather than an execve, so the fake harness a
// test puts on PATH can report back; the root context is not handed to it, so
// a Ctrl-C reaches the harness to handle and does not kill it from here.
func runAs(cmd *cobra.Command, slot string, args []string) error {
	e, err := rotationSlot(cmd, slot)
	if err != nil {
		return err
	}
	harness, variable := harnessOf(e)
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, variable+"=") })
	child := exec.Command(harness, args...) //nolint:gosec,noctx // the harness is the operation; see runAs's doc comment.
	child.Env = append(env, variable+"="+e.Dir)
	child.Stdin, child.Stdout, child.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()
	err = child.Run()
	var exited *exec.ExitError
	if errors.As(err, &exited) {
		return cli.NewExitError(exited.ExitCode(), fmt.Errorf("%s exited %d", harness, exited.ExitCode()))
	}
	return err
}

// rotationSlot is the rotation entry called slot. A name the rotation does not
// hold is exit 2, listing the names it does, or saying how to configure one
// where it holds none.
func rotationSlot(cmd *cobra.Command, slot string) (domain.Entry, error) {
	entries := agentrun.Rotation(cmd.Context(), os.Getenv, agentrunadapter.ClaudeProfile{})
	if i := slices.IndexFunc(entries, func(e domain.Entry) bool { return e.Name == slot }); i >= 0 {
		return entries[i], nil
	}
	if len(entries) == 0 {
		return domain.Entry{}, cli.InvalidInvocation(cmd, "the rotation holds no slot %q, nor any: set %s or %s", slot, agentrun.EnvClaudeCredentials, agentrun.EnvCodexCredentials)
	}
	names := make([]string, len(entries))
	for j, e := range entries {
		names[j] = e.Name
	}
	return domain.Entry{}, cli.InvalidInvocation(cmd, "the rotation holds no slot %q; it holds %s", slot, strings.Join(names, ", "))
}

// harnessOf is the program an entry runs and the variable naming its
// directory: codex under CODEX_HOME, and every other entry claude under
// CLAUDE_CONFIG_DIR.
func harnessOf(e domain.Entry) (harness, variable string) {
	if e.Agent == "codex" {
		return "codex", "CODEX_HOME"
	}
	return "claude", "CLAUDE_CONFIG_DIR"
}
