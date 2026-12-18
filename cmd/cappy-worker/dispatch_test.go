package main

import (
	"context"
	"io"
	"strings"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
)

// fakeStarter is the seam that keeps a dispatch from starting a real agent. It
// records what it was told to run and reports a clean exit, which is what makes
// the run the launch writes readable in the store below. said, when set, is
// what the agent printed before it exited.
type fakeStarter struct {
	workDir string
	argv    []string
	prompt  string // read off stdin, Binding.PromptOnStdin's
	said    string
}

func (f *fakeStarter) Start(
	_ context.Context, workDir string, argv, _ []string, stdin io.Reader, stdout, _ io.Writer, onDone func(error),
) error {
	f.workDir, f.argv = workDir, argv
	if r, ok := stdin.(*strings.Reader); ok {
		b, _ := io.ReadAll(r)
		f.prompt = string(b)
	}
	if f.said != "" && stdout != nil {
		_, _ = io.WriteString(stdout, f.said)
	}
	if onDone != nil {
		onDone(nil)
	}
	return nil
}

// withFakeAgent replaces the agent service's process starter, keeping the real
// run log so what a launch records is what these tests read back. It drops
// AsOwner, which asOwner sets wherever CAPPY_AGENT_CONTAINERS is 1, as on the
// hosted worker: there the handoff would wrap stdin and the fake would read no
// prompt, so a test's verdict would depend on the host running it.
func withFakeAgent(t *testing.T, starter *fakeStarter) {
	t.Helper()
	original := agentService
	agentService = func() (agentrun.Service, error) {
		svc, err := original()
		if err != nil {
			return svc, err
		}
		svc.Starter, svc.AsOwner = starter, nil
		return svc, nil
	}
	t.Cleanup(func() { agentService = original })
}
