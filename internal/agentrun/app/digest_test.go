package app_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

func TestSelectDigest(t *testing.T) {
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	ago := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }

	// twenty tasks, each finished by a run an hour apart, task-00 newest
	var many []domain.SavedTask
	var manyRuns []agentrun.FinishedRun
	for i := range 20 {
		id := fmt.Sprintf("task-%02d", i)
		many = append(many, domain.SavedTask{ID: id})
		manyRuns = append(manyRuns, agentrun.FinishedRun{TaskID: id, FinishedAt: ago(i)})
	}
	marked := domain.SavedTask{ID: "marked", Done: ago(30), PullRequest: "https://github.com/morris-frank/cappy/pull/1"}

	tests := []struct {
		name         string
		tasks        []domain.SavedTask
		verdicts     map[string]agentrun.TaskVerdict
		runs         []agentrun.FinishedRun
		wantFinished []string
		wantOpen     []string
	}{
		{name: "an empty library selects nothing"},
		{
			// one run in the window, and nothing older than it counted
			name:         "the clamp's floor",
			tasks:        many,
			runs:         append([]agentrun.FinishedRun{{FinishedAt: ago(1)}}, manyRuns[12:]...),
			wantFinished: []string{"task-12", "task-13", "task-14"},
		},
		{
			// twelve joined runs in the window and two unjoined: fourteen
			name:         "runs in the window scale the list",
			tasks:        many,
			runs:         append(slices.Clone(manyRuns), agentrun.FinishedRun{FinishedAt: ago(1)}, agentrun.FinishedRun{FinishedAt: ago(2)}),
			wantFinished: ids(0, 14),
		},
		{
			name:         "the clamp's ceiling",
			tasks:        many,
			runs:         append(slices.Clone(manyRuns), manyRuns...), // forty runs, twenty-four recent
			wantFinished: ids(0, 15),
		},
		{
			name:         "a done mark outranks a running queue",
			tasks:        []domain.SavedTask{marked},
			verdicts:     map[string]agentrun.TaskVerdict{"marked": agentrun.VerdictRunning},
			wantFinished: []string{"marked"},
		},
		{
			name:  "a mark is finished at its own time",
			tasks: []domain.SavedTask{marked, {ID: "ran"}},
			runs: []agentrun.FinishedRun{
				{TaskID: "marked", FinishedAt: ago(1)},
				{TaskID: "ran", FinishedAt: ago(2)},
			},
			wantFinished: []string{"ran", "marked"},
		},
		{
			name:     "running again is not finished, and open is the queue's saved alone",
			tasks:    []domain.SavedTask{{ID: "again"}, {ID: "saved"}, {ID: "unknown"}, {ID: "queued-done"}},
			verdicts: map[string]agentrun.TaskVerdict{"again": agentrun.VerdictRunning, "saved": agentrun.VerdictSaved, "queued-done": agentrun.VerdictDone},
			runs:     []agentrun.FinishedRun{{TaskID: "again", FinishedAt: ago(1)}},
			wantOpen: []string{"saved"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := agentrun.SelectDigest(tt.tasks, tt.verdicts, tt.runs, now)
			var finished, open []string
			for _, f := range got.Finished {
				finished = append(finished, f.Task.ID)
			}
			for _, o := range got.Open {
				open = append(open, o.ID)
			}
			if !slices.Equal(finished, tt.wantFinished) {
				t.Errorf("finished = %v, want %v", finished, tt.wantFinished)
			}
			if !slices.Equal(open, tt.wantOpen) {
				t.Errorf("open = %v, want %v", open, tt.wantOpen)
			}
		})
	}
}

func ids(from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, fmt.Sprintf("task-%02d", i))
	}
	return out
}
