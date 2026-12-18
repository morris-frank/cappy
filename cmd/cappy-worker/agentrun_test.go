package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
)

// exitingStarter is a process starter that never starts one: it reports the
// outcome the test asked for and returns, which is exactly the contract
// agentrun.Service.Launch depends on. It stands in for `claude` because what is
// under test is the record a launch leaves behind, not the agent.
type exitingStarter struct{ err error }

func (s exitingStarter) Start(
	_ context.Context, _ string, _, _ []string, _ io.Reader, _, _ io.Writer, onDone func(error),
) error {
	if onDone != nil {
		onDone(s.err)
	}
	return nil
}

// TestALaunchRecordsTheRunTheQueueReadsToDrainAClaim is the composition root's
// half of one-run-per-launch, and it is the half nothing covered: agentrun
// declares a RunRecorder port and refuses to launch without one, the queue asks
// the run log which claims have finished, and until this binding existed there
// was no implementation between them at all.
//
// It is written as the whole loop rather than as a mapping assertion because the
// mapping is only correct if the two ends agree exactly — tool name, location
// and content hash. A record that got any of the three wrong would still be a
// valid run, and every claimed task would read as running forever, which is the
// failure this closes.
func TestALaunchRecordsTheRunTheQueueReadsToDrainAClaim(t *testing.T) {
	for _, tc := range []struct {
		name     string
		agentErr error
	}{
		// Both are outcomes. An agent that exited badly has finished as
		// definitely as one that succeeded, and a claim left behind for either
		// is the same lie about what is running.
		{"the agent exited cleanly", nil},
		{"the agent exited badly", errors.New("exit status 1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			data := t.TempDir()
			t.Setenv("CAPPY_DATA_DIR", data)

			dirs, err := agentRunDirs()
			if err != nil {
				t.Fatalf("agentRunDirs: %v", err)
			}
			objects, err := dataStore()
			if err != nil {
				t.Fatalf("dataStore: %v", err)
			}
			queue := adapter.Queue{
				Dir:      dirs.queueDir,
				Outcomes: runlogapp.NewFinder(runstore.New(objects)),
			}

			// A claim, placed in started/ the way the retired picker left one:
			// nothing about the file changes again.
			claimed := domain.Task{ID: "host-kestra", Date: time.Now(), Prompt: "do the thing"}
			if err := queue.Init(); err != nil {
				t.Fatalf("Init: %v", err)
			}
			path := filepath.Join(dirs.queueDir, "started", claimed.Date.Format("2006-01-02")+" "+claimed.ID+".md")
			if err := os.WriteFile(path, []byte(claimed.Prompt), 0o644); err != nil {
				t.Fatalf("place claim: %v", err)
			}

			running, err := queue.ListRunning(ctx)
			if err != nil {
				t.Fatalf("ListRunning before the launch: %v", err)
			}
			if len(running) != 1 {
				t.Fatalf("ListRunning() = %v, want the claimed task in flight", running)
			}

			// The real Launch, so the prompt hash the record carries is the one
			// agentrun computes rather than one this test agrees with itself
			// about.
			service, err := agentService()
			if err != nil {
				t.Fatalf("agentService: %v", err)
			}
			service.Starter = exitingStarter{err: tc.agentErr}
			if err := service.Launch(ctx, agentrun.SessionRequest{
				Agent:   "claude",
				Prompt:  claimed.Prompt,
				WorkDir: data,
				Task:    agentrun.TaskRef{ID: claimed.ID, File: path},
			}); err != nil {
				t.Fatalf("Launch: %v", err)
			}

			// One record, and it is what the queue reads: the claim drains and
			// the file is gone.
			running, err = queue.ListRunning(ctx)
			if err != nil {
				t.Fatalf("ListRunning after the launch: %v", err)
			}
			if len(running) != 0 {
				t.Errorf("ListRunning() = %v, want nothing running once the launch recorded its outcome", running)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Errorf("the claim at %s survived; Stat error = %v, want it drained", path, err)
			}

			runs, err := runstore.New(objects).ListRuns(ctx)
			if err != nil {
				t.Fatalf("ListRuns: %v", err)
			}
			if len(runs) != 1 {
				t.Fatalf("the run log holds %d runs, want exactly one per launch", len(runs))
			}
			run := runs[0]
			if run.Tool != agentrun.ToolAgentLaunch {
				t.Errorf("Tool = %q, want %q — the name the queue asks by", run.Tool, agentrun.ToolAgentLaunch)
			}
			if len(run.Inputs) != 1 || run.Inputs[0].Location != path {
				t.Errorf("Inputs = %v, want the claimed task file at %s", run.Inputs, path)
			}
			if (run.Error != nil) != (tc.agentErr != nil) {
				t.Errorf("Error = %v, want it to report the agent's own outcome (%v)", run.Error, tc.agentErr)
			}
		})
	}
}

