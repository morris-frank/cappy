package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// PLAN is read at the workspace root under files.go's name, and one that is
// not there is an empty plan, not an error; LAUNCH's items are
// upcoming, and an absent LAUNCH is nothing upcoming, as it is for a wave.
func TestTheTasksTabReadsPlanAndLaunchAtTheWorkspaceRoot(t *testing.T) {
	root := t.TempDir()
	files := boardLoopFiles{root: root}

	if plan, err := files.Plan(t.Context()); err != nil || plan != "" {
		t.Errorf("an absent PLAN: %q, %v; want an empty plan", plan, err)
	}
	if order, err := files.PlanOrder(t.Context()); err != nil || len(order) != 0 {
		t.Errorf("an absent PLAN's order: %v, %v; want none", order, err)
	}
	if upcoming, err := files.Upcoming(t.Context()); err != nil || len(upcoming) != 0 {
		t.Errorf("an absent LAUNCH: %v, %v; want nothing upcoming", upcoming, err)
	}

	write := func(name, body string) {
		if err := os.WriteFile(workloopdomain.LoopFile(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(workloopdomain.PlanFile, "## Lane T — tasks [morris-frank/cappy] (x)\n")
	write(workloopdomain.LaunchFile, "feat/t\tT\tfinish the tab\n")

	plan, err := files.Plan(t.Context())
	if err != nil || !strings.Contains(plan, "Lane T") {
		t.Errorf("PLAN = %q, %v", plan, err)
	}
	upcoming, err := files.Upcoming(t.Context())
	if want := (tui.Upcoming{Branch: "feat/t", Lane: "T", Request: "finish the tab", Repos: []string{"morris-frank/cappy"}}); err != nil || len(upcoming) != 1 || !reflect.DeepEqual(upcoming[0], want) {
		t.Errorf("upcoming = %v, %v", upcoming, err)
	}
}

// The schedule's state is the host's units under CAPPY_LOOP_UNITS: installed
// while a loop timer is enabled, inactive while none is, and unknown with a
// reason where there is no host directory to read.
func TestTheTasksTabsScheduleStateIsTheHostsLoopUnits(t *testing.T) {
	t.Setenv(envLoopUnits, "")
	if state, err := newBoardLoopSchedule().ScheduleState(t.Context()); state != tui.ScheduleUnknown || err == nil || !strings.Contains(err.Error(), envLoopUnits) {
		t.Errorf("unset, the schedule is %v, %v; want unknown naming %s", state, err, envLoopUnits)
	}

	dir := t.TempDir()
	t.Setenv(envLoopUnits, dir)
	if state, err := newBoardLoopSchedule().ScheduleState(t.Context()); state != tui.ScheduleInactive || err != nil {
		t.Errorf("with no loop unit enabled the schedule is %v, %v; want inactive", state, err)
	}
	wants := filepath.Join(dir, "timers.target.wants")
	if err := os.MkdirAll(wants, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wants, "mario-loop-plan.timer"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if state, err := newBoardLoopSchedule().ScheduleState(t.Context()); state != tui.ScheduleInstalled || err != nil {
		t.Errorf("with the plan's timer enabled the schedule is %v, %v; want installed", state, err)
	}
}
