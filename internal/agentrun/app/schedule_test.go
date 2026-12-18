package app_test

import (
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// storedSchedules holds schedules by id and counts writes, refusing a second
// create for one id as the real store does.
type storedSchedules struct {
	schedules map[string]domain.Schedule
	writes    int
}

func (s *storedSchedules) Create(schedule domain.Schedule) error {
	if _, ok := s.schedules[schedule.Task]; ok {
		return domain.ErrAlreadyScheduled
	}
	s.schedules[schedule.Task] = schedule
	s.writes++
	return nil
}

func (s *storedSchedules) Get(id string) (domain.Schedule, bool, error) {
	schedule, ok := s.schedules[id]
	return schedule, ok, nil
}

func (s *storedSchedules) List() ([]domain.Schedule, error) {
	var all []domain.Schedule
	for _, schedule := range s.schedules {
		all = append(all, schedule)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Task < all[j].Task })
	return all, nil
}

func (s *storedSchedules) Delete(id string) error {
	delete(s.schedules, id)
	s.writes++
	return nil
}

func noSchedules() *storedSchedules {
	return &storedSchedules{schedules: map[string]domain.Schedule{}}
}

func TestAScheduleIsStoredForASavedTaskAndLaunchesNothing(t *testing.T) {
	store := noSchedules()
	at := time.Unix(1_800_000_000, 0)
	got, err := app.ScheduleTask(libraryHolding("ship-it"), store, "ship-it", "0  9 * * 1-5", at)
	if err != nil {
		t.Fatalf("ScheduleTask: %v", err)
	}
	stored := store.schedules["ship-it"]
	if stored != got || stored.When.Spec != "0 9 * * 1-5" || !stored.Created.Equal(at) {
		t.Fatalf("stored %+v, answered %+v", stored, got)
	}
}

func TestSchedulingAnUnknownTaskOrAnUnparsableWhenIsRefused(t *testing.T) {
	for _, tt := range []struct {
		name, id, when string
		want           error
	}{
		{"unknown slug", "nobody-saved-this", "6h", app.ErrUnknownSavedTask},
		{"not a slug", "../ship-it", "6h", app.ErrUnknownSavedTask},
		{"not a schedule", "ship-it", "tomorrow", domain.ErrNotASchedule},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := noSchedules()
			if _, err := app.ScheduleTask(libraryHolding("ship-it"), store, tt.id, tt.when, time.Unix(0, 0)); !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if store.writes != 0 {
				t.Fatal("a refused schedule was written")
			}
		})
	}
}

func TestASecondScheduleForOneTaskIsAConflictAndTheSameOneIsANoOp(t *testing.T) {
	lib, store := libraryHolding("ship-it"), noSchedules()
	if _, err := app.ScheduleTask(lib, store, "ship-it", "6h", time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ScheduleTask(lib, store, "ship-it", "6h", time.Unix(2, 0)); err != nil {
		t.Fatalf("the same schedule again: %v", err)
	}
	if _, err := app.ScheduleTask(lib, store, "ship-it", "0 9 * * *", time.Unix(3, 0)); !errors.Is(err, domain.ErrAlreadyScheduled) {
		t.Fatalf("err = %v, want ErrAlreadyScheduled", err)
	}
	if got := store.schedules["ship-it"]; store.writes != 1 || got.When.Spec != "6h" || !got.Created.Equal(time.Unix(1, 0)) {
		t.Fatalf("the first schedule was replaced or rewritten: writes %d, %+v", store.writes, got)
	}
}

func TestUnschedulingRemovesTheScheduleEvenOfAForgottenTask(t *testing.T) {
	store := noSchedules()
	store.schedules["forgotten"] = domain.Schedule{Task: "forgotten", When: domain.When{Spec: "6h", Interval: 6 * time.Hour}}

	removed, err := app.UnscheduleTask(store, "forgotten")
	if err != nil || removed.When.Spec != "6h" {
		t.Fatalf("UnscheduleTask = %+v, %v", removed, err)
	}
	if _, ok := store.schedules["forgotten"]; ok {
		t.Fatal("the schedule is still stored")
	}
	if _, err := app.UnscheduleTask(store, "forgotten"); !errors.Is(err, app.ErrNotScheduled) {
		t.Fatalf("second removal err = %v, want ErrNotScheduled", err)
	}
	if _, err := app.UnscheduleTask(store, "../forgotten"); !errors.Is(err, app.ErrUnknownSavedTask) {
		t.Fatalf("non-slug err = %v, want ErrUnknownSavedTask", err)
	}
}
