package adapter_test

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

func TestExecStarterReportsTheProcessExitThroughOnDone(t *testing.T) {
	for _, tc := range []struct {
		program string
		wantErr bool
	}{{"true", false}, {"false", true}} {
		done := make(chan error, 1)
		err := adapter.ExecStarter{}.Start(context.Background(), t.TempDir(), []string{tc.program}, nil, nil, nil, nil, func(e error) { done <- e })
		if err != nil {
			t.Fatalf("Start %s: %v", tc.program, err)
		}
		select {
		case exitErr := <-done:
			if (exitErr != nil) != tc.wantErr {
				t.Fatalf("%s: onDone error = %v, wantErr %v", tc.program, exitErr, tc.wantErr)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: timed out waiting for onDone", tc.program)
		}
	}
}

func TestExecStarterRelaysOutputWhenConfigured(t *testing.T) {
	var stdout bytes.Buffer
	done := make(chan error, 1)
	err := adapter.ExecStarter{}.Start(context.Background(), t.TempDir(), []string{"echo", "hello"}, nil, nil, &stdout, nil, func(e error) { done <- e })
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for onDone")
	}
	if stdout.String() != "hello\n" {
		t.Fatalf("stdout = %q, want the agent's own output relayed through", stdout.String())
	}
}

// A steered session's stdin stays open while the process runs, so a process
// that exits first must still report its exit rather than wait on the reader.
func TestExecStarterFeedsStdinAndReportsAnExitWhileItIsStillOpen(t *testing.T) {
	stdin, feed := io.Pipe()
	defer func() { _ = feed.Close() }()
	var stdout bytes.Buffer
	done := make(chan error, 1)
	err := adapter.ExecStarter{}.Start(context.Background(), t.TempDir(), []string{"head", "-n", "1"}, nil, stdin, &stdout, nil, func(e error) { done <- e })
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	go func() { _, _ = io.WriteString(feed, "first turn\n") }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("onDone waited on a stdin nobody closed")
	}
	if stdout.String() != "first turn\n" {
		t.Fatalf("stdout = %q, want what was written to stdin", stdout.String())
	}
}

func TestExecRunnerReturnsStdoutAndReportsANonzeroExit(t *testing.T) {
	out, err := (adapter.ExecRunner{}).Run(context.Background(), []string{"echo", `{"project":"atlas"}`}, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(out) != `{"project":"atlas"}`+"\n" {
		t.Fatalf("stdout = %q, want the answer unmodified", out)
	}
	if _, err := (adapter.ExecRunner{}).Run(context.Background(), []string{"false"}, nil); err == nil {
		t.Fatal("expected an error: a failed agent call must never look like an empty answer")
	}
}

// The subscription selector has to reach the child, and it has to reach it as
// an ADDITION: an agent launched with only CLAUDE_CONFIG_DIR set has no PATH
// and no HOME, which fails in a way that looks nothing like a credential
// problem. Both halves are asserted here because only one of them errors.
func TestExecStarterAddsTheCredentialToTheInheritedEnvironment(t *testing.T) {
	t.Setenv("CAPPY_TEST_INHERITED", "kept")
	var stdout bytes.Buffer
	done := make(chan error, 1)
	err := adapter.ExecStarter{}.Start(
		context.Background(), t.TempDir(),
		[]string{"sh", "-c", `printf '%s %s' "$CLAUDE_CONFIG_DIR" "$CAPPY_TEST_INHERITED"`},
		[]string{"CLAUDE_CONFIG_DIR=/home/op/.claude-business"},
		nil, &stdout, nil, func(e error) { done <- e },
	)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	select {
	case exitErr := <-done:
		if exitErr != nil {
			t.Fatalf("exit: %v", exitErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for onDone")
	}
	if got := stdout.String(); got != "/home/op/.claude-business kept" {
		t.Fatalf("child saw %q, want the selector applied over an inherited environment", got)
	}
}

// `exit status 1` answers "was this a limit?" wrongly for every kind of
// failure at once, and the rotation asks exactly that question of this error.
func TestExecRunnerPutsTheFailedAgentsStderrInTheError(t *testing.T) {
	_, err := (adapter.ExecRunner{}).Run(
		context.Background(),
		[]string{"sh", "-c", `echo "Claude usage limit reached." >&2; exit 1`}, nil,
	)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "Claude usage limit reached.") {
		t.Fatalf("error = %q, want it to carry what the agent said on its way out", err)
	}
}

// Every launch carries the mark, a launch with no subscription selected
// included: it is what saves the agent's own `backlog add` as the loop's.
func TestExecStarterMarksTheLaunch(t *testing.T) {
	var stdout bytes.Buffer
	done := make(chan error, 1)
	err := adapter.ExecStarter{}.Start(context.Background(), t.TempDir(),
		[]string{"sh", "-c", `printf '%s' "$` + domain.LaunchEnv + `"`}, nil, nil, &stdout, nil, func(e error) { done <- e })
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	select {
	case exitErr := <-done:
		if exitErr != nil {
			t.Fatalf("exit: %v", exitErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for onDone")
	}
	if stdout.String() == "" {
		t.Fatalf("the agent saw no %s", domain.LaunchEnv)
	}
}
