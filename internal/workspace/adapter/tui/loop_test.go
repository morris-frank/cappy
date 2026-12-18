package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
)

type stubSchedule struct {
	state ScheduleState
	err   error
}

func (s *stubSchedule) ScheduleState(context.Context) (ScheduleState, error) { return s.state, s.err }

type stubLoopFiles struct {
	plan        string
	planErr     error
	upcoming    []Upcoming
	upcomingErr error
	order       []PlanItem
}

func (f stubLoopFiles) Plan(context.Context) (string, error) { return f.plan, f.planErr }
func (f stubLoopFiles) Upcoming(context.Context) ([]Upcoming, error) {
	return f.upcoming, f.upcomingErr
}
func (f stubLoopFiles) PlanOrder(context.Context) ([]PlanItem, error) { return f.order, nil }

// loopBoard is the plan tab with the loop wired and read once.
func loopBoard(t *testing.T, width int, opts ...Option) *Model {
	t.Helper()
	m := New(stubSource{}, append([]Option{
		onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(width, 33),
		WithTaskStates(stubTaskStates{list: TaskList{Tasks: []LibraryTask{savedTask("write the docs", TaskSaved)}}}),
	}, opts...)...)
	showTab(m, "plan")
	if cmd := m.refreshLibrary(); cmd != nil {
		m.Update(cmd())
	}
	if cmd := m.refreshLoop(); cmd != nil {
		m.Update(cmd())
	}
	return m
}

func TestTheInstallBadgeSaysInstalledInactiveOrUnknown(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		schedule *stubSchedule
		want     string
	}{
		{&stubSchedule{state: ScheduleInstalled}, "loop  installed"},
		{&stubSchedule{state: ScheduleInactive}, "loop  inactive"},
		{&stubSchedule{state: ScheduleUnknown}, "loop  unknown"},
		// An error is unknown whatever state came with it, and never inactive.
		{&stubSchedule{state: ScheduleInactive, err: errors.New("launchctl would not run")}, "loop  unknown"},
	} {
		m := loopBoard(t, 100, WithLoopSchedule(tc.schedule))
		heading := strings.Split(frame(m), "\n")[m.controlLine()]
		if !strings.Contains(heading, tc.want) {
			t.Errorf("state %d, err %v: the header does not say %q:\n%s", tc.schedule.state, tc.schedule.err, tc.want, heading)
		}
	}
}

func TestAnUnreadablePlanIsSaidAndNotDrawnEmpty(t *testing.T) {
	t.Parallel()
	m := loopBoard(t, 100, WithLoopFiles(stubLoopFiles{planErr: errors.New("open /ws/PLAN: no such file")}))
	got := frame(m)
	if !strings.Contains(got, "PLAN unreadable: open /ws/PLAN") {
		t.Errorf("an unreadable PLAN is not said:\n%s", got)
	}
	m = loopBoard(t, 100, WithLoopFiles(stubLoopFiles{plan: "## Lane T — tasks tab [morris-frank/cappy]\n- the badge"}))
	if got := frame(m); !strings.Contains(got, "Lane T — tasks tab") || !strings.Contains(got, "• the badge") {
		t.Errorf("the PLAN is not drawn in the pane:\n%s", got)
	}
}

