package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// The find field is theme's text input: its prompt edge after the word find,
// focused once / is pressed, the typed words its value.
func TestTheTaskFindFieldIsThemesTextInput(t *testing.T) {
	t.Parallel()
	m := findBoard(t, findTasks())
	if !m.taskFind.Focused() {
		t.Fatal("the find field is not focused after /")
	}
	typeText(m, "fx 3")
	if got := ansi.Strip(frame(m)); !strings.Contains(got, "find │ fx 3") {
		t.Errorf("the find field is not theme's text input:\n%s", got)
	}
	if m.taskFind.Value() != "fx 3" {
		t.Errorf("the field holds %q, want the typed letters and digit", m.taskFind.Value())
	}
}

// The library is theme's list: the selected task is marked by the one
// selection bar once the list has focus, and no row is marked while the
// find field has it.
func TestTheLibraryListMarksTheSelectionWithThemesBar(t *testing.T) {
	t.Parallel()
	m := findBoard(t, findTasks())
	if strings.Contains(ansi.Strip(frame(m)), theme.SelectionBar+" ") {
		t.Errorf("a row is marked while the find field has focus:\n%s", frame(m))
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	_, y := cellOf(t, m, "unknown    write the docs")
	if line := ansi.Strip(strings.Split(frame(m), "\n")[y]); !strings.HasPrefix(strings.TrimLeft(line, " "), theme.SelectionBar) {
		t.Errorf("the selected task = %q, want theme's selection bar first", line)
	}
	if strings.Contains(frame(m), "▸") {
		t.Errorf("the old cursor is still drawn:\n%s", frame(m))
	}
}

// The schedules are theme's table: a header over its heavy rule, one row per
// schedule, the selected one under theme's selection bar.
func TestTheSchedulesAreThemesTable(t *testing.T) {
	t.Parallel()
	// Narrower than the right column, whose task block names its schedule too.
	m := scheduleBoard(t, 70, &stubTaskSchedules{list: []TaskSchedule{
		{Task: "write-the-docs", Title: "write the docs", When: "0 9 * * 1-5", Next: now.Add(3 * time.Hour)},
	}})
	key(m, "c")
	got := ansi.Strip(frame(m))
	_, y := cellOf(t, m, "every weekday")
	lines := strings.Split(got, "\n")
	if head := lines[y-2]; !strings.Contains(head, "dow") || !strings.Contains(head, "next") {
		t.Errorf("the table has no header over its rows: %q", head)
	}
	if !strings.HasPrefix(strings.TrimSpace(lines[y-1]), "━") {
		t.Errorf("the header is not over theme's heavy rule: %q", lines[y-1])
	}
	if !strings.HasPrefix(strings.TrimLeft(lines[y], " "), theme.SelectionBar) {
		t.Errorf("the selected schedule is not under theme's selection bar: %q", lines[y])
	}
}

// The new-task form is theme's text area, in its rounded box, holding the
// typed words.
func TestTheTaskFormIsThemesTextArea(t *testing.T) {
	t.Parallel()
	m := savable(&stubSaver{}, drafted(), 100)
	key(m, "n")
	typeText(m, "the runlog test flakes")
	got := ansi.Strip(frame(m))
	if !strings.Contains(got, "╭") || !strings.Contains(got, "the runlog test flakes") {
		t.Errorf("the form is not theme's text area:\n%s", got)
	}
	if m.form.field.Value() != "the runlog test flakes" {
		t.Errorf("the field holds %q", m.form.field.Value())
	}
}

// The schedule's when and the desk key's chord are theme's text inputs.
func TestTheWhenAndChordFieldsAreThemesTextInputs(t *testing.T) {
	t.Parallel()
	m := scheduleBoard(t, 100, &stubTaskSchedules{})
	openTheScheduleForm(m)
	typeText(m, "6h")
	if got := ansi.Strip(frame(m)); !strings.Contains(got, "│ 6h") || m.scheduling.field.Value() != "6h" {
		t.Errorf("the when is not theme's text input:\n%s", got)
	}

	h := bindable(&stubBinder{}, 100)
	key(h, "b")
	typeText(h, "ctrl+k")
	if got := ansi.Strip(frame(h)); !strings.Contains(got, "│ ctrl+k") || h.hotkeys.field.Value() != "ctrl+k" {
		t.Errorf("the chord is not theme's text input:\n%s", got)
	}
	if strings.Contains(frame(h), "› ") {
		t.Errorf("the old cursor is still drawn:\n%s", frame(h))
	}
}

// [n new task] and [c schedules] are theme's buttons and the loop's state, on
// the plan tab, is theme's shield, each still clickable where it is drawn.
func TestTheTaskControlsAreThemesButtonsAndTheLoopAShield(t *testing.T) {
	t.Parallel()
	m := scheduleBoard(t, 100, &stubTaskSchedules{}, WithLoopSchedule(&stubSchedule{state: ScheduleInactive}),
		WithTaskSaver(&stubSaver{}), WithTaskDrafter(drafted()))
	if cmd := m.refreshLoop(); cmd != nil {
		m.Update(cmd())
	}
	raw := m.Render()
	for _, want := range []string{m.newTaskButton().View, m.scheduleButton().View} {
		if !strings.Contains(raw, composed(want)) {
			t.Errorf("the header does not draw %q", ansi.Strip(want))
		}
	}
	showTab(m, "plan")
	if want := m.parts.Shield("loop", "inactive", theme.StatusWarning).View; !strings.Contains(m.Render(), composed(want)) {
		t.Errorf("the plan tab does not draw %q", ansi.Strip(want))
	}
	showTab(m, "tasks")
	leaveTaskFind(m)
	x, y := cellOf(t, m, "c schedules")
	click(m, x, y)
	if !m.scheduleView {
		t.Error("a click on the schedules button opened no schedule view")
	}
}

// The schedule and unschedule questions are theme's modals: only y goes
// ahead, and any other key is the command's decline.
func TestTheTasksConfirmsAreThemesModals(t *testing.T) {
	t.Parallel()
	stored := &stubTaskSchedules{list: []TaskSchedule{{Task: "write-the-docs", When: "6h"}}}
	sm := scheduleBoard(t, 100, stored)
	editTheSchedule(sm)
	enter(sm)
	x, y := cellOf(t, sm, "unschedule write-the-docs?")
	if hit := sm.screenFrame().Hit(x, y); hit.Region != theme.RegionModal {
		t.Errorf("the unschedule question is in region %q, want the modal", hit.Region)
	}
}

// The selected task's preview is the quickview, never a hover-card: a prompt
// runs to many lines, and a card under the row would hide the rows below it.
func TestTheTaskPreviewIsTheQuickview(t *testing.T) {
	t.Parallel()
	m := libraryBoard(t, stubTaskStates{list: TaskList{Tasks: []LibraryTask{
		taskWithPrompt("write the docs", TaskSaved, "one paragraph per verb"),
	}}}, WithSize(60, 32))
	x, y := cellOf(t, m, "one paragraph per verb")
	if hit := m.screenFrame().Hit(x, y); hit.Region != theme.RegionQuickview {
		t.Errorf("the prompt is in region %q, want the quickview", hit.Region)
	}
	if m.overlays().Hover != nil {
		t.Error("a hover-card covers the library")
	}
}

// The plan tab's blocks are theme's section headers, and a PLAN that would
// not read is theme's unreadable empty state.
func TestTheLoopPaneDrawsOnThemesSections(t *testing.T) {
	t.Parallel()
	m := loopBoard(t, 100, WithLoopFiles(stubLoopFiles{planErr: errors.New("open /ws/PLAN: no such file")}))
	got := ansi.Strip(frame(m))
	for _, want := range []string{
		ansi.Strip(m.parts.SectionHeader("PLAN", "", "", 20)),
		ansi.Strip(m.parts.EmptyState(theme.EmptyUnreadable, "PLAN unreadable").View),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the pane has no %q:\n%s", want, got)
		}
	}
}
