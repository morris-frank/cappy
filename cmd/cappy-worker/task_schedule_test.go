package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

// The exit codes are the contract: 0 schedules, lists and removes; 2 is a
// task nobody saved, a when that is no schedule, or removing a schedule that
// is not there; 5 is a second schedule for one task, while the same one again
// is a quiet 0.
func TestExecute_TaskSchedule_StoresListsAndRemovesByTheContract(t *testing.T) {
	store := clitest.IsolatedStore(t)
	saved, _, err := agentrun.SaveTask(context.Background(), taskLibrary(store), nil, "", "ship it", "", time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}

	for _, step := range []struct {
		name   string
		args   []string
		want   int
		stdout string
	}{
		{"unknown task", []string{"backlog", "schedule", "nobody-saved-this", "6h"}, exitInvalidInvocation, ""},
		{"not a schedule", []string{"backlog", "schedule", saved.ID, "tomorrow"}, exitInvalidInvocation, ""},
		{"nothing listed", []string{"backlog", "schedules"}, exitOK, ""},
		{"schedules it", []string{"backlog", "schedule", saved.ID, "0 9 * * 1-5"}, exitOK, "scheduled on"},
		{"same again", []string{"backlog", "schedule", saved.ID, "0 9 * * 1-5"}, exitOK, "scheduled on"},
		{"a second schedule", []string{"backlog", "schedule", saved.ID, "6h"}, exitConflict, ""},
		{"lists it", []string{"backlog", "schedules"}, exitOK, saved.ID + "\t0 9 * * 1-5\t"},
		{"removes it", []string{"backlog", "unschedule", saved.ID}, exitOK, "unscheduled"},
		{"removes nothing", []string{"backlog", "unschedule", saved.ID}, exitInvalidInvocation, ""},
		{"reschedules it", []string{"backlog", "schedule", saved.ID, "6h"}, exitOK, "every 6h"},
	} {
		var stdout, stderr bytes.Buffer
		if code := execute(step.args, &stdout, &stderr); code != step.want {
			t.Fatalf("%s: execute() = %d, want %d; stderr = %s", step.name, code, step.want, stderr.String())
		}
		if !strings.Contains(stdout.String(), step.stdout) || (step.stdout == "" && stdout.Len() != 0) {
			t.Errorf("%s: stdout = %q, want %q", step.name, stdout.String(), step.stdout)
		}
	}
	if tasks := savedTasks(t, store); len(tasks) != 1 {
		t.Fatalf("library = %+v, want the one task and no schedule in it", tasks)
	}
}
