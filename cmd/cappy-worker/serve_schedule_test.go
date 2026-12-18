package main

import (
	"bytes"
	"context"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

// A due schedule is its task's prompt launched once, writing the launch's one
// run, and a day of missed windows is still one.
func TestTheWatchFiresADueScheduleAsOneAgentRun(t *testing.T) {
	store := dataRoot(t, "")
	workspace := loopWorkspace(t, "")
	withoutOpenRouterKey(t)
	starter := &fakeStarter{}
	withFakeAgent(t, starter)

	task, err := agentrundomain.NewSavedTask("nightly", "write the nightly digest", agentrundomain.OriginUnknown, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := taskLibrary(store).Save(task); err != nil {
		t.Fatalf("save: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"backlog", "schedule", task.ID, "1h"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("schedule = %d; stderr = %s", code, stderr.String())
	}

	woke := time.Now().Add(24 * time.Hour)
	fireSchedules(context.Background(), store, woke)
	fireSchedules(context.Background(), store, woke.Add(time.Minute))

	env := clitest.ReadOnlyRun(t, store)
	if env.Tool != agentrun.ToolAgentLaunch {
		t.Errorf("Tool = %q, want %q", env.Tool, agentrun.ToolAgentLaunch)
	}
	if prompt := starter.prompt; prompt != "write the nightly digest" {
		t.Errorf("the agent was handed %q, want the task's prompt", prompt)
	}
	if starter.workDir != workspace {
		t.Errorf("ran in %q, want the workspace root %q", starter.workDir, workspace)
	}
}

// A task forgotten since it was scheduled launches nothing and writes no run.
func TestAForgottenScheduledTaskFiresNothing(t *testing.T) {
	store := dataRoot(t, "")
	loopWorkspace(t, "")
	starter := &fakeStarter{}
	withFakeAgent(t, starter)

	when, _ := agentrundomain.ParseWhen("1h")
	if err := taskSchedules(store).Create(agentrundomain.Schedule{Task: "gone", When: when, Created: time.Now()}); err != nil {
		t.Fatal(err)
	}
	fireSchedules(context.Background(), store, time.Now().Add(2*time.Hour))

	if len(starter.argv) != 0 {
		t.Errorf("launched %v for a forgotten task", starter.argv)
	}
	if runs := clitest.ReadRuns(t, store); len(runs) != 0 {
		t.Errorf("wrote %d runs, want none", len(runs))
	}
}
