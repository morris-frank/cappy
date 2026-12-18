package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

// `backlog delete` sends the one id to the worker's backlog-delete row and
// prints the worker's answer, asking nothing first.
func TestBacklogDeleteForgetsTheTaskAndSaysTheWorkersAnswer(t *testing.T) {
	clitest.IsolatedStore(t)
	f := newFakeWorker(t)
	f.answer("backlog-delete", map[string]any{})

	stdout, stderr, code := runCappy(t, f, "backlog", "delete", "fix-transcript-submission")
	if code != cli.ExitOK {
		t.Fatalf("code = %d; stderr = %s", code, stderr)
	}
	if stdout != "done\n" {
		t.Errorf("stdout = %q, want the worker's answer", stdout)
	}
	got := f.calls("backlog-delete")
	if len(got) != 1 || string(got[0].body) != `{"task":"fix-transcript-submission"}`+"\n" {
		t.Errorf("the worker heard %+v, want one backlog-delete of the id", f.heard)
	}
}

// The worker's refusal is the command's error at the contract's code, in the
// worker's words: a task acted on (run, scheduled, done) is a conflict, an
// id the library does not hold a capability failure.
func TestBacklogDeleteSaysTheWorkersRefusalAtItsExitCode(t *testing.T) {
	for _, c := range []struct {
		status int
		words  string
		code   int
	}{
		{http.StatusConflict, "agentrun: the task has been acted on: t1 has been launched", cli.ExitConflict},
		{http.StatusConflict, "agentrun: the task has been acted on: t1 is scheduled; unschedule it first", cli.ExitConflict},
		{http.StatusConflict, "agentrun: the task has been acted on: t1 is done", cli.ExitConflict},
		{http.StatusNotFound, `agentrun: no saved task: "t1"`, cli.ExitCapabilityFailure},
	} {
		clitest.IsolatedStore(t)
		f := newFakeWorker(t)
		f.refuse("backlog-delete", c.status, c.words)

		stdout, stderr, code := runCappy(t, f, "backlog", "delete", "t1")
		if code != c.code {
			t.Errorf("%d %q = exit %d, want %d; stderr = %s", c.status, c.words, code, c.code, stderr)
		}
		if stdout != "" || !strings.Contains(stderr, c.words) {
			t.Errorf("%q: stdout = %q, stderr = %q, want the worker's words on stderr alone", c.words, stdout, stderr)
		}
	}
}

// It takes exactly one task id: none or two is an invalid invocation, and the
// worker hears nothing.
func TestBacklogDeleteTakesExactlyOneTask(t *testing.T) {
	for _, args := range [][]string{{}, {"t1", "t2"}} {
		clitest.IsolatedStore(t)
		f := newFakeWorker(t)
		_, stderr, code := runCappy(t, f, append([]string{"backlog", "delete"}, args...)...)
		if code != cli.ExitInvalidInvocation {
			t.Errorf("backlog delete %q = exit %d, want %d; stderr = %s", args, code, cli.ExitInvalidInvocation, stderr)
		}
		if len(f.heard) != 0 {
			t.Errorf("backlog delete %q reached the worker: %+v", args, f.heard)
		}
	}
}
