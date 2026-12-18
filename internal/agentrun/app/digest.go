package app

import (
	"cmp"
	"slices"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// TaskVerdict is the queue's answer for one saved task, as the composition
// root reconciles started/ against the run log. The zero value is unknown: a
// task nobody could answer for is neither open nor finished.
type TaskVerdict int

const (
	VerdictUnknown TaskVerdict = iota
	VerdictSaved
	VerdictRunning
	VerdictDone
)

// FinishedRun is one run-log run as the digest needs it, agentrun's own value
// so no run log type crosses: when it finished, and the saved task it ran,
// empty where the caller could join it to none. The join is the composition
// root's, as boardTaskRuns' is.
type FinishedRun struct {
	TaskID     string
	FinishedAt time.Time
}

// DigestWindow is how far back a finished run scales the finished list.
const DigestWindow = 12 * time.Hour

// The finished list is never shorter than DigestMin nor longer than DigestMax.
const (
	DigestMin = 3
	DigestMax = 15
)

// FinishedTask is a saved task and when it finished.
type FinishedTask struct {
	Task       domain.SavedTask
	FinishedAt time.Time
}

// Digest is what the summaries are written from: the latest finished tasks
// for the cockpit, newest first, and the open ones for the tasks tab, in the
// library's order.
type Digest struct {
	Finished []FinishedTask
	Open     []domain.SavedTask
}

// SelectDigest picks the digest from the library, the queue's verdicts by task
// id (an absent id is unknown) and the run log's finished runs.
//
// A `cappy-worker backlog finish` mark outranks the queue: a marked task is
// finished at its mark and never open, whatever the queue said. Otherwise a
// task is finished at its latest run's FinishedAt, unless the queue says it is
// running again, and open only where the queue says saved. The finished list
// keeps as many as runs finished in the DigestWindow before now, clamped to
// DigestMin..DigestMax, whether or not those runs joined a saved task.
func SelectDigest(tasks []domain.SavedTask, verdicts map[string]TaskVerdict, runs []FinishedRun, now time.Time) Digest {
	latest := map[string]time.Time{}
	recent := 0
	for _, run := range runs {
		if run.FinishedAt.IsZero() {
			continue
		}
		if run.FinishedAt.After(now.Add(-DigestWindow)) && !run.FinishedAt.After(now) {
			recent++
		}
		if run.TaskID != "" && run.FinishedAt.After(latest[run.TaskID]) {
			latest[run.TaskID] = run.FinishedAt
		}
	}

	var digest Digest
	for _, task := range tasks {
		switch {
		case task.IsDone():
			digest.Finished = append(digest.Finished, FinishedTask{Task: task, FinishedAt: task.Done})
		case verdicts[task.ID] == VerdictRunning:
		case !latest[task.ID].IsZero():
			digest.Finished = append(digest.Finished, FinishedTask{Task: task, FinishedAt: latest[task.ID]})
		case verdicts[task.ID] == VerdictSaved:
			digest.Open = append(digest.Open, task)
		}
	}
	slices.SortStableFunc(digest.Finished, func(a, b FinishedTask) int {
		return cmp.Or(b.FinishedAt.Compare(a.FinishedAt), cmp.Compare(a.Task.ID, b.Task.ID))
	})
	if keep := min(max(recent, DigestMin), DigestMax); len(digest.Finished) > keep {
		digest.Finished = digest.Finished[:keep]
	}
	return digest
}
