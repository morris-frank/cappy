package app

import (
	"context"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// RunningTask is one claimed-but-not-yet-done task, as shown by the TUI's
// running-work view.
type RunningTask struct {
	ID   string
	Date time.Time
}

// RunningStore is the port for observing in-flight work. It has no Cancel,
// deliberately: the only cancel the queue could offer was moving a claim back
// to be picked again, and the picker that would have picked it is gone. Killing
// the harness process is not attempted either; what would make it possible is
// agentrun owning the process it launched, which today it does not.
type RunningStore interface {
	ListRunning(ctx context.Context) ([]RunningTask, error)
}

// LaunchOutcomes is how the queue tells a claim still in flight from one whose
// agent has already finished. A claim is a file in started/ and nothing about
// that file changes when the agent exits, so the fact lives in the run log —
// which is why a queue without one cannot answer the question at all rather
// than answering it optimistically.
//
// The method is spelled exactly as runlog's Finder spells it, deliberately:
// *runlog/app.Finder satisfies this port as it stands, so binding the two is an
// assignment in the composition root rather than a translating adapter that
// nothing but its own test would ever exercise. What crosses is three strings
// and a decision — no run log type reaches agentrun, and no task reaches the
// run log.
type LaunchOutcomes interface {
	ConsumedBy(ctx context.Context, tool, location, hash string) (bool, error)
}

// The queue has no picker, deliberately. What it does is durable submission —
// Submit writes the request before anything launches, on every chat composer's
// submit — and the launch then happens in-process rather than being claimed
// later by a worker. The claim protocol (an atomic rename into started/) was
// cut with its callers; what would bring it back is work arriving faster than
// it can be run — a scheduler, or a second launcher — and it is in git history.

// TaskStarter projects a claimed task downstream as started. It is
// TaskProjector's other half and one-way for the same reason: nothing
// downstream is read back, so a claim's state lives in started/ and the run
// log, never in the tracker.
type TaskStarter interface {
	ProjectStarted(ctx context.Context, task domain.Task) (ref string, err error)
}

// TaskFinisher projects a task downstream as finished, one-way for
// TaskStarter's reason. Only a launch whose run ended ok reaches it.
type TaskFinisher interface {
	ProjectFinished(ctx context.Context, task domain.Task) (ref string, err error)
}

// TaskTracker is both halves a launch needs: a saved task is started when its
// agent launches and finished when that launch's run is written ok. See
// Service.Tracker.
type TaskTracker interface {
	TaskStarter
	TaskFinisher
}
