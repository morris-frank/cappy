package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// stubTaskSchedules is the schedule store as the tab sees it: a listing, a
// parse, and the two writes, each counted.
type stubTaskSchedules struct {
	list      []TaskSchedule
	err       error
	storeErr  error
	scheduled map[string]string
	removed   []string
}

func (s *stubTaskSchedules) TaskSchedules(context.Context) ([]TaskSchedule, error) {
	return s.list, s.err
}

func (s *stubTaskSchedules) CheckWhen(when string) error {
	if when == "every tuesday" {
		return errors.New("a schedule is a five-field cron expression or an interval such as 6h")
	}
	return nil
}

func (s *stubTaskSchedules) ScheduleTask(_ context.Context, task, when string) (string, error) {
	if s.storeErr != nil {
		return "", s.storeErr
	}
	if s.scheduled == nil {
		s.scheduled = map[string]string{}
	}
	s.scheduled[task] = when
	s.list = append(s.list, TaskSchedule{Task: task, When: when, Next: now.Add(time.Hour)})
	return task + " scheduled every " + when, nil
}

func (s *stubTaskSchedules) UnscheduleTask(_ context.Context, task string) (string, error) {
	if s.storeErr != nil {
		return "", s.storeErr
	}
	s.removed = append(s.removed, task)
	return task + " unscheduled", nil
}

// scheduleBoard is the tasks tab with the library and the schedule store
// wired and read once.
func scheduleBoard(t *testing.T, width int, schedules *stubTaskSchedules, opts ...Option) *Model {
	t.Helper()
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{
		savedTask("write the docs", TaskSaved),
		savedTask("fix the flake", TaskSaved),
	}}}, append([]Option{WithSize(width, 40), WithTaskSchedules(schedules)}, opts...)...)
	if cmd := m.refreshSchedules(); cmd != nil {
		m.Update(cmd())
	}
	return m
}

// openTheScheduleForm is c, the schedule view, then n, a new schedule.
func openTheScheduleForm(m *Model) { key(m, "c"); key(m, "n") }

// editTheSchedule is c, then enter on the first schedule.
func editTheSchedule(m *Model) { key(m, "c"); enter(m) }

func enter(m *Model) (tea.Model, tea.Cmd) {
	return m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
}

// lineWith is the first stripped line of got holding want.
func lineWith(t *testing.T, got, want string) string {
	t.Helper()
	for _, line := range strings.Split(ansi.Strip(got), "\n") {
		if strings.Contains(line, want) {
			return line
		}
	}
	t.Fatalf("%q is not drawn:\n%s", want, ansi.Strip(got))
	return ""
}

