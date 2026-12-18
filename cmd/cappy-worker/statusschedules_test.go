package main

import (
	"errors"
	"testing"
	"time"

	agentrunapp "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// The tasks tab's schedules are the listing `cappy-worker backlog schedules`
// prints, each with Schedule.Next and a forgotten task said as forgotten, and
// its writes are ScheduleTask's and UnscheduleTask's.
func TestTheTasksTabsSchedulesAreTheStoresAndItsWritesAreTheVerbs(t *testing.T) {
	root, _ := taskFixture(t)
	at := time.Date(2026, 9, 25, 8, 0, 0, 0, time.UTC)
	s := boardTaskSchedules{library: taskLibrary(root), store: taskSchedules(root), now: func() time.Time { return at }}

	if _, err := s.ScheduleTask(t.Context(), "write-the-docs", "6h"); err != nil {
		t.Fatal(err)
	}
	gone, err := domain.NewSavedTask("gone", "gone", domain.OriginTerminal, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := taskSchedules(root).Create(domain.Schedule{Task: gone.ID, When: domain.When{Spec: "30m", Interval: 30 * time.Minute}, Created: at}); err != nil {
		t.Fatal(err)
	}

	list, err := s.TaskSchedules(t.Context())
	if err != nil || len(list) != 2 {
		t.Fatalf("listed %v, %v", list, err)
	}
	for _, got := range list {
		switch got.Task {
		case "write-the-docs":
			if got.When != "6h" || !got.Next.Equal(at.Add(6*time.Hour)) || got.Forgotten || got.Title != "write the docs" {
				t.Errorf("the scheduled task reads %+v", got)
			}
		case gone.ID:
			if !got.Forgotten {
				t.Errorf("a task the library does not hold is not forgotten: %+v", got)
			}
		}
	}

	if _, err := s.ScheduleTask(t.Context(), "write-the-docs", "1h"); !errors.Is(err, domain.ErrAlreadyScheduled) {
		t.Errorf("a second schedule answered %v", err)
	}
	if _, err := s.UnscheduleTask(t.Context(), "write-the-docs"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UnscheduleTask(t.Context(), "write-the-docs"); !errors.Is(err, agentrunapp.ErrNotScheduled) {
		t.Errorf("removing it twice answered %v", err)
	}
}
