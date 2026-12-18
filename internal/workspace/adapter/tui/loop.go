package tui

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// The work loop's readings, drawn on the plan tab (plan.go): whether its
// schedule is installed, as theme's shield on the tab's controls row, the
// current PLAN, the loop's recorded launches, and what LAUNCH says starts
// next. The cockpit reads the same state for its cards.
//
// Every one of the four is a reading that can fail, and each failure is said
// where its answer would be drawn. A schedule nobody could read is UNKNOWN and
// never inactive, since inactive says the host runs no loop. A PLAN that would
// not read is said with its reason and never drawn empty, because an empty
// pane reads as a loop with nothing planned.
//
// The plan tab writes nothing: the schedule is the worker host's
// (the deployment's Terraform, stacks/core/worker), never installed from here.

// ScheduleState is whether the loop's schedule is installed. The zero
// value is unknown, so a reading nobody took says exactly that.
type ScheduleState int

const (
	ScheduleUnknown ScheduleState = iota
	ScheduleInstalled
	ScheduleInactive
)

// LoopSchedule reads the work loop's schedule: installed, inactive or
// unknown, from wherever the composition root says it runs.
type LoopSchedule interface {
	ScheduleState(ctx context.Context) (ScheduleState, error)
}

// Upcoming is one line of LAUNCH: an item the orchestrator decided should
// begin now. This package's own value, for the reason Launch is.
type Upcoming struct {
	Branch  string
	Lane    string
	Request string
	// Repos is the lane's repository set as PLAN's header writes it, none
	// where PLAN names no set for the lane or would not parse.
	Repos []string
}

// LoopFiles reads the loop's files at the workspace root: PLAN as its text,
// and LAUNCH as its items.
//
// PLAN is read under workloop/domain's files.go names and said with its
// reason when it will not read; an absent PLAN is an empty one. LAUNCH's items come
// through the wave's own PlanFile, and an absent LAUNCH is nothing upcoming,
// as it is for a wave. PlanOrder is PLAN's item bullets, and one that will
// not read draws nothing beside LAUNCH.
type LoopFiles interface {
	Plan(ctx context.Context) (string, error)
	Upcoming(ctx context.Context) ([]Upcoming, error)
	PlanOrder(ctx context.Context) ([]PlanItem, error)
}

// PlanItem is one item bullet of PLAN — its lane, id, task, state word and
// the item ids it is behind — this package's own value, for the reason
// Upcoming is. The order is PLAN's, read by the work loop's own parser where
// LoopFiles is composed, since this package may not import it.
type PlanItem struct {
	Lane, ID, Task, State string
	Behind                []string
	// Repos is the item's lane's repository set, as Upcoming's is.
	Repos []string
	Note  string
	Pulls []PlanPull
}

// PlanPull is a pull request an item names: the reference as PLAN wrote
// it, and its link, empty where the repository is not known.
type PlanPull struct{ Ref, URL string }

// WithLoopSchedule is what makes the loop's shield more than absent. A board
// built without one draws no shield.
func WithLoopSchedule(schedule LoopSchedule) Option {
	return func(m *Model) { m.schedule = schedule }
}

// WithLoopFiles is what fills the plan tab's PLAN and upcoming.
func WithLoopFiles(files LoopFiles) Option {
	return func(m *Model) { m.loopFiles = files }
}

// loopState is one read of all four.
type loopState struct {
	read        bool
	schedule    ScheduleState
	plan        string
	planErr     error
	upcoming    []Upcoming
	upcomingErr error
	history     []Launch
	historyErr  error
	// order is PLAN's items, none where they would not read.
	order []PlanItem
	// drawn is plan as markdown at drawnWidth, kept because glamour is too
	// slow to run on every frame; a new read is a new state, so it goes too.
	drawn      []string
	drawnWidth int
}

type loopMsg struct{ state loopState }

