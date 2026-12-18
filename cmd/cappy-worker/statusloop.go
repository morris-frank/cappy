package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	workloopadapter "github.com/morris-frank/cappy/internal/workloop/adapter"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// The tasks tab's work-loop half: the schedule's state, read from the worker
// host's units, and the loop's files at the workspace root.

// envLoopUnits names the worker host's /etc/systemd/system as bound read-only
// into cappy-worker's container, where the deployment's Terraform stacks/core/worker
// (local.loop_jobs), the schedule's one owner, enables the loop's timers.
const envLoopUnits = "CAPPY_LOOP_UNITS"

// loopLogDir is where the jobs write: `wave`'s --budget reads the wave pid
// file in the same place, and its pacing flags its hold and its boost, so
// a second opinion about the path would be a schedule writing logs the loop's
// own steps cannot find. It is the XDG state directory's.
func loopLogDir() string {
	return filepath.Join(os.Getenv("HOME"), ".local", "state", "mario-work-loop")
}

// boardLoopSchedule is tui.LoopSchedule over the host's units.
type boardLoopSchedule struct{ units workloopadapter.HostUnits }

func newBoardLoopSchedule() boardLoopSchedule {
	return boardLoopSchedule{units: workloopadapter.HostUnits{Dir: os.Getenv(envLoopUnits)}}
}

// ScheduleState is unknown with the reason where the host's units cannot be
// read: inactive would say the host runs no loop, which nothing measured.
func (s boardLoopSchedule) ScheduleState(ctx context.Context) (tui.ScheduleState, error) {
	if s.units.Dir == "" {
		return tui.ScheduleUnknown, fmt.Errorf("%s is unset, so no host's loop units are here to read", envLoopUnits)
	}
	installed, err := s.units.Installed(ctx)
	switch {
	case err != nil:
		return tui.ScheduleUnknown, err
	case installed:
		return tui.ScheduleInstalled, nil
	}
	return tui.ScheduleInactive, nil
}

// boardLoopFiles is tui.LoopFiles over PLAN and LAUNCH at the workspace root,
// named by workloop/domain's files.go and read nowhere else.
type boardLoopFiles struct{ root string }

// Plan is the file's text. An absent PLAN is an empty plan, as an absent
// LAUNCH is nothing upcoming: a workspace the orchestrator never planned in,
// the worker's included, has planned nothing. Any other failure is said.
func (f boardLoopFiles) Plan(context.Context) (string, error) {
	body, err := os.ReadFile(workloopdomain.LoopFile(f.root, workloopdomain.PlanFile))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// Upcoming is LAUNCH's items through the wave's own reader, so an absent
// LAUNCH is nothing upcoming for the tab exactly as it is for a wave.
func (f boardLoopFiles) Upcoming(ctx context.Context) ([]tui.Upcoming, error) {
	items, err := workloopadapter.PlanFile{Path: workloopdomain.LoopFile(f.root, workloopdomain.LaunchFile)}.Items(ctx)
	if err != nil {
		return nil, err
	}
	repos := f.laneRepos(ctx)
	upcoming := make([]tui.Upcoming, 0, len(items))
	for _, item := range items {
		upcoming = append(upcoming, tui.Upcoming{Branch: item.Branch, Lane: item.Lane, Request: item.Request, Repos: repos[item.Lane]})
	}
	return upcoming, nil
}

// PlanOrder is PLAN's item bullets through the loop's own parser, which
// skips what it cannot read; only a PLAN that will not open fails.
func (f boardLoopFiles) PlanOrder(ctx context.Context) ([]tui.PlanItem, error) {
	plan, err := f.Plan(ctx)
	if err != nil {
		return nil, err
	}
	repos := f.laneRepos(ctx)
	var order []tui.PlanItem
	for _, item := range workloopdomain.ParsePlanOrder(plan) {
		var pulls []tui.PlanPull
		for _, ref := range item.Pulls {
			pulls = append(pulls, tui.PlanPull{Ref: ref, URL: workloopdomain.PullURL(os.Getenv("CAPPY_GITHUB_OWNER"), ref)})
		}
		order = append(order, tui.PlanItem{Lane: item.Lane, ID: item.ID, Task: item.Task, State: item.State, Behind: item.Behind, Repos: repos[item.Lane], Note: item.Note, Pulls: pulls})
	}
	return order, nil
}

// laneRepos is each PLAN lane's repository set by lane id, through the wave's
// own header parser. A PLAN the parser refuses names no set, so its items draw
// no repositories rather than ones guessed from the malformed header.
func (f boardLoopFiles) laneRepos(ctx context.Context) map[string][]string {
	plan, err := f.Plan(ctx)
	if err != nil {
		return nil
	}
	lanes, err := workloopdomain.ParseLanes(plan)
	if err != nil {
		return nil
	}
	repos := make(map[string][]string, len(lanes))
	for _, l := range lanes {
		repos[l.ID] = l.Repos
	}
	return repos
}