func TestThePlanTabShowsTheLoopsHistoryNewestFirstAndWhatIsUpcoming(t *testing.T) {
	t.Parallel()
	launches := stubLaunches{rows: []Launch{
		{Summary: "mario agent work-integrator", LoopPass: "work-integrator", StartedAt: now.Add(-70 * time.Minute), FinishedAt: now.Add(-60 * time.Minute)},
		{Summary: "mario agent lane", Branch: "feat/a", StartedAt: now.Add(-3 * time.Hour), FinishedAt: now.Add(-2 * time.Hour)},
		{Summary: "mario agent work-orchestrator", LoopPass: "work-orchestrator", StartedAt: now.Add(-5 * time.Hour), FinishedAt: now.Add(-4 * time.Hour), Failed: true},
	}}
	m := loopBoard(t, 120, WithLaunches(launches), WithLoopFiles(stubLoopFiles{
		plan:     "PLAN",
		upcoming: []Upcoming{{Branch: "feat/tasks-tab", Lane: "T", Request: "finish the tasks tab"}},
	}))
	got := ansi.Strip(frame(m))
	row := func(words ...string) int {
		for i, l := range strings.Split(got, "\n") {
			if containsAll(l, words...) {
				return i
			}
		}
		return -1
	}
	integrator, orchestrator := row("work-integrator", "10m", "ok"), row("work-orchestrator", "1h", "failed")
	if integrator < 0 || orchestrator < 0 || integrator > orchestrator {
		t.Errorf("the history is not the loop's passes newest first:\n%s", got)
	}
	if strings.Contains(got, "feat/a") {
		t.Errorf("a launch that names no pass is drawn as the loop's:\n%s", got)
	}
	if row("T", "feat/tasks-tab", "next", "finish the tasks tab") < 0 {
		t.Errorf("LAUNCH's line is not upcoming:\n%s", got)
	}

	empty := loopBoard(t, 120, WithLaunches(stubLaunches{}), WithLoopFiles(stubLoopFiles{plan: "PLAN"}))
	if got := frame(empty); !strings.Contains(got, "no loop pass is recorded") || !strings.Contains(got, "LAUNCH names nothing to start") {
		t.Errorf("an empty history or LAUNCH is not said:\n%s", got)
	}
	failed := loopBoard(t, 120, WithLaunches(stubLaunches{err: errors.New("the run log would not open")}),
		WithLoopFiles(stubLoopFiles{upcomingErr: errors.New("a plan line needs tabs")}))
	if got := frame(failed); !strings.Contains(got, "run log unreadable") || !strings.Contains(got, "LAUNCH unreadable") {
		t.Errorf("an unreadable history or LAUNCH is not said:\n%s", got)
	}
}

func containsAll(s string, words ...string) bool {
	for _, w := range words {
		if !strings.Contains(s, w) {
			return false
		}
	}
	return true
}

// Wave history is a table whose outcome column is runlog's word under theme's
// mark, in the tone the word means.
func TestWaveHistoryDrawsEachOutcomeInThemesMarkAndTone(t *testing.T) {
	t.Parallel()
	m := loopBoard(t, 120, WithGlyphs(theme.NerdFont()), WithLaunches(stubLaunches{rows: []Launch{
		{Summary: "mario agent work-integrator", LoopPass: "work-integrator", StartedAt: now.Add(-time.Hour), FinishedAt: now},
		{Summary: "mario agent work-orchestrator", LoopPass: "work-orchestrator", StartedAt: now.Add(-time.Hour), FinishedAt: now, Failed: true},
	}}), WithLoopFiles(stubLoopFiles{plan: "PLAN"}))
	lines := m.historyLines(60, 10)
	head := ansi.Strip(lines[0])
	if !containsAll(head, "ended", "pass", "ran", "outcome") {
		t.Fatalf("the history has no table header: %q", head)
	}
	raw := strings.Join(lines, "\n")
	for _, want := range []string{
		m.parts.Tone(theme.StatusPositive, m.glyphs.Status(runlogapp.WordOK)),
		m.parts.Tone(theme.StatusNegative, m.glyphs.Status(runlogapp.WordFailed)),
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("the history does not draw %q in its tone:\n%s", ansi.Strip(want), ansi.Strip(raw))
		}
	}
	col := func(l string) int { return strings.Index(ansi.Strip(l), "work-") }
	if col(lines[2]) != col(lines[3]) || col(lines[2]) < 0 {
		t.Errorf("the pass column is not aligned:\n%s", ansi.Strip(raw))
	}
}

// What an upcoming item bundles is the library's titles for the tasks it
// names, highlighted, and its lane's repositories in their owners' ink.
func TestUpcomingShowsWhatEachItemBundles(t *testing.T) {
	t.Parallel()
	m := loopBoard(t, 160, WithLoopFiles(stubLoopFiles{
		plan:     "PLAN",
		upcoming: []Upcoming{{Branch: "feat/docs", Lane: "D", Request: "Library task write-the-docs: do it", Repos: []string{"morris-frank/cappy"}}},
		order:    []PlanItem{{Lane: "D", ID: "D2", Task: "unknown-task", State: "parked", Repos: []string{"morris-frank/cappy"}}},
	}))
	raw := strings.Join(m.upcomingLines(120, 10), "\n")
	for _, want := range []string{m.parts.Heading("write the docs"), m.parts.RepoNameAlone("morris-frank/cappy", 14), m.parts.Muted("unknown-task")} {
		if !strings.Contains(raw, want) {
			t.Errorf("upcoming does not draw %q:\n%s", ansi.Strip(want), ansi.Strip(raw))
		}
	}
	if strings.Contains(ansi.Strip(raw), "do it") {
		t.Errorf("a request naming a library task drew its words instead of its title:\n%s", ansi.Strip(raw))
	}
}