// refreshLoop reads the schedule, the loop's files and the run log's launches
// off the renderer's goroutine. The launches are the sessions tab's own
// Launches port, narrowed here to the loop's passes, so the log is walked by
// one reader and never a second. The history is newest first; a lane
// carries no About, so it is not drawn as the loop's.
func (m *Model) refreshLoop() tea.Cmd {
	schedule, files, launches := m.schedule, m.loopFiles, m.launchSource
	if schedule == nil && files == nil && launches == nil {
		return nil
	}
	return func() tea.Msg {
		ctx := context.Background()
		s := loopState{read: true}
		if schedule != nil {
			// An error is unknown, whatever state came with it.
			if state, err := schedule.ScheduleState(ctx); err == nil {
				s.schedule = state
			}
		}
		if files != nil {
			s.plan, s.planErr = files.Plan(ctx)
			s.upcoming, s.upcomingErr = files.Upcoming(ctx)
			s.order, _ = files.PlanOrder(ctx)
		}
		if launches != nil {
			all, err := launches.AgentLaunches(ctx)
			s.historyErr = err
			for _, l := range all {
				// Only a pass names itself; a wave's lanes carry no About, so
				// they are not drawn as the loop's rather than guessed at.
				if l.LoopPass != "" {
					s.history = append(s.history, l)
				}
			}
		}
		return loopMsg{state: s}
	}
}

// refreshTasksTab is everything the tasks tab draws, its questions too.
func (m *Model) refreshTasksTab() tea.Cmd {
	return tea.Batch(m.refreshLibrary(), m.refreshSchedules(), m.refreshQuestions(), m.refreshOpenSummary())
}

// refreshPlanTab is everything the plan tab draws: the loop, and the library
// its upcoming items' task titles come from.
func (m *Model) refreshPlanTab() tea.Cmd {
	return tea.Batch(m.refreshLoop(), m.refreshLibrary())
}

// loopShield is the loop schedule's state as theme's shield, drawn after the
// buttons: installed, inactive, unknown, or
// still being read, each in words so none reads as another with colour
// stripped. A board with no schedule wired draws none.
func (m *Model) loopShield() (theme.Piece, bool) {
	if m.schedule == nil {
		return theme.Piece{}, false
	}
	switch {
	case !m.loop.read:
		return m.parts.Shield("loop", "reading", theme.StatusInfo), true
	case m.loop.schedule == ScheduleInstalled:
		return m.parts.Shield("loop", "installed", theme.StatusPositive), true
	case m.loop.schedule == ScheduleInactive:
		return m.parts.Shield("loop", "inactive", theme.StatusWarning), true
	}
	return m.parts.Shield("loop", "unknown", theme.StatusInfo), true
}

// empty is one of a pane's absences as theme's empty state, cut to width.
func (m *Model) empty(k theme.EmptyKind, text string, width int) []string {
	return []string{theme.Truncate(m.parts.EmptyState(k, text).View, width)}
}

type treeRow struct {
	item  PlanItem
	depth int
}

// planTree orders the items not yet merged depth first: an item hangs under
// the last open item it is behind — "behind Sg2, Sg3" names the nearest last —
// and one behind nothing open is a root.
// An item in a cycle has no root to hang from, so it is drawn as one.
func planTree(items []PlanItem) []treeRow {
	open := map[string]bool{}
	var todo []PlanItem
	for _, it := range items {
		if it.State != "merged" && it.State != "done" && !open[it.ID] {
			open[it.ID] = true
			todo = append(todo, it)
		}
	}
	children := map[string][]PlanItem{}
	var roots []PlanItem
	for _, it := range todo {
		parent := ""
		for _, b := range it.Behind {
			if open[b] && b != it.ID {
				parent = b
			}
		}
		if parent == "" {
			roots = append(roots, it)
		} else {
			children[parent] = append(children[parent], it)
		}
	}
	var rows []treeRow
	drawn := map[string]bool{}
	var walk func(PlanItem, int)
	walk = func(it PlanItem, depth int) {
		if drawn[it.ID] {
			return
		}
		drawn[it.ID] = true
		rows = append(rows, treeRow{it, depth})
		for _, c := range children[it.ID] {
			walk(c, depth+1)
		}
	}
	for _, it := range append(roots, todo...) {
		walk(it, 0)
	}
	return rows
}
