package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

// finishTracker is the tracker a done mark finishes through, recording each
// slug it was asked to move.
type finishTracker struct{ finished []string }

func (f *finishTracker) ProjectStarted(context.Context, agentrundomain.Task) (string, error) {
	return "", nil
}

func (f *finishTracker) ProjectFinished(_ context.Context, task agentrundomain.Task) (string, error) {
	f.finished = append(f.finished, task.ID)
	return "ENG-7", nil
}

// The exit codes are the contract: 0 marks, 2 is a slug nobody saved or a
// pull request that is not a URL, 5 is a task already done by another, and
// the same pull request again is a quiet 0 that projects nothing more.
func TestExecute_TaskDone_MarksTheTaskAndExitsByTheContract(t *testing.T) {
	store := clitest.IsolatedStore(t)
	tracker := &finishTracker{}
	previous := newTaskTracker
	newTaskTracker = func(taskOrigins) agentrun.TaskTracker { return tracker }
	t.Cleanup(func() { newTaskTracker = previous })

	saved, _, err := agentrun.SaveTask(context.Background(), taskLibrary(store), nil, "", "ship it", "", time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	const pr = "https://github.com/morris-frank/cappy/pull/465"

	for _, step := range []struct {
		name string
		args []string
		want int
	}{
		{"unknown slug", []string{"backlog", "finish", "nobody-saved-this", pr}, exitInvalidInvocation},
		{"not a URL", []string{"backlog", "finish", saved.ID, "465"}, exitInvalidInvocation},
		{"marks it", []string{"backlog", "finish", saved.ID, pr}, exitOK},
		{"same pull request again", []string{"backlog", "finish", saved.ID, pr}, exitOK},
		{"another pull request", []string{"backlog", "finish", saved.ID, pr + "0"}, exitConflict},
	} {
		var stdout, stderr bytes.Buffer
		if code := execute(step.args, &stdout, &stderr); code != step.want {
			t.Fatalf("%s: execute() = %d, want %d; stderr = %s", step.name, code, step.want, stderr.String())
		}
		if step.name == "marks it" && !strings.Contains(stdout.String(), "ENG-7") {
			t.Errorf("stdout = %q, want the issue the task reached", stdout.String())
		}
	}

	tasks := savedTasks(t, store)
	if len(tasks) != 1 || tasks[0].PullRequest != pr || tasks[0].Done.IsZero() {
		t.Fatalf("library = %+v, want the one task done by %s", tasks, pr)
	}
	if len(tracker.finished) != 1 || tracker.finished[0] != saved.ID {
		t.Fatalf("finished = %v, want the one mark projected once", tracker.finished)
	}
}
