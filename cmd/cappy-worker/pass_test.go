package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/gen/contract/runenvelope"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
)

// The three passes the work loop used to shell itself now go through
// agentrun's Service.Launch, which is what made `record-launch` deletable: the
// run is written by the launch rather than reported after it by the script
// that watched it exit.
func TestExecute_Pass_LaunchesThroughAgentrunAndWritesTheLaunchsOneRun(t *testing.T) {
	store := dataRoot(t, "")
	project := t.TempDir()
	workspace := loopWorkspace(t, "")
	starter := &fakeStarter{said: "DRIFT is written.\n\nQUESTION: Should I open the PR?\n1. yes\n2. no\nEND QUESTION\n"}
	withFakeAgent(t, starter)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "step", "contract-drift", "--project", project, "--scope", "full"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}

	if len(starter.argv) == 0 {
		t.Fatal("nothing was launched")
	}
	// The auditor's own allowlist, and not the implementing one: this is the
	// pass that may not edit the tree.
	drift, _ := workloopdomain.PassOf("contract-drift")
	for _, want := range []string{"-p", "--model", "opus", "--allowedTools=" + drift.Tools} {
		if !slices.Contains(starter.argv, want) {
			t.Errorf("argv = %q, want it to carry %q", starter.argv, want)
		}
	}
	// The checkout here has no .claude/agents, which is the copied-binary case:
	// the agent is handed the definition built into cappy-worker rather than a
	// path to a file nobody put there.
	prompt := starter.prompt
	if !strings.Contains(prompt, "contract-drift") || !strings.Contains(prompt, "full") {
		t.Errorf("the agent was handed %q, want its own definition and the scope", prompt)
	}
	// The repository is still the checkout; only the loop's files are at the
	// workspace root, and the prompt names both.
	if !strings.Contains(prompt, "repository at "+project) || !strings.Contains(prompt, "are at "+workspace) {
		t.Errorf("the agent was handed %q, want the checkout %q and the loop's files at %q", prompt, project, workspace)
	}
	// A pass reports through NOTIFY, so it is not told how to ask, and the
	// block it ended on anyway is no open question.
	if strings.Contains(prompt, agentrun.AskInstruction) {
		t.Errorf("the agent was handed %q, want it told nothing about asking", prompt)
	}
	if open, err := newBoardQuestions(store, nil, nil).OpenQuestions(t.Context()); err != nil || len(open) != 0 {
		t.Errorf("open questions = %+v (%v), want none from a pass", open, err)
	}
	if strings.Contains(prompt, workloopdomain.AgentDir) {
		t.Errorf("the agent was handed %q, want no path to a file this checkout does not have", prompt)
	}
	// In the checkout itself: a pass reports on the tree the operator has,
	// never on a worktree cut for it.
	if starter.workDir != project {
		t.Errorf("ran in %q, want the checkout %q", starter.workDir, project)
	}

	env := clitest.ReadOnlyRun(t, store)
	if env.Tool != agentrun.ToolAgentLaunch {
		t.Errorf("Tool = %q, want %q", env.Tool, agentrun.ToolAgentLaunch)
	}
	// And the record says which pass it was. Three passes under one harness
	// would otherwise be three identical lines, which is the half of
	// `record-launch` worth keeping.
	if !strings.Contains(env.Invocation.Summary, "contract-drift") {
		t.Errorf("summary = %q, want the pass named", env.Invocation.Summary)
	} // Typed by a person, so manual: the schedule, the chain and the
	// supervisor each say otherwise with --trigger.
	if env.Trigger == nil || *env.Trigger != runenvelope.RunEnvelopeTriggerManual {
		t.Errorf("Trigger = %v, want manual", env.Trigger)
	}
}

// Each of the loop's start paths names itself on the pass's run, and a word
// that is none of them is exit 2 and launches nothing.
func TestExecute_Pass_RecordsTheTriggerItIsGiven(t *testing.T) {
	for _, trigger := range workloopdomain.Triggers() {
		t.Run(string(trigger), func(t *testing.T) {
			store := dataRoot(t, "")
			loopWorkspace(t, "")
			withFakeAgent(t, &fakeStarter{})
			var stdout, stderr bytes.Buffer
			args := []string{"loop", "step", "contract-drift", "--project", t.TempDir(), "--trigger", string(trigger)}
			if code := execute(args, &stdout, &stderr); code != exitOK {
				t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
			}
			if env := clitest.ReadOnlyRun(t, store); env.Trigger == nil || string(*env.Trigger) != string(trigger) {
				t.Errorf("Trigger = %v, want %s", env.Trigger, trigger)
			}
		})
	}

	starter := &fakeStarter{}
	dataRoot(t, "")
	loopWorkspace(t, "")
	withFakeAgent(t, starter)
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "step", "contract-drift", "--trigger", "cron"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Errorf("execute() = %d, want %d", code, exitInvalidInvocation)
	}
	if len(starter.argv) != 0 {
		t.Error("an unknown trigger launched an agent")
	}
}

