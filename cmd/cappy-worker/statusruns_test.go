package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
)

// recorded is the run the recorder writes for a launch, so the readers below
// are tested against the writer and neither half is spelled by hand.
func recorded(run agentrun.AgentRun) runlogdomain.Run {
	return runlogdomain.Run{
		Tool:       agentrun.ToolAgentLaunch,
		Invocation: runlogdomain.Invocation{Summary: agentRunSummary(run)},
		Launch:     agentRunLaunch(run),
	}
}

// The About word reaches the run log as a field and comes back as one.
func TestThePassNameSurvivesTheRoundTripThroughTheRunsLaunch(t *testing.T) {
	for _, pass := range workloopdomain.PassAgents() {
		run := recorded(agentrun.AgentRun{
			Agent: "claude", About: pass, Credential: "business", Quota: "session 12%",
		})
		if got := launchOf(run).LoopPass; got != pass {
			t.Errorf("LoopPass = %q, want %q", got, pass)
		}
	}
}

// Every other launch is unmarked, and that is the honest answer rather than a
// gap: a wave's lanes carry no About at all, so a lane, a chat dispatch and a
// board review are one silence between them.
func TestALaunchThatNamedNoPassIsUnmarked(t *testing.T) {
	cases := map[string]agentrun.AgentRun{
		"a bare launch":                {Agent: "claude"},
		"a rotating launch":            {Agent: "claude", Credential: "business"},
		"a wave lane, which says none": {Agent: "claude", Credential: "max", Quota: "weekly 4%"},
		"an about that is no pass":     {Agent: "claude", About: "something-else", Credential: "max"},
		"a task named like a pass":     {Agent: "claude", Task: agentrun.TaskRef{ID: workloopdomain.PassAgents()[0]}},
	}
	for name, run := range cases {
		if got := launchOf(recorded(run)).LoopPass; got != "" {
			t.Errorf("%s: LoopPass = %q, want no mark", name, got)
		}
	}
}

// A launch recorded before its facts were fields is read as its summary alone:
// the pass it may have been and whom it skipped are unknown, never parsed back
// out of the prose. The summary is a real one.
func TestALaunchRecordedBeforeItsFactsReadsThemAsUnknown(t *testing.T) {
	summary := "mario agent claude work-orchestrator@mara [weekly 42%] (skipped milo seatless)"
	run := runlogdomain.Run{Tool: agentrun.ToolAgentLaunch, Invocation: runlogdomain.Invocation{Summary: summary}}
	launch := launchOf(run)
	if launch.Summary != summary || launch.Skipped != "" || launch.LoopPass != "" {
		t.Fatalf("launch = %+v, want the summary verbatim and nothing read out of it", launch)
	}
	if got := triggerNote(run); got != "" {
		t.Errorf("triggerNote = %q, want none for a launch nothing marked a pass", got)
	}
}

// A pass recorded with its facts and without a trigger says the trigger is
// unknown, never manual.
func TestAPassWithNoTriggerSaysItIsUnknown(t *testing.T) {
	run := recorded(agentrun.AgentRun{Agent: "claude", About: workloopdomain.PassAgents()[0]})
	if got := triggerNote(run); got != "  trigger unknown" {
		t.Errorf("triggerNote = %q, want unknown", got)
	}
}

// The screen's row needs the working directory to find a transcript at all,
// and it is the same git ref the branch comes off.
func TestALaunchCarriesTheWorkingTreeItsTranscriptIsLookedForIn(t *testing.T) {
	run := runlogdomain.Run{
		Tool:       agentrun.ToolAgentLaunch,
		Invocation: runlogdomain.Invocation{Summary: "mario agent claude"},
		StartedAt:  time.Now(),
		GitRefs:    []runlogdomain.GitRef{{RepoPath: "/code/mario/.worktrees/lane-b", Branch: "feat/x"}},
	}
	if got := launchOf(run).RepoPath; got != "/code/mario/.worktrees/lane-b" {
		t.Errorf("RepoPath = %q, want the run's own working tree", got)
	}
}

// Whom the rotation skipped reaches the sessions tab as its own field, and the
// row's line is the rest of the launch without it.
func TestTheSkippedSurviveTheRoundTripThroughTheRunsLaunch(t *testing.T) {
	launch := launchOf(recorded(agentrun.AgentRun{
		Agent: "claude", Credential: "milo", Quota: "session 12%",
		Skipped: "fraser spend-capped, mara seatless", Task: agentrun.TaskRef{ID: "t1"},
	}))
	if launch.Skipped != "fraser spend-capped, mara seatless" || launch.Summary != "mario agent claude@milo [session 12%] t1" {
		t.Fatalf("launch = %+v", launch)
	}
}

// A desk's sessions pane reads a transcript by the session's id alone, in
// whichever project directory it ran, and none filed is an empty answer.
func TestTheAPIReadsATranscriptByItsSessionID(t *testing.T) {
	root := t.TempDir()
	t.Setenv(agentrun.EnvClaudeCredentials, root)
	dir := filepath.Join(root, "projects", "-some-repo")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","timestamp":"2026-10-05T09:58:01Z","message":{"role":"user","content":"go"}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "s-1.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := (apiWorker{}).Transcript(t.Context(), "s-1")
	if err != nil {
		t.Fatalf("Transcript: %v", err)
	}
	turns, _ := got.Data[surfaceapi.TranscriptTurns].([]agentlog.Turn)
	if got.Data[surfaceapi.TranscriptPath] != filepath.Join(dir, "s-1.jsonl") || len(turns) != 1 {
		t.Fatalf("Transcript = %+v, want the one turn filed under s-1", got.Data)
	}
	none, err := (apiWorker{}).Transcript(t.Context(), "s-2")
	if err != nil || none.Data[surfaceapi.TranscriptPath] != "" {
		t.Errorf("Transcript of none filed = %+v, %v; want an empty path", none.Data, err)
	}
}