// Every line fits; wide, upcoming and wave history sit side by side under
// PLAN, and narrow the three are stacked in one column.
func TestEveryPlanTabLineFitsAndANarrowTerminalStacksIt(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a PLAN line long enough to need folding in any pane ", 4)
	launches := stubLaunches{rows: []Launch{{Summary: "mario agent x", LoopPass: "work-orchestrator-with-a-long-name", StartedAt: now.Add(-time.Hour), FinishedAt: now}}}
	for _, width := range []int{50, 60, 80, 100} {
		for _, s := range []*stubSchedule{{state: ScheduleInstalled}, {state: ScheduleInactive}, {err: errors.New("x")}} {
			m := loopBoard(t, width, WithLoopSchedule(s), WithLaunches(launches),
				WithLoopFiles(stubLoopFiles{plan: long + "\n" + long, upcoming: []Upcoming{{Branch: "feat/" + long, Lane: "T", Request: long, Repos: []string{"morris-frank/cappy"}}}}))
			got := frame(m)
			for _, line := range strings.Split(strings.TrimRight(got, "\n"), "\n") {
				if w := lipgloss.Width(line); w > width {
					t.Errorf("at %d columns a line is %d wide: %q", width, w, line)
				}
			}
			plan, up, hist := lineOf(got, "PLAN"), lineOf(got, "upcoming"), lineOf(got, "wave history")
			if plan < 0 || up <= plan || hist < up {
				t.Fatalf("at %d columns PLAN, upcoming and wave history are at rows %d, %d, %d:\n%s", width, plan, up, hist, got)
			}
			if side := up == hist; side != (width >= planColumnsFloor) {
				t.Errorf("at %d columns upcoming and wave history side by side is %v:\n%s", width, side, got)
			}
		}
	}
}

// The tasks tab's controls are the row under the tab bar: theme's new-task
// button first, no loop shield — that is the plan tab's — and the rule
// directly under them. The stats line under "cappy-worker" carries none of them. Every
// control drawn keeps its click there, and a button with no room is dropped
// whole.
func TestTheTasksControlsAreDrawnUnderTheTabBar(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		mark Option
	}{
		{"no mark", func(*Model) {}},
		{"marked", WithMark(testMark(t))},
	} {
		for _, width := range []int{50, 60, 80, 100} {
			m := loopBoard(t, width, tc.mark, WithLoopSchedule(&stubSchedule{state: ScheduleInactive}),
				WithTaskSaver(&stubSaver{}), WithTaskDrafter(drafted()), WithTaskSchedules(&stubTaskSchedules{}))
			showTab(m, "tasks")
			leaveTaskFind(m)
			lines := strings.Split(frame(m), "\n")
			if m.controlLine() != m.tabLine()+2 {
				t.Fatalf("%s at %d: the controls row is line %d, want %d under the tab bar", tc.name, width, m.controlLine(), m.tabLine()+2)
			}
			controls := lines[m.controlLine()]
			drawn := m.taskControls(m.width)
			if len(drawn) == 0 || drawn[0].col != m.controlCol() || !strings.Contains(controls, "n new task") {
				t.Errorf("%s at %d: the controls row = %q, want the new-task button first", tc.name, width, controls)
			}
			if strings.Contains(controls, "inactive") {
				t.Errorf("%s at %d: the controls row = %q still draws the loop's shield", tc.name, width, controls)
			}
			if got := strings.Trim(lines[m.tabLine()+3], "─ "); got != "" {
				t.Errorf("%s at %d: the line under the controls is %q, not the rule", tc.name, width, lines[m.tabLine()+3])
			}
			if strings.Contains(controls, "c schedule") != (len(drawn) == 2) {
				t.Errorf("%s at %d: the schedule button is drawn in part: %q", tc.name, width, controls)
			}

			clickOn(t, m, "n new task")
			if !m.form.open {
				t.Errorf("%s at %d: a click on the new-task button opened no form", tc.name, width)
			}
		}
	}
}

// longPlan is a PLAN far taller than any pane, each item numbered.
func longPlan() string {
	var b strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&b, "- plan line %03d\n", i)
	}
	return b.String()
}

