package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	workspaceapp "github.com/morris-frank/cappy/internal/workspace/app"
)

// overviewPrompt is what the cockpit's overview asks. It reads and reports:
// the session is the operator's to steer once it opens, and nothing here is
// asked to change.
const overviewPrompt = "Give me an overview of the current work in this workspace, for the operator " +
	"reading it in a terminal. Read PLAN.md, LAUNCH.md, WAVE.md and NOTIFY.md at this root, `cappy-worker account runs` " +
	"for the saved-task library, and git where it helps. Say what is running, " +
	"what is blocked and on whom, what is left in the library and PLAN, and an estimated time remaining " +
	"with how confident that estimate is. Be brief, and change nothing."

// overviewTools is the first turn's allowlist: it reads, and runs cappy-worker's
// and git's read verbs, and writes nothing.
const overviewTools = "Read,Grep,Glob,Bash(cappy-worker account runs:*),Bash(git status:*),Bash(git log:*)"

// Overview is the cockpit's o bound to the agent context, under a review's
// lifetime: quitting the board waits for the first turn's run. The turn is a
// headless launch, because every launch cappy makes is; its end hands back
// the interactive `claude -r` that resumes it, which the board runs in the
// terminal it holds.
//
// Shelling out: the resumed session is the operation — an interactive claude
// the operator types into — so no library stands in for it.
func (s *reviewStarter) Overview(ready func(*exec.Cmd, error)) error {
	var (
		mu     sync.Mutex
		resume agentrun.Resume
	)
	s.inWork.Add(1)
	err := s.agents.Launch(s.ctx, agentrun.SessionRequest{
		Agent: agentrun.DefaultReviewAgent, Prompt: overviewPrompt, WorkDir: workspaceapp.Root(),
		About: "overview", Tools: overviewTools,
		// The answer is read in the session it opens, so nothing is drawn here.
		Stdout: io.Discard, Stderr: io.Discard,
		OnResume: func(r agentrun.Resume) { mu.Lock(); resume = r; mu.Unlock() },
		OnDone: func(err error) {
			defer s.inWork.Done()
			mu.Lock()
			r := resume
			mu.Unlock()
			switch {
			case err != nil:
				ready(nil, err)
			case r.Session == "" || len(r.Argv) == 0:
				ready(nil, errors.New("the overview's session cannot be resumed"))
			default:
				cmd := exec.CommandContext(s.ctx, r.Argv[0], r.Argv[1:]...)
				cmd.Dir, cmd.Env = r.Dir, append(os.Environ(), r.Env...)
				ready(cmd, nil)
			}
		},
	})
	if err != nil {
		s.inWork.Done()
	}
	return err
}
