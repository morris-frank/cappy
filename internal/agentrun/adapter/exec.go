// Package adapter implements agentrun's ports against the real filesystem and
// the real process table: the on-disk task queue and task library, the git
// worktree a task is run in, and launching the agent itself. It is the one
// place in internal/agentrun allowed to start a process — see AGENTS.md's
// dependency law.
package adapter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// ExecStarter implements app.ProcessStarter over exec.CommandContext. A
// prompt arrives as a subprocess ARGUMENT or on stdin, never interpolated into
// a command line string — there is no shell involved here at all, so there is
// nothing for shell metacharacters in chat text to reach.
//
// The agent a launch starts is not a shell-out exception: a process that is the
// operation has nothing in-process that could stand in for it.
//
// Nor is `docker exec`, which app.AsOwner puts in front of a saved task's
// launch on the hosted worker, but it names its gap: entering another
// container's namespaces and mounts is the Docker daemon's to do, and its CLI
// is the one client of that API the worker's image carries; the standard
// library speaks no Docker exec stream.
type ExecStarter struct{}

// Start launches argv in workDir, marked as a launch (domain.LaunchEnv) over
// the parent's environment and env's additions. Deliberately not Wait()-ing inline: a
// caller's per-project lock covers the launch attempt, not the agent's whole
// runtime, which is tracked as a running task in agentrun's queue. When
// onDone is non-nil a goroutine calls cmd.Wait and reports the exit error
// through it; Start itself returns as soon as the process has started.
//
// A non-nil stdin is copied by a goroutine of its own through StdinPipe
// rather than set as cmd.Stdin, because Wait waits for exec's own copy and a
// reader that is still open when the process exits would then hold onDone
// back until somebody closed it.
func (ExecStarter) Start(ctx context.Context, workDir string, argv, env []string, stdin io.Reader, stdout, stderr io.Writer, onDone func(error)) error {
	if len(argv) == 0 {
		return fmt.Errorf("harness: refusing to start an empty command")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = workDir
	cmd.Env = append(os.Environ(), append(env, domain.LaunchEnv+"=1")...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	var input io.WriteCloser
	if stdin != nil {
		pipe, err := cmd.StdinPipe()
		if err != nil {
			return fmt.Errorf("harness: stdin for %q: %w", argv[0], err)
		}
		input = pipe
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("harness: launch %q: %w", argv[0], err)
	}
	if input != nil {
		go func() {
			_, _ = io.Copy(input, stdin)
			_ = input.Close()
		}()
	}
	if onDone != nil {
		go func() { onDone(cmd.Wait()) }()
	}
	return nil
}

// childEnv turns a subscription selection into the child's environment.
//
// The entries are ADDITIONS to the parent's: an agent still needs PATH, HOME
// and whatever else it was installed with, so replacing the environment
// wholesale would break every launch to select one variable. A duplicate key
// resolves to the last occurrence — os/exec's own rule — which is what lets a
// selector override the one the operator is already logged in under. No
// entries at all leaves Env nil, which is exec's "inherit everything" and is
// byte-for-byte what a launch did before subscriptions existed.
func childEnv(env []string) []string {
	if len(env) == 0 {
		return nil
	}
	return append(os.Environ(), env...)
}

// ExecRunner implements app.CommandRunner: run to completion, return stdout.
type ExecRunner struct{}

// Run executes argv and returns its stdout. A nonzero exit is an error —
// this layer never turns a failed agent call into an empty answer.
//
// The failure carries what the process wrote to stderr, bounded to its tail.
// That is load-bearing rather than friendly: the caller asks whether the
// failure was a subscription running out of quota, and the only place a CLI
// says so is the sentence it printed on the way out. `exit status 1` answers
// that question wrongly for every kind of failure at once.
func (ExecRunner) Run(ctx context.Context, argv, env []string) ([]byte, error) {
	if len(argv) == 0 {
		return nil, fmt.Errorf("harness: refusing to run an empty command")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = childEnv(env)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return nil, fmt.Errorf("harness: run %q: %w: %s", argv[0], err, lastOf(string(exit.Stderr), stderrWindow))
		}
		return nil, fmt.Errorf("harness: run %q: %w", argv[0], err)
	}
	return out, nil
}

// stderrWindow bounds how much of a failed agent's stderr reaches the error.
// A completion agent that failed on a limit says so in a sentence; one that
// failed on a stack trace should not put the trace in an error somebody reads
// in a chat message.
const stderrWindow = 2 << 10

func lastOf(text string, max int) string {
	text = strings.TrimSpace(text)
	if len(text) <= max {
		return text
	}
	return text[len(text)-max:]
}
