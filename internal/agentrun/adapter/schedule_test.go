package adapter_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// A schedule round-trips as it was written, a second one for the task is
// refused by the file already being there, and nothing lands in the library's
// directory, which the plan-on-task job watches.
func TestAScheduleIsStoredBesideTheLibraryAndNeverOverwritten(t *testing.T) {
	root := t.TempDir()
	lib := adapter.Library{Dir: filepath.Join(root, "tasks")}
	store := adapter.Schedules{Dir: filepath.Join(root, "schedules")}
	saved, _, err := app.SaveTask(context.Background(), lib, nil, "", "ship it", "", time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	if _, err := app.ScheduleTask(lib, store, saved.ID, "6h", at); err != nil {
		t.Fatalf("ScheduleTask: %v", err)
	}

	got, err := store.List()
	if err != nil || len(got) != 1 {
		t.Fatalf("List = %+v, %v", got, err)
	}
	if got[0].Task != saved.ID || got[0].When.Spec != "6h" || got[0].When.Interval != 6*time.Hour || !got[0].Created.Equal(at) {
		t.Fatalf("read back %+v", got[0])
	}
	if err := store.Create(domain.Schedule{Task: saved.ID, When: domain.When{Spec: "1h"}}); !errors.Is(err, domain.ErrAlreadyScheduled) {
		t.Fatalf("second Create err = %v, want ErrAlreadyScheduled", err)
	}
	entries, err := os.ReadDir(lib.Dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the library directory holds %v, want the task alone", entries)
	}

	if _, err := app.UnscheduleTask(store, saved.ID); err != nil {
		t.Fatalf("UnscheduleTask: %v", err)
	}
	if got, err := store.List(); err != nil || len(got) != 0 {
		t.Fatalf("List after removal = %+v, %v", got, err)
	}
}

// A schedule file that will not read fails the listing rather than being left
// out of it, since the watch would still find it.
func TestAnUnreadableScheduleFailsTheListing(t *testing.T) {
	store := adapter.Schedules{Dir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(store.Dir, "broken.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.List(); err == nil {
		t.Fatal("List read past an unreadable schedule")
	}
}

func TestAFireMarkIsReplacedAndNeverListedAsASchedule(t *testing.T) {
	dir := t.TempDir()
	marks := adapter.FireMarks{Dir: dir}
	if _, found, err := marks.Last("ship-it"); found || err != nil {
		t.Fatalf("Last before any mark = %v, %v", found, err)
	}
	first, second := time.Unix(1_800_000_000, 0).UTC(), time.Unix(1_800_003_600, 123_456_789).UTC()
	for _, at := range []time.Time{first, second} {
		if err := marks.Mark("ship-it", at); err != nil {
			t.Fatalf("Mark: %v", err)
		}
	}
	if got, found, err := marks.Last("ship-it"); !found || err != nil || !got.Equal(second) {
		t.Fatalf("Last = %s, %v, %v; want %s", got, found, err, second)
	}
	if listed, err := (adapter.Schedules{Dir: dir}).List(); err != nil || len(listed) != 0 {
		t.Errorf("List = %v, %v; a mark is not a schedule", listed, err)
	}
}