// The work loop's triggers and the run log's are one list held in two
// contexts: every word a pass is started with is one a run may record.
func TestEveryTriggerAPassIsStartedWithIsOneARunRecords(t *testing.T) {
	for _, trigger := range workloopdomain.Triggers() {
		if _, err := runlogdomain.NewRun(runlogdomain.RunSpec{
			ID: "run", Tool: "mario agent", Invocation: runlogdomain.Invocation{Summary: "mario agent"},
			Status: runlogdomain.RunStatusCompleted, Trigger: runlogdomain.Trigger(trigger),
		}); err != nil {
			t.Errorf("trigger %q: %v", trigger, err)
		}
	}
}

// A name that is not one of the three is exit 2 and starts nothing: the caller
// is a scheduled job, and the message is the whole of what a typo leaves
// behind.
func TestExecute_Pass_AnUnknownAgentIsExit2AndLaunchesNothing(t *testing.T) {
	store := dataRoot(t, "")
	starter := &fakeStarter{}
	withFakeAgent(t, starter)

	var stdout, stderr bytes.Buffer
	code := execute([]string{"loop", "step", "work-inventor", "--project", t.TempDir()}, &stdout, &stderr)
	if code != exitInvalidInvocation {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
	if !strings.Contains(stderr.String(), "contract-drift") {
		t.Errorf("stderr = %q, want the passes there are named", stderr.String())
	}
	if len(starter.argv) != 0 {
		t.Errorf("a refused pass launched %q", starter.argv)
	}
	if runs := clitest.ReadRuns(t, store); len(runs) != 0 {
		t.Errorf("a refused pass wrote %d run records", len(runs))
	}
}

// A bare `loop step` names the passes there are, as a typo does: the usage
// line's <agent> alone leaves the caller guessing.
func TestExecute_Pass_NoAgentNamesThePasses(t *testing.T) {
	dataRoot(t, "")
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "step"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Fatalf("execute() = %d, want %d", code, exitInvalidInvocation)
	}
	if !strings.Contains(stderr.String(), "contract-drift") {
		t.Errorf("stderr = %q, want the passes there are named", stderr.String())
	}
}

// A checkout that has the definitions is told where they are. The embedded
// copy is for the machine that has no checkout, and a binary that ignored the
// tree it is running over would run an auditor nobody could edit.
func TestExecute_Pass_ACheckoutWithTheDefinitionIsHandedTheFile(t *testing.T) {
	dataRoot(t, "")
	project := t.TempDir()
	loopWorkspace(t, "")
	starter := &fakeStarter{}
	withFakeAgent(t, starter)

	drift, _ := workloopdomain.PassOf("contract-drift")
	if err := os.MkdirAll(filepath.Join(project, workloopdomain.AgentDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(drift.File(project), []byte("# the checkout's own\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "step", "contract-drift", "--project", project}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	if prompt := starter.prompt; !strings.Contains(prompt, drift.File(project)) {
		t.Errorf("the agent was handed %q, want the checkout's own file", prompt)
	}
}

// A directory somebody named and cappy could not read is exit 4 and no launch.
// Running the built-in words instead would be a pass the operator did not ask
// for, reported as the one they did.
func TestExecute_Pass_ANamedDefinitionDirectoryThatIsEmptyLaunchesNothing(t *testing.T) {
	dataRoot(t, "")
	starter := &fakeStarter{}
	withFakeAgent(t, starter)
	t.Setenv("CAPPY_AGENT_DIR", t.TempDir())
	loopWorkspace(t, "")

	var stdout, stderr bytes.Buffer
	code := execute([]string{"loop", "step", "contract-drift", "--project", t.TempDir()}, &stdout, &stderr)
	if code != exitDependencyUnavailable {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitDependencyUnavailable, stderr.String())
	}
	if len(starter.argv) != 0 {
		t.Errorf("a pass with no definition launched %q", starter.argv)
	}
	if !strings.Contains(stderr.String(), "contract-drift.md") {
		t.Errorf("stderr = %q, want it to name the file it looked for", stderr.String())
	}
}