// planBoard is the plan tab with two tasks and a PLAN taller than its window.
func planBoard(t *testing.T, plan string) *Model {
	t.Helper()
	return loopBoard(t, 100, WithLoopFiles(stubLoopFiles{plan: plan}), WithTaskStates(stubTaskStates{list: TaskList{Tasks: []LibraryTask{
		taskWithPrompt("write the docs", TaskSaved, "one paragraph per verb"),
		savedTask("fix the flake", TaskSaved),
	}}}))
}

// PLAN is the tab's top in one wide column, folded to its foot in planRoom
// lines, with upcoming and wave history beneath it.
func TestThePlanTabIsPlanOverUpcomingBesideHistory(t *testing.T) {
	t.Parallel()
	m := loopBoard(t, 100, WithLaunches(stubLaunches{}), WithLoopFiles(stubLoopFiles{plan: longPlan()}))
	got := ansi.Strip(frame(m))
	last := lineOf(got, fmt.Sprintf("plan line %03d", m.planRoom()))
	up := lineOf(got, "upcoming")
	if last < 0 || up != last+2 || lineOf(got, fmt.Sprintf("plan line %03d", m.planRoom()+1)) >= 0 {
		t.Errorf("PLAN does not fill planRoom = %d lines above upcoming:\n%s", m.planRoom(), got)
	}
	if x, _ := cellOf(t, m, "plan line 001"); x > m.geometry().content.Min.X+2 {
		t.Errorf("PLAN does not start at the tab's left edge, x = %d", x)
	}
	ux, _ := cellOf(t, m, "upcoming")
	hx, _ := cellOf(t, m, "wave history")
	if hx <= ux {
		t.Errorf("wave history is not beside upcoming: %d, %d", ux, hx)
	}
}

// The tasks tab keeps the task list and the selected task, and draws none of
// the loop: no PLAN, no upcoming, no wave history.
func TestTheTasksTabDrawsTheSelectedTaskAndNoneOfTheLoop(t *testing.T) {
	t.Parallel()
	m := planBoard(t, "## Lane T\n- the pane")
	if got := ansi.Strip(frame(m)); !strings.Contains(got, "Lane T") || strings.Contains(got, "## Lane T") {
		t.Errorf("the plan tab does not draw PLAN as markdown:\n%s", got)
	}
	showTab(m, "tasks")
	leaveTaskFind(m)
	got := ansi.Strip(frame(m))
	for _, gone := range []string{"PLAN", "Lane T", "upcoming", "wave history"} {
		if strings.Contains(got, gone) {
			t.Errorf("the tasks tab still draws %q:\n%s", gone, got)
		}
	}
	if pane := ansi.Strip(m.libraryPreview()); !strings.Contains(pane, "write the docs") || !strings.Contains(got, "one paragraph per verb") {
		t.Errorf("the details pane is not the selected task, its prompt beside the list:\n%s\n%s", pane, got)
	}
	if _, ok := m.screenFrame().Bounds(theme.RegionQuickview); !ok {
		t.Error("the tasks tab drew no details pane under its list")
	}
	key(m, "down")
	if pane := ansi.Strip(m.libraryPreview()); !strings.Contains(pane, "fix the flake") {
		t.Errorf("down did not bring the next task into the details pane:\n%s", pane)
	}
}

