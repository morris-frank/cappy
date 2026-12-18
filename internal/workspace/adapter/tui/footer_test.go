package tui

import (
	"errors"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// Every state the footer branches on draws its own keys, in this order of
// precedence: the find line, then an open schedule form, an error's words, the
// task form or scratch pad, the hotkey form and the answer form, then the
// showing tab's keys. A terminal wide enough that keyLine drops nothing pins
// the whole line.
func TestTheFooterDrawsEachStatesKeys(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		state func(*Model)
		want  string
	}{
		{"find line", func(m *Model) { m.filtering, m.view.query = true, "abc" }, "find: abc▏\n"},
		{"schedule form", func(m *Model) { m.scheduling.open = true }, "enter schedule · esc close\n"},
		{"error over the task form", func(m *Model) { m.err, m.form.open = errors.New("boom"), true }, "cappy-worker: boom\n"},
		{"scratch pad", func(m *Model) { m.form.open, m.form.batch = true, true }, "ctrl+s draft and save every line · enter new line · esc discard\n"},
		{"task form", func(m *Model) { m.form.open = true }, "enter draft · esc discard\n"},
		{"task form drafting", func(m *Model) { m.form.open, m.form.drafting = true, true }, "esc discard\n"},
		{"task form drafted", func(m *Model) { m.form.open, m.form.drafted = true, true }, "enter save · esc discard\n"},
		{"hotkey form", func(m *Model) { m.hotkeys.open = true }, "enter bind · ↑↓ target · esc close\n"},
		{"answer form, open question", func(m *Model) { m.answering.open = true }, "enter send · esc abandon\n"},
		{"answer form, options", func(m *Model) {
			m.answering.open, m.answering.q = true, OpenQuestion{Options: []string{"a", "b"}}
		}, "enter send · tab other · arrows choose · esc abandon\n"},
		{"cockpit", func(m *Model) { m.screen = screenCockpit }, "r refresh · ? help\n"},
		{"plan", func(m *Model) { m.screen = screenPlan }, "↑↓ scroll PLAN · r refresh · ? help\n"},
		{"quota", func(m *Model) { m.screen = screenQuota }, "↑↓ scroll · r refresh · ? help\n"},
		{"log", func(m *Model) { m.screen = screenLog }, "↑↓ scroll · ? help\n"},
		{"sessions", func(m *Model) { m.screen = screenSessions }, "↑↓ move · / filter · → focus transcript · enter copy path · ⇧enter copy markdown · r refresh · ? help\n"},
		{"sessions filter", func(m *Model) { m.screen, m.runFilter.focused = screenSessions, true }, "type filter · ↑↓ choose · enter complete · esc close the menu\n"},
		{"tasks find", func(m *Model) { m.screen, m.taskListFocus = screenTasks, false }, "type find · ↓ to the list · esc clear · ? help\n"},
		{"tasks list", func(m *Model) { m.screen, m.taskListFocus = screenTasks, true }, "↑↓ select · / find · f done · s start · d delete · c schedules · r refresh · ? help\n"},
		{"tasks done section", func(m *Model) {
			m.screen, m.taskListFocus, m.doneSection = screenTasks, true, true
		}, "↑↓ select · / find · f open · s start · d delete · c schedules · r refresh · ? help\n"},
		{"tasks schedules", func(m *Model) { m.screen, m.scheduleView = screenTasks, true }, "↑↓ select · enter edit · n new schedule · esc tasks · r refresh · ? help\n"},
		{"repos", func(m *Model) { m.screen = screenBoard }, "↑↓ move · / find · f needs you · s band · a all · o open PR · r refresh · x remove · p prune repo · v review · b desk key · ? help\n"},
		{"repos, a conflicting poller", func(m *Model) {
			m.screen, m.watchState.Conflict, m.watchState.PollerPID = screenBoard, true, 42
		}, "t stop poller · ↑↓ move · / find · f needs you · s band · a all · o open PR · r refresh · x remove · p prune repo · v review · b desk key · ? help\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := tabbedBoard(400, 32)
			tc.state(m)
			if got := ansi.Strip(m.footer()); got != tc.want {
				t.Errorf("footer\n got %q\nwant %q", got, tc.want)
			}
		})
	}
}
