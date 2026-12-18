package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

type memoryMarks struct {
	at      map[string]time.Time
	markErr error
}

func (m *memoryMarks) Last(id string) (time.Time, bool, error) {
	at, ok := m.at[id]
	return at, ok, nil
}

func (m *memoryMarks) Mark(id string, at time.Time) error {
	if m.markErr != nil {
		return m.markErr
	}
	m.at[id] = at
	return nil
}

type recordingLauncher struct {
	launched []string
	err      error
}

func (l *recordingLauncher) LaunchScheduled(_ context.Context, task domain.SavedTask) error {
	l.launched = append(l.launched, task.Prompt)
	return l.err
}

var fireCreated = time.Date(2026, 9, 24, 10, 0, 0, 0, time.UTC)

func hourly(ids ...string) *storedSchedules {
	store := noSchedules()
	when, _ := domain.ParseWhen("1h")
	for _, id := range ids {
		store.schedules[id] = domain.Schedule{Task: id, When: when, Created: fireCreated}
	}
	return store
}

func TestADueScheduleLaunchesItsTasksPromptOnceAndMarksItsWindow(t *testing.T) {
	lib, store := libraryHolding("ship-it"), hourly("ship-it")
	marks, launcher := &memoryMarks{at: map[string]time.Time{}}, &recordingLauncher{}

	early, err := app.FireDue(context.Background(), lib, store, marks, launcher, fireCreated.Add(30*time.Minute))
	if err != nil || len(early) != 0 || len(launcher.launched) != 0 {
		t.Fatalf("before its time: %+v, %v, launched %v", early, err, launcher.launched)
	}

	// A day of missed windows is one fire, and the next tick fires nothing.
	woke := fireCreated.Add(24 * time.Hour)
	for range 2 {
		if _, err := app.FireDue(context.Background(), lib, store, marks, launcher, woke); err != nil {
			t.Fatalf("FireDue: %v", err)
		}
		woke = woke.Add(time.Minute)
	}
	if len(launcher.launched) != 1 || launcher.launched[0] != "do ship-it" {
		t.Fatalf("launched %v, want the task's prompt once", launcher.launched)
	}
	if !marks.at["ship-it"].Equal(fireCreated.Add(24 * time.Hour)) {
		t.Errorf("marked %s, want the time it fired", marks.at["ship-it"])
	}
}

func TestAForgottenTaskFiresNothingAndIsSaidOncePerWindow(t *testing.T) {
	marks, launcher := &memoryMarks{at: map[string]time.Time{}}, &recordingLauncher{}
	store := hourly("gone")
	now := fireCreated.Add(time.Hour)

	firings, err := app.FireDue(context.Background(), libraryHolding(), store, marks, launcher, now)
	if err != nil || len(firings) != 1 || !firings[0].Missing || firings[0].Fired {
		t.Fatalf("firings = %+v, %v; want one missing", firings, err)
	}
	if len(launcher.launched) != 0 {
		t.Errorf("launched %v for a forgotten task", launcher.launched)
	}
	again, _ := app.FireDue(context.Background(), libraryHolding(), store, marks, launcher, now.Add(time.Minute))
	if len(again) != 0 {
		t.Errorf("said again inside the same window: %+v", again)
	}
}

func TestAFailedLaunchUsesItsWindowAndAnUnwritableMarkLaunchesNothing(t *testing.T) {
	now := fireCreated.Add(time.Hour)

	failing := &recordingLauncher{err: errors.New("no agent")}
	marks := &memoryMarks{at: map[string]time.Time{}}
	store := hourly("ship-it")
	for range 3 {
		_, _ = app.FireDue(context.Background(), libraryHolding("ship-it"), store, marks, failing, now)
		now = now.Add(time.Minute)
	}
	if len(failing.launched) != 1 {
		t.Errorf("a failed launch was retried %d times inside its window", len(failing.launched))
	}

	launcher := &recordingLauncher{}
	unmarked := &memoryMarks{at: map[string]time.Time{}, markErr: errors.New("disk full")}
	firings, err := app.FireDue(context.Background(), libraryHolding("ship-it"), hourly("ship-it"), unmarked, launcher, now)
	if err != nil || len(firings) != 1 || firings[0].Err == nil {
		t.Fatalf("firings = %+v, %v; want the mark's error", firings, err)
	}
	if len(launcher.launched) != 0 {
		t.Errorf("launched %v with no mark written", launcher.launched)
	}
}
