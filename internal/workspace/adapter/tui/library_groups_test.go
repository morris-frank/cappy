package tui

import (
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// groupedTasks lists each state twice, interleaved and in reverse of the
// order the groups are drawn.
func groupedTasks() []LibraryTask {
	return []LibraryTask{
		taskWithPrompt("done one", TaskDone, "draw it"),
		taskWithPrompt("unknown one", TaskStateUnknown, "draw it"),
		taskWithPrompt("saved one", TaskSaved, "draw it"),
		taskWithPrompt("running one", TaskRunning, "fix it"),
		taskWithPrompt("done two", TaskDone, "draw it"),
		taskWithPrompt("unknown two", TaskStateUnknown, "draw it"),
		taskWithPrompt("saved two", TaskSaved, "fix it"),
		taskWithPrompt("running two", TaskRunning, "draw it"),
	}
}

// shownList is the rows as headings and titles, in the order they are drawn.
func shownList(m *Model) []string {
	var out []string
	for _, r := range m.shownRows() {
		if r.spacer {
			continue
		}
		if r.heading {
			out = append(out, "# "+r.state.String()+" · "+strconv.Itoa(r.count))
			continue
		}
		out = append(out, r.task.Title)
	}
	return out
}

func sameList(t *testing.T, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("rows %q, want %q", got, want)
	}
}

func TestTheLibraryIsGroupedRunningSavedUnknownDoneInTheLibrarysOrder(t *testing.T) {
	t.Parallel()
	m := findBoard(t, groupedTasks())
	sameList(t, shownList(m), []string{
		"# running · 2", "running one", "running two",
		"# saved · 2", "saved one", "saved two",
		"# unknown · 2", "unknown one", "unknown two",
	})
	if got := frame(m); !strings.Contains(got, "running · 2") || !strings.Contains(got, "done · 2 · f shows them") {
		t.Errorf("the headings and the done section's line are not drawn:\n%s", got)
	}
	key(m, "down")
	key(m, "f")
	sameList(t, shownList(m), []string{"# done · 2", "done one", "done two"})
	if got := frame(m); !strings.Contains(got, "open · 6 · f goes back") {
		t.Errorf("the done section does not name the open one:\n%s", got)
	}
}

func TestTheFindFieldNarrowsWithinGroupsAndAnEmptiedGroupLosesItsHeading(t *testing.T) {
	t.Parallel()
	m := findBoard(t, groupedTasks())
	typeText(m, "fix")
	sameList(t, shownList(m), []string{
		"# running · 1", "running one",
		"# saved · 1", "saved two",
	})
}

func TestTheSelectionNeverLandsOnAHeading(t *testing.T) {
	t.Parallel()
	m := findBoard(t, groupedTasks())
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	check := func(how string) {
		t.Helper()
		task, ok := m.selectedTask()
		if !ok {
			t.Fatalf("after %s the selection is on a heading, at %d", how, m.libraryCursor)
		}
		if got := previewPane(t, m); !strings.Contains(got, task.Title) {
			t.Fatalf("after %s the preview does not show %q:\n%s", how, task.Title, got)
		}
	}
	check("down from the field")
	if task, _ := m.selectedTask(); task.Title != "running one" {
		t.Errorf("down from the field selected %q, want the first task under its heading", task.Title)
	}
	var seen []string
	for range len(m.shownRows()) {
		task, _ := m.selectedTask()
		if len(seen) == 0 || seen[len(seen)-1] != task.Title {
			seen = append(seen, task.Title)
		}
		key(m, "down")
		check("down")
	}
	if len(seen) != len(groupedTasks())-2 {
		t.Errorf("j visited %q, want every open task once and no done one", seen)
	}
	for range 2 {
		m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: m.width / 2, Y: m.geometry().content.Min.Y + 4})
		if task, _ := m.selectedTask(); task.State == TaskDone {
			t.Fatalf("the wheel scrolled out of the open section onto %q", task.Title)
		}
	}
	for range len(groupedTasks()) - 3 {
		key(m, "up")
		check("up")
	}
	if !m.taskListFocus {
		t.Fatal("k left the list before the first task")
	}
	if task, _ := m.selectedTask(); task.Title != "running one" {
		t.Errorf("k to the top selected %q, want the first task", task.Title)
	}
	key(m, "up")
	if m.taskListFocus {
		t.Error("up from the first task did not return to the field")
	}
}

// f is the one key across: into the done section's first task, through it
// and never back out of it but by f again.
func TestFIsTheOnlyKeyBetweenTheOpenAndDoneSections(t *testing.T) {
	t.Parallel()
	m := findBoard(t, groupedTasks())
	key(m, "down")
	key(m, "f")
	if task, _ := m.selectedTask(); task.Title != "done one" {
		t.Fatalf("f selected %q, want the first done task", task.Title)
	}
	if !strings.Contains(frame(m), "f open") {
		t.Errorf("the key hints do not say f goes back to the open section:\n%s", frame(m))
	}
	key(m, "down")
	key(m, "down")
	if task, _ := m.selectedTask(); task.Title != "done two" {
		t.Errorf("down ran past the done section to %q", task.Title)
	}
	key(m, "up")
	key(m, "up")
	if !m.doneSection {
		t.Error("up left the done section")
	}
	key(m, "down")
	key(m, "f")
	if task, _ := m.selectedTask(); task.Title != "running one" {
		t.Errorf("f back selected %q, want the first open task", task.Title)
	}
}