// A PLAN taller than its window says which lines it shows and draws a
// scrollbar; the arrows, end and g scroll it, PLAN being the tab's one focus.
func TestALongPlanScrollsByKeysUnderAVisibleCue(t *testing.T) {
	t.Parallel()
	m := planBoard(t, longPlan())
	got := ansi.Strip(frame(m))
	if !strings.Contains(got, "plan line 001") || strings.Contains(got, "plan line 100") || !strings.Contains(got, "of 100") || !strings.Contains(got, "┃") {
		t.Fatalf("a long PLAN is not windowed under a cue:\n%s", got)
	}
	key(m, "down")
	if got := ansi.Strip(frame(m)); strings.Contains(got, "plan line 001") || !strings.Contains(got, "2–") {
		t.Errorf("down did not scroll PLAN a line:\n%s", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	if got := ansi.Strip(frame(m)); !strings.Contains(got, "plan line 100") {
		t.Errorf("end did not scroll PLAN to its foot:\n%s", got)
	}
	key(m, "g")
	if m.planOffset != 0 {
		t.Errorf("g left PLAN at %d", m.planOffset)
	}
}

func TestAPlanThatFitsDrawsNoScrollCue(t *testing.T) {
	t.Parallel()
	got := ansi.Strip(frame(planBoard(t, "one line")))
	if strings.Contains(got, " of 1") || strings.Contains(got, "┃") {
		t.Errorf("a PLAN that fits is drawn as scrollable:\n%s", got)
	}
}

// The wheel scrolls PLAN on its tab, and on the tasks tab moves the list's
// selection and scrolls no PLAN.
func TestTheWheelScrollsThePlanAndTheTaskList(t *testing.T) {
	t.Parallel()
	m := planBoard(t, longPlan())
	x, y := cellOf(t, m, "plan line 001")
	for range 3 {
		wheel(t, m, x, y, 1)
	}
	if m.planOffset != 3 {
		t.Errorf("three notches over PLAN scrolled it to %d", m.planOffset)
	}
	showTab(m, "tasks")
	leaveTaskFind(m)
	x, y = cellOf(t, m, "unknown    write the docs")
	wheel(t, m, x, y, 1)
	if task, _ := m.selectedTask(); task.ID != "fix-the-flake" {
		t.Errorf("the wheel over the list selected %q", task.ID)
	}
	if m.planOffset != 3 {
		t.Error("the wheel over the list scrolled PLAN")
	}
}

// PLAN's open items are drawn under LAUNCH as a tree: a chain indents, a fork
// hangs both children under one parent, a merged item is gone, and an item
// behind two open ones is drawn once, under the last.
func TestUpcomingDrawsPlansOpenItemsAsATreeWithinItsRows(t *testing.T) {
	t.Parallel()
	order := []PlanItem{
		{Lane: "Sg", ID: "Sg1", Task: "the-spike", State: "merged"},
		{Lane: "Sg", ID: "Sg2", Task: "measure-the-token", State: "parked", Behind: []string{"Sg1"}},
		{Lane: "Sg", ID: "Sg3", Task: "register-a-client", State: "parked", Behind: []string{"Sg2"}},
		{Lane: "Sg", ID: "Sg4", Task: "add-cappy-login", State: "in-flight", Behind: []string{"Sg2", "Sg3"}},
		{Lane: "Dz", ID: "Dz7", Task: "build-the-urls", State: "parked", Behind: []string{"Sg4"}},
		{Lane: "Dz", ID: "Dz8", Task: "run-setup", State: "ready", Behind: []string{"Sg1", "Sg4"}},
		{Lane: "Dz", ID: "Dz1", Task: "set-the-secrets", State: "ready"},
	}
	m := loopBoard(t, 120, WithLoopFiles(stubLoopFiles{
		plan:     "PLAN",
		upcoming: []Upcoming{{Branch: "feat/tasks-tab", Lane: "T", Request: "finish the tasks tab"}},
		order:    order,
	}))
	lines := m.upcomingLines(80, 20)
	if head := ansi.Strip(lines[0]); !containsAll(head, "lane", "item", "state", "bundles", "repos") {
		t.Fatalf("upcoming has no table header: %q", head)
	}
	var got []string
	for _, l := range lines[2:] {
		got = append(got, strings.Join(strings.Fields(ansi.Strip(l)), " "))
	}
	want := []string{
		"T feat/tasks-tab next finish the tasks tab",
		"Sg Sg2 parked measure-the-token",
		"Sg └ Sg3 parked register-a-client",
		"Sg └ Sg4 in-flight add-cappy-login",
		"Dz └ Dz7 parked build-the-urls",
		"Dz └ Dz8 ready run-setup",
		"Dz Dz1 ready set-the-secrets",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("upcoming =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	indent := func(id string) int {
		for _, l := range lines {
			if i := strings.Index(ansi.Strip(l), id); i >= 0 {
				return i
			}
		}
		return -1
	}
	if indent("Sg2") >= indent("Sg3") || indent("Sg3") >= indent("Sg4") || indent("Sg4") >= indent("Dz7") || indent("Dz7") != indent("Dz8") {
		t.Errorf("the tree does not indent each child under its parent:\n%s", ansi.Strip(strings.Join(lines, "\n")))
	}

	block := m.upcomingBlock(30, 6)
	if len(block) != 6 {
		t.Fatalf("upcoming takes %d rows, want 6", len(block))
	}
	for _, l := range block {
		if w := ansi.StringWidth(l); w > 30 {
			t.Errorf("a line is %d cells, wider than 30: %q", w, ansi.Strip(l))
		}
	}
	if last := ansi.Strip(block[len(block)-1]); !strings.HasPrefix(strings.TrimSpace(last), "+ ") {
		t.Errorf("a tree taller than its rows does not say what it cut: %q", last)
	}
}