// The task list draws no schedule; c puts the schedules in its place, and esc
// puts the tasks back.
func TestTheScheduleViewTakesTheTaskListsPlaceAndEscReturns(t *testing.T) {
	t.Parallel()
	m := scheduleBoard(t, 100, &stubTaskSchedules{list: []TaskSchedule{
		{Task: "write-the-docs", Title: "write the docs", When: "0 9 * * 1-5", Next: now.Add(3 * time.Hour)},
	}})
	if got := frame(m); strings.Contains(got, "schedules · 1") {
		t.Errorf("the task list draws the schedules:\n%s", got)
	}
	key(m, "c")
	got := frame(m)
	if !strings.Contains(got, "schedules · 1") || strings.Contains(got, "unknown    fix the flake") {
		t.Errorf("c did not put the schedules in the task list's place:\n%s", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if got := frame(m); m.scheduleView || !strings.Contains(got, "unknown    fix the flake") {
		t.Errorf("esc did not return to the task list:\n%s", got)
	}
}

// Each cron field is a column of its own, aligned across rows under its
// header, the schedule said in words beside it; an interval leaves the
// fields blank and says its interval; the next fire and a forgotten task are
// said as before.
func TestTheSchedulesAreATableOfAlignedCronFieldsWithWords(t *testing.T) {
	t.Parallel()
	m := scheduleBoard(t, 120, &stubTaskSchedules{list: []TaskSchedule{
		{Task: "write-the-docs", Title: "write the docs", When: "0 9 * * 1-5", Next: now.Add(3 * time.Hour)},
		{Task: "fix-the-flake", Title: "fix the flake", When: "30 14 1 * *", Next: now.Add(50 * time.Hour)},
		{Task: "gone-task", When: "6h", Forgotten: true},
	}})
	key(m, "c")
	got := frame(m)
	head := []rune(lineWith(t, got, "dow"))
	first, second := []rune(lineWith(t, got, "write the docs")), []rune(lineWith(t, got, "fix the flake"))
	for _, c := range []struct{ head, a, b string }{{"min", "0", "30"}, {"hour", "9", "14"}, {"dom", "*", "1"}, {"dow", "1-5", "*"}} {
		col := len([]rune(string(head)[:strings.Index(string(head), c.head)]))
		if !strings.HasPrefix(string(first[col:]), c.a) || !strings.HasPrefix(string(second[col:]), c.b) {
			t.Errorf("the %s column is not aligned:\n%s\n%s\n%s", c.head, string(head), string(first), string(second))
		}
	}
	for _, want := range []string{"every weekday at 09:00", "on day 1 of every month at 14:30", "every 6h", "in 3h", "gone-task", "forgotten"} {
		if !strings.Contains(got, want) {
			t.Errorf("the view does not say %q:\n%s", want, got)
		}
	}
}

func TestScheduleWordsReadTheCommonShapesAndQuoteTheRest(t *testing.T) {
	t.Parallel()
	for when, want := range map[string]string{
		"0 9 * * 1-5":    "every weekday at 09:00",
		"15 7 * * *":     "every day at 07:15",
		"0 18 * * 0,6":   "every weekend at 18:00",
		"0 8 * * 1":      "every Monday at 08:00",
		"0 8 * * 1,3":    "every Monday, Wednesday at 08:00",
		"*/15 * * * *":   "every day every 15 minutes",
		"5 * * * *":      "every day hourly at :05",
		"0 */6 * * *":    "every day every 6 hours at :00",
		"0 0 1 1 *":      "every 1 January at 00:00",
		"0 9 1-7 * 1":    "on day 1-7 of month * or weekday 1 at 09:00",
		"*/5 9-17 * * *": "every day every 5 minutes in hour 9-17",
		"30m":            "every 30m",
	} {
		if got := scheduleWords(when); got != want {
			t.Errorf("scheduleWords(%q) = %q, want %q", when, got, want)
		}
	}
}

func TestNothingScheduledIsSaid(t *testing.T) {
	t.Parallel()
	m := scheduleBoard(t, 100, &stubTaskSchedules{})
	key(m, "c")
	if got := frame(m); !strings.Contains(got, "nothing is scheduled") {
		t.Errorf("an empty store is not said:\n%s", got)
	}
}

func TestAnUnreadableScheduleStoreIsSaidAndNotDrawnEmpty(t *testing.T) {
	t.Parallel()
	m := scheduleBoard(t, 100, &stubTaskSchedules{err: errors.New("schedules/x.json: permission denied")})
	key(m, "c")
	got := frame(m)
	if !strings.Contains(got, "schedules unreadable") {
		t.Errorf("the failed read is not said:\n%s", got)
	}
	if strings.Contains(got, "nothing is scheduled") {
		t.Errorf("an unreadable store is drawn as empty:\n%s", got)
	}
}

// n is a new task in the task list and a new schedule in the schedule view,
// over a task nothing schedules yet; up and down on the form choose another.
func TestNIsANewTaskInTheListAndANewScheduleInTheView(t *testing.T) {
	t.Parallel()
	m := scheduleBoard(t, 100, &stubTaskSchedules{list: []TaskSchedule{{Task: "write-the-docs", When: "6h"}}},
		WithTaskSaver(&stubSaver{}), WithTaskDrafter(drafted()))
	key(m, "n")
	if !m.form.open || m.scheduling.open {
		t.Fatal("n in the task list did not open the new-task form")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	key(m, "c")
	key(m, "n")
	if m.form.open || !m.scheduling.open || m.scheduling.task != "fix-the-flake" {
		t.Fatalf("n in the schedule view did not open a new schedule over the unscheduled task: %q", m.scheduling.task)
	}
	if got := frame(m); !strings.Contains(got, "new schedule · fix the flake") {
		t.Errorf("the form does not name the task:\n%s", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.scheduling.task != "fix-the-flake" {
		t.Errorf("down chose %q, a task already scheduled", m.scheduling.task)
	}
}

// Enter on a schedule is its task's form, which says its schedule now.
func TestEnterOnAScheduleOpensItsForm(t *testing.T) {
	t.Parallel()
	m := scheduleBoard(t, 100, &stubTaskSchedules{list: []TaskSchedule{
		{Task: "write-the-docs", Title: "write the docs", When: "6h", Next: now.Add(time.Hour)},
		{Task: "fix-the-flake", Title: "fix the flake", When: "0 9 * * *", Next: now.Add(time.Hour)},
	}})
	key(m, "c")
	key(m, "down")
	enter(m)
	if !m.scheduling.open || m.scheduling.task != "fix-the-flake" {
		t.Fatalf("enter did not open the selected schedule's form: %q", m.scheduling.task)
	}
	if got := frame(m); !strings.Contains(got, "0 9 * * * · next in 1h") {
		t.Errorf("the form does not say the schedule now:\n%s", got)
	}
}

func TestSAsksAndOnlyYStoresTheSchedule(t *testing.T) {
	t.Parallel()
	s := &stubTaskSchedules{}
	m := scheduleBoard(t, 100, s)
	openTheScheduleForm(m)
	if !m.scheduling.open || m.scheduling.task != "write-the-docs" {
		t.Fatalf("s did not open the form for the selected task: %+v", m.scheduling)
	}
	typeText(m, "6h")
	enter(m)
	if m.confirming.kind != scheduleTask {
		t.Fatal("enter on a when did not ask")
	}
	if got := frame(m); !strings.Contains(got, `schedule write-the-docs on "6h"?`) {
		t.Errorf("the question does not name the task and the when:\n%s", got)
	}
	if len(s.scheduled) != 0 {
		t.Fatal("the question stored before it was answered")
	}
	_, cmd := m.Update(keyPress("y"))
	if s.scheduled["write-the-docs"] != "6h" {
		t.Fatalf("y stored %v", s.scheduled)
	}
	if cmd != nil {
		m.Update(cmd())
	}
	if m.scheduling.open || m.Declined() {
		t.Error("a stored schedule left the form open or reads as declined")
	}
	if got := frame(m); !strings.Contains(got, "write-the-docs scheduled every 6h") {
		t.Errorf("the tab does not say what was stored:\n%s", got)
	}
}

func TestARefusedWhenIsShownOnTheFormAndAsksNothing(t *testing.T) {
	t.Parallel()
	s := &stubTaskSchedules{}
	m := scheduleBoard(t, 100, s)
	openTheScheduleForm(m)
	typeText(m, "every tuesday")
	enter(m)
	if m.confirming.open() {
		t.Fatal("an unparsable when was asked about")
	}
	if got := frame(m); !m.scheduling.open || !strings.Contains(got, "five-field cron expression") {
		t.Errorf("the refusal is not on the form:\n%s", got)
	}
}

func TestAStoreThatRefusesIsShownOnTheForm(t *testing.T) {
	t.Parallel()
	s := &stubTaskSchedules{storeErr: errors.New("write-the-docs is already scheduled")}
	m := scheduleBoard(t, 100, s)
	openTheScheduleForm(m)
	typeText(m, "6h")
	enter(m)
	m.Update(keyPress("y"))
	if got := frame(m); !m.scheduling.open || !strings.Contains(got, "already scheduled") {
		t.Errorf("the store's refusal is not on the form:\n%s", got)
	}
}

// An empty when on a scheduled task is the unschedule, asked like the other.
func TestAnEmptyWhenOnAScheduledTaskAsksToUnscheduleAndYRemovesIt(t *testing.T) {
	t.Parallel()
	s := &stubTaskSchedules{list: []TaskSchedule{{Task: "write-the-docs", When: "6h", Next: now.Add(time.Hour)}}}
	m := scheduleBoard(t, 100, s)
	editTheSchedule(m)
	if got := frame(m); !strings.Contains(got, "enter unschedule") {
		t.Errorf("the form does not offer the unschedule:\n%s", got)
	}
	enter(m)
	if m.confirming.kind != unscheduleTask {
		t.Fatal("enter on an empty when did not ask to unschedule")
	}
	m.Update(keyPress("y"))
	if len(s.removed) != 1 || s.removed[0] != "write-the-docs" {
		t.Errorf("y removed %v", s.removed)
	}
}

func TestAnEmptyWhenOnANewScheduleAsksNothing(t *testing.T) {
	t.Parallel()
	m := scheduleBoard(t, 100, &stubTaskSchedules{})
	openTheScheduleForm(m)
	enter(m)
	if m.confirming.open() {
		t.Error("an empty when on an unscheduled task asked something")
	}
}

func TestDecliningAScheduleStoresNothingAndIsTheCommandsOutcome(t *testing.T) {
	t.Parallel()
	s := &stubTaskSchedules{}
	m := scheduleBoard(t, 100, s)
	openTheScheduleForm(m)
	typeText(m, "6h")
	enter(m)
	key(m, "n")
	if len(s.scheduled) != 0 {
		t.Error("a decline stored the schedule")
	}
	if !m.Declined() || m.scheduling.open {
		t.Error("a decline is not the command's outcome or left the form open")
	}
}

func TestEscClosesTheScheduleFormAndAnswersNothing(t *testing.T) {
	t.Parallel()
	m := scheduleBoard(t, 100, &stubTaskSchedules{})
	openTheScheduleForm(m)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.scheduling.open || m.Declined() {
		t.Error("esc left the form open or answered a question nobody asked")
	}
}

func TestTheButtonsOpenTheViewANewScheduleAndGoBack(t *testing.T) {
	t.Parallel()
	m := scheduleBoard(t, 100, &stubTaskSchedules{}, WithTaskSaver(&stubSaver{}), WithTaskDrafter(drafted()))
	clickOn(t, m, "c schedules")
	if !m.scheduleView {
		t.Fatal("a click on the schedules button did not open the schedule view")
	}
	clickOn(t, m, "esc tasks")
	if m.scheduleView {
		t.Fatal("a click on the tasks button did not return to the task list")
	}
	clickOn(t, m, "c schedules")
	clickOn(t, m, "n new schedule")
	if !m.scheduling.open || m.scheduling.task != "write-the-docs" {
		t.Error("a click on the new schedule button did not open the form")
	}
}

func TestEveryScheduleLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a-long-task-id-", 8)
	for _, width := range []int{50, 60, 80} {
		for _, s := range []*stubTaskSchedules{
			{list: []TaskSchedule{
				{Task: long, Title: strings.ReplaceAll(long, "-", " "), When: "0 9 * * 1-5", Next: now.Add(50 * time.Hour)},
				{Task: long + "x", When: "6h", Forgotten: true},
				{Task: "write-the-docs", When: "30m", Next: now.Add(10 * time.Minute)},
			}},
			{err: errors.New(strings.Repeat("an unreadable store ", 10))},
		} {
			m := scheduleBoard(t, width, s, WithLoopSchedule(&stubSchedule{state: ScheduleInactive}),
				WithTaskSaver(&stubSaver{}), WithTaskDrafter(drafted()))
			key(m, "c")
			frames := []string{frame(m)}
			key(m, "n")
			typeText(m, "every tuesday")
			enter(m)
			frames = append(frames, frame(m))
			if s.err == nil && !strings.Contains(frames[0], "write-t") {
				t.Errorf("at %d columns the view lost its schedule:\n%s", width, frames[0])
			}
			for _, got := range frames {
				for _, line := range strings.Split(strings.TrimRight(got, "\n"), "\n") {
					if w := lipgloss.Width(line); w > width {
						t.Errorf("at %d columns a line is %d wide: %q", width, w, line)
					}
				}
			}
		}
	}
}
