package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// ScheduleStore holds at most one schedule per saved task, keyed by its id.
// Create refuses an id that already has one with domain.ErrAlreadyScheduled,
// so the one-schedule rule holds at the store and not only in the check
// ScheduleTask makes before it.
type ScheduleStore interface {
	Create(schedule domain.Schedule) error
	Get(id string) (domain.Schedule, bool, error)
	List() ([]domain.Schedule, error)
	Delete(id string) error
}

// ErrNotScheduled refuses removing a schedule the task does not have.
var ErrNotScheduled = errors.New("agentrun: the task has no schedule")

// ScheduleTask gives the saved task id a schedule. An unknown task is
// ErrUnknownSavedTask and an unparsable when domain.ErrNotASchedule; a task
// that already has a different schedule is domain.ErrAlreadyScheduled, and
// the same one again is a no-op that writes nothing. It launches nothing.
func ScheduleTask(lib TaskLibrary, store ScheduleStore, id, when string, now time.Time) (domain.Schedule, error) {
	if _, err := savedTask(lib, id); err != nil {
		return domain.Schedule{}, err
	}
	parsed, err := domain.ParseWhen(when)
	if err != nil {
		return domain.Schedule{}, err
	}
	existing, found, err := store.Get(id)
	switch {
	case err != nil:
		return domain.Schedule{}, err
	case found && existing.When.Spec == parsed.Spec:
		return existing, nil
	case found:
		return existing, fmt.Errorf("%w: %s is %q", domain.ErrAlreadyScheduled, id, existing.When.Spec)
	}
	schedule := domain.Schedule{Task: id, When: parsed, Created: now}
	if err := store.Create(schedule); err != nil {
		return domain.Schedule{}, err
	}
	return schedule, nil
}

// Schedules lists every stored schedule, as the store orders them.
func Schedules(store ScheduleStore) ([]domain.Schedule, error) { return store.List() }

// UnscheduleTask removes the schedule of id and answers what it was. It asks
// the schedule store and not the library, so a schedule whose task has since
// been forgotten can still be removed; an id with no schedule is
// ErrNotScheduled.
func UnscheduleTask(store ScheduleStore, id string) (domain.Schedule, error) {
	// A slug's alphabet and not SlugID's length: that is a cap on what
	// NewSavedTask mints, and the library holds longer ids it must still find.
	if id == "" || strings.Trim(id, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
		return domain.Schedule{}, fmt.Errorf("%w: %q", ErrUnknownSavedTask, id)
	}
	existing, found, err := store.Get(id)
	switch {
	case err != nil:
		return domain.Schedule{}, err
	case !found:
		return domain.Schedule{}, fmt.Errorf("%w: %q", ErrNotScheduled, id)
	}
	if err := store.Delete(id); err != nil {
		return domain.Schedule{}, err
	}
	return existing, nil
}

// savedTask is the library read MarkTaskDone and ScheduleTask share: an id
// that is not a slug names no file the library wrote, and one it does not
// hold is ErrUnknownSavedTask.
func savedTask(lib TaskLibrary, id string) (domain.SavedTask, error) {
	// A slug's alphabet and not SlugID's length: that is a cap on what
	// NewSavedTask mints, and the library holds longer ids it must still find.
	if id == "" || strings.Trim(id, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
		return domain.SavedTask{}, fmt.Errorf("%w: %q", ErrUnknownSavedTask, id)
	}
	task, found, err := lib.Get(id)
	if err != nil {
		return domain.SavedTask{}, err
	}
	if !found {
		return domain.SavedTask{}, fmt.Errorf("%w: %q", ErrUnknownSavedTask, id)
	}
	return task, nil
}

// ScheduleMarks holds, per schedule, the last time the watch acted on it: the
// one fact Due needs beside the schedule itself. It is kept apart from the
// schedule, which is the operator's and written once, and it is a position
// rather than custody, as a cursor is.
type ScheduleMarks interface {
	Last(id string) (time.Time, bool, error)
	Mark(id string, at time.Time) error
}

// ScheduledLauncher launches a saved task's prompt. An error is a launch that
// did not happen, a refused scope included.
type ScheduledLauncher interface {
	LaunchScheduled(ctx context.Context, task domain.SavedTask) error
}

// Firing is what one due schedule ended in. Exactly one of Fired, Missing and
// Err says so.
type Firing struct {
	Task  string
	Fired bool
	// Missing is a schedule whose task has been forgotten since it was
	// scheduled: nothing fires, and the watch says so rather than going quiet.
	Missing bool
	Err     error
}

// FireDue launches every schedule due at now and answers one Firing per due
// schedule; a schedule not due answers nothing. A listing that could not be
// read is the error, since none of it can be trusted to be every schedule.
//
// **The window is marked before anything launches**, and a mark that could
// not be written launches nothing. A launch that failed, a refused scope or a
// forgotten task has still used its window: marking afterwards would retry it
// on every tick until it worked, and every retry of a launch writes a run.
func FireDue(ctx context.Context, lib TaskLibrary, store ScheduleStore, marks ScheduleMarks, launcher ScheduledLauncher, now time.Time) ([]Firing, error) {
	schedules, err := store.List()
	if err != nil {
		return nil, err
	}
	var firings []Firing
	for _, s := range schedules {
		last, _, err := marks.Last(s.Task)
		if err != nil {
			firings = append(firings, Firing{Task: s.Task, Err: err})
			continue
		}
		if s.Due(last, now) {
			firings = append(firings, fire(ctx, lib, marks, launcher, s, now))
		}
	}
	return firings, nil
}

func fire(ctx context.Context, lib TaskLibrary, marks ScheduleMarks, launcher ScheduledLauncher, s domain.Schedule, now time.Time) Firing {
	if err := marks.Mark(s.Task, now); err != nil {
		return Firing{Task: s.Task, Err: err}
	}
	task, found, err := lib.Get(s.Task)
	switch {
	case err != nil:
		return Firing{Task: s.Task, Err: err}
	case !found:
		return Firing{Task: s.Task, Missing: true}
	}
	if err := launcher.LaunchScheduled(ctx, task); err != nil {
		return Firing{Task: s.Task, Err: err}
	}
	return Firing{Task: s.Task, Fired: true}
}