// TestALaunchWithNoTaskRecordsARunWithNoInput covers the session a chat reply
// continues: it claims nothing, so there is no task file to name. The run still
// exists — a launch is a launch — and naming a file it did not read would put an
// unresolvable node in the artifact graph.
func TestALaunchWithNoTaskRecordsARunWithNoInput(t *testing.T) {
	ctx := t.Context()
	data := t.TempDir()
	t.Setenv("CAPPY_DATA_DIR", data)

	objects, err := dataStore()
	if err != nil {
		t.Fatalf("dataStore: %v", err)
	}
	service, err := agentService()
	if err != nil {
		t.Fatalf("agentService: %v", err)
	}
	service.Starter = exitingStarter{}

	if err := service.Launch(ctx, agentrun.SessionRequest{
		Agent: "claude", Prompt: "carry on", WorkDir: data, Member: "ada@example.com",
	}); err != nil {
		t.Fatalf("Launch: %v", err)
	}

	runs, err := runstore.New(objects).ListRuns(ctx)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("the run log holds %d runs, want one for the continued session", len(runs))
	}
	if len(runs[0].Inputs) != 0 {
		t.Errorf("Inputs = %v, want none: a continued session read no task file", runs[0].Inputs)
	}
	if runs[0].Invocation.Summary == "" {
		t.Error("Invocation.Summary is empty, so nothing says what was launched")
	}
	if runs[0].Launch == nil || runs[0].Launch.Agent != "claude" {
		t.Errorf("Launch = %+v, want the agent recorded as a field", runs[0].Launch)
	}
	if runs[0].Member != "ada@example.com" {
		t.Errorf("Member = %q, want the member the launch was for", runs[0].Member)
	}
}

// TestTheGitRefsALaunchReportsTravelIntoTheRecord keeps the mapping honest in
// the one direction a test can see cheaply: agentrun's ref type and the run
// log's are structurally identical and deliberately separate, so the composition
// root is the only place a field can go missing.
func TestTheGitRefsALaunchReportsTravelIntoTheRecord(t *testing.T) {
	refs := agentRunGitRefs([]agentrun.GitRef{
		{RepoPath: "/srv/agent/projects/cappy", Branch: "main", Commit: "abc123"},
		{RepoPath: "/srv/agent/projects/archive", Branch: "archive", Commit: "def456"},
	})

	if len(refs) != 2 {
		t.Fatalf("agentRunGitRefs() returned %d refs, want both: one run spans repositories", len(refs))
	}
	if refs[0].RepoPath != "/srv/agent/projects/cappy" || refs[0].Branch != "main" || refs[0].Commit != "abc123" {
		t.Errorf("refs[0] = %+v, want every field carried across", refs[0])
	}
	if agentRunGitRefs(nil) != nil {
		t.Error("agentRunGitRefs(nil) is not nil; a run in no repository must name none")
	}
}

// TestTheRecordedTaskPathIsTheClaimedOne is the one-line reason the input's
// location is taken from the launch rather than rebuilt: the queue looks for the
// file where it moved it to, not where it was submitted.
func TestTheRecordedTaskPathIsTheClaimedOne(t *testing.T) {
	inputs := agentRunInputs(agentrun.AgentRun{
		Agent:      "claude",
		Task:       agentrun.TaskRef{ID: "host-kestra", File: filepath.Join("queue", "started", "2026-08-27 host-kestra.md")},
		PromptHash: "sha256:whatever",
	})
	if len(inputs) != 1 {
		t.Fatalf("agentRunInputs() = %v, want the claimed task file", inputs)
	}
	if inputs[0].Location != filepath.Join("queue", "started", "2026-08-27 host-kestra.md") {
		t.Errorf("Location = %q, want the path the claim actually sits at", inputs[0].Location)
	}

	// Half a description is worse than none: runlog validates an input as
	// strictly as an output, and a location with no hash is an unresolvable
	// node in the graph.
	if got := agentRunInputs(agentrun.AgentRun{Task: agentrun.TaskRef{File: "x.md"}}); got != nil {
		t.Errorf("agentRunInputs() = %v, want nothing described when the hash is missing", got)
	}
}

// A saved task's launch goes to the agent container only on the worker that
// says it runs them; any other value, and none, is a workstation's.
func TestOwnersLaunchInContainersOnlyWhereTheWorkerSaysSo(t *testing.T) {
	for value, want := range map[string]bool{"1": true, "": false, "true": false} {
		t.Setenv(envAgentContainers, value)
		if got := asOwner(t.TempDir()) != nil; got != want {
			t.Errorf("%s=%q: AsOwner set = %v, want %v", envAgentContainers, value, got, want)
		}
	}
}

func TestTheContainerisedWorkerChainsTheImagesWorker(t *testing.T) {
	t.Setenv(envAgentContainers, "1")
	if got, err := livePath(); err != nil || got != imageWorker {
		t.Errorf("livePath() = %q, %v; want %q", got, err, imageWorker)
	}
}
