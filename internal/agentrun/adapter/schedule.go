package adapter

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/atomicfile"
)

// Schedules stores each saved task's schedule as one JSON file named by the
// task's id, in a directory beside the library rather than inside it: the
// work loop's plan-on-task job watches the library's directory and fires on
// every entry added, and a schedule is not a task landing — nor is the file
// atomicfile stages it through.
type Schedules struct {
	Dir string // e.g. DataDir()/schedules
}

// scheduleFile is the on-disk shape, explicit so a domain field rename cannot orphan a file already written.
// Only the spec is stored; the interval is parsed from it on the way back.
type scheduleFile struct {
	Task    string    `json:"task"`
	When    string    `json:"when"`
	Created time.Time `json:"created"`
}

func (s Schedules) path(id string) (string, error) {
	if id == "" || strings.ContainsAny(id, `/\.`) {
		return "", fmt.Errorf("agentrun: %q is not a saved-task id", id)
	}
	return filepath.Join(s.Dir, id+".json"), nil
}

// Create writes schedule through atomicfile.WriteNew, so a schedule already
// there is domain.ErrAlreadyScheduled and never overwritten.
func (s Schedules) Create(schedule domain.Schedule) error {
	path, err := s.path(schedule.Task)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return fmt.Errorf("agentrun: create schedule dir: %w", err)
	}
	body, err := json.MarshalIndent(scheduleFile{Task: schedule.Task, When: schedule.When.Spec, Created: schedule.Created}, "", "  ")
	if err != nil {
		return fmt.Errorf("agentrun: encode schedule %q: %w", schedule.Task, err)
	}
	switch err := atomicfile.WriteNew(path, append(body, '\n'), 0o644); {
	case errors.Is(err, atomicfile.ErrExists):
		return fmt.Errorf("%w: %s", domain.ErrAlreadyScheduled, schedule.Task)
	case err != nil:
		return fmt.Errorf("agentrun: write schedule %q: %w", schedule.Task, err)
	}
	return nil
}

// Get loads the schedule of id.
func (s Schedules) Get(id string) (domain.Schedule, bool, error) {
	path, err := s.path(id)
	if err != nil {
		return domain.Schedule{}, false, err
	}
	body, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return domain.Schedule{}, false, nil
		}
		return domain.Schedule{}, false, fmt.Errorf("agentrun: read schedule %q: %w", id, err)
	}
	var file scheduleFile
	if err := json.Unmarshal(body, &file); err != nil {
		return domain.Schedule{}, false, fmt.Errorf("agentrun: parse schedule %q: %w", id, err)
	}
	when, err := domain.ParseWhen(file.When)
	if err != nil {
		return domain.Schedule{}, false, fmt.Errorf("agentrun: schedule %q: %w", id, err)
	}
	return domain.Schedule{Task: file.Task, When: when, Created: file.Created}, true, nil
}

// List returns every schedule by task id. Unlike the library's List, a file
// that will not read fails the listing: a schedule left out of it is one
// somebody believes is gone while the watch still fires it.
func (s Schedules) List() ([]domain.Schedule, error) {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("agentrun: list schedules: %w", err)
	}
	var schedules []domain.Schedule
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if e.IsDir() || !ok || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		schedule, found, err := s.Get(id)
		if err != nil {
			return nil, err
		}
		if found {
			schedules = append(schedules, schedule)
		}
	}
	sort.Slice(schedules, func(i, j int) bool { return schedules[i].Task < schedules[j].Task })
	return schedules, nil
}

// Delete removes the schedule of id; one already gone is not an error.
func (s Schedules) Delete(id string) error {
	path, err := s.path(id)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("agentrun: delete schedule %q: %w", id, err)
	}
	return nil
}

// Schedules implements app.ScheduleStore.
var _ app.ScheduleStore = Schedules{}

// FireMarks keeps when the watch last acted on each schedule as one file per
// task under Dir/fired — a directory List skips, so a mark is never read as a
// schedule. A mark is a position and not custody, so it is replaced through
// atomicfile.Replace rather than written once. It keeps the nanoseconds: a
// mark cut to the second can fall before the fire time it covers, and that
// fire time is then due again on the next tick.
type FireMarks struct {
	Dir string // the Schedules directory
}

func (m FireMarks) path(id string) (string, error) {
	path, err := Schedules{Dir: filepath.Join(m.Dir, "fired")}.path(id)
	return strings.TrimSuffix(path, ".json"), err
}

// Last reads the mark of id; none is not an error.
func (m FireMarks) Last(id string) (time.Time, bool, error) {
	path, err := m.path(id)
	if err != nil {
		return time.Time{}, false, err
	}
	body, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("agentrun: read fire mark %q: %w", id, err)
	}
	at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(body)))
	if err != nil {
		return time.Time{}, false, fmt.Errorf("agentrun: parse fire mark %q: %w", id, err)
	}
	return at, true, nil
}

// Mark records at as the last time the watch acted on id.
func (m FireMarks) Mark(id string, at time.Time) error {
	path, err := m.path(id)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("agentrun: create fire mark dir: %w", err)
	}
	if err := atomicfile.Replace(path, []byte(at.Format(time.RFC3339Nano)+"\n"), 0o644); err != nil {
		return fmt.Errorf("agentrun: write fire mark %q: %w", id, err)
	}
	return nil
}

// FireMarks implements app.ScheduleMarks.
var _ app.ScheduleMarks = FireMarks{}
