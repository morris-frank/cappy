package main

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The cockpit's overview is one launch through agentrun, in the workspace
// root and under a read-only allowlist, whose end hands the board the
// interactive session it can be resumed in.
func TestTheOverviewLaunchesReadOnlyAndHandsBackItsSession(t *testing.T) {
	dataRoot(t, "")
	workspace := loopWorkspace(t, "")
	starter := &fakeStarter{}
	withFakeAgent(t, starter)

	s, err := newReviewStarter(context.Background())
	if err != nil {
		t.Fatalf("newReviewStarter: %v", err)
	}
	var session *exec.Cmd
	var turnErr error
	if err := s.Overview(func(c *exec.Cmd, err error) { session, turnErr = c, err }); err != nil {
		t.Fatalf("Overview: %v", err)
	}
	s.Stop()

	if starter.workDir != workspace {
		t.Errorf("ran in %q, want the workspace root %q", starter.workDir, workspace)
	}
	if i := slices.IndexFunc(starter.argv, func(a string) bool { return strings.HasPrefix(a, "--allowedTools=") }); i < 0 || strings.Contains(starter.argv[i], "Write") || strings.Contains(starter.argv[i], "Edit") {
		t.Errorf("the overview is not read-only: %q", starter.argv)
	}
	if prompt := starter.prompt; !strings.Contains(prompt, "blocked") || !strings.Contains(prompt, "time remaining") {
		t.Errorf("the prompt does not ask for the overview: %q", prompt)
	}
	if turnErr != nil {
		t.Fatalf("the first turn: %v", turnErr)
	}
	cmd := session
	if cmd == nil || cmd.Dir != workspace || !slices.Contains(cmd.Args, "-r") {
		t.Errorf("the session handed back does not resume the turn: %#v", session)
	}
}
