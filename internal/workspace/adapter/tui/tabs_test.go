package tui

import (
	"strings"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/charmbracelet/x/ansi"
)

// underlined says the strip on view's row line marks label as showing by the
// one mark that survives stripped styling: the heavy stretch of the rule
// under it.
func underlined(view string, line int, label string) bool {
	rows := strings.Split(ansi.Strip(view), "\n")
	if line+1 >= len(rows) {
		return false
	}
	i := strings.Index(rows[line], " "+label)
	if i < 0 {
		return false
	}
	x, w := ansi.StringWidth(rows[line][:i]), ansi.StringWidth(label)+2
	return ansi.Cut(rows[line+1], x, x+w) == strings.Repeat("━", w)
}

// tabbedBoard is the fixture board with every tab's source wired, so a test
// can turn to any of them and find something drawn.
func tabbedBoard(width, height int) *Model {
	return New(stubSource{},
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(width, height),
		WithLaunches(stubLaunches{rows: []Launch{launch("feat/tabs", "mario agent claude", time.Hour)}}),
		WithPace(stubPace{pacing: Pacing{Agents: 2, Reason: "2 subscription(s) with quota left"}}),
		WithTaskStates(stubTaskStates{list: TaskList{Tasks: []LibraryTask{savedTask("write the tabs down", TaskSaved)}}}),
		WithQuota(&stubQuota{board: quotaFixture}),
		WithQuestions(&stubQuestions{list: openQuestions()}),
	)
}

func pressTab(m *Model, shift bool) {
	msg := tea.KeyPressMsg{Code: tea.KeyTab}
	if shift {
		msg.Mod = tea.ModShift
	}
	m.Update(msg)
}

// The board opens on the cockpit, and tab walks every tab in the strip's
// order and wraps; shift+tab walks it back.
func TestTabAndShiftTabStepThroughEveryTabAndWrap(t *testing.T) {
	t.Parallel()
	m := tabbedBoard(100, 32)
	if m.tabName() != "cockpit" {
		t.Fatalf("the board opened on %q, want cockpit", m.tabName())
	}

	var forward []string
	for range tabs {
		pressTab(m, false)
		forward = append(forward, m.tabName())
	}
	if got := strings.Join(forward, " "); got != "repos tasks plan sessions quota log cockpit" {
		t.Errorf("tab walked %q", got)
	}

	pressTab(m, true)
	if m.tabName() != "log" {
		t.Errorf("shift+tab from the cockpit reached %q, want log", m.tabName())
	}
}

// A digit jumps to the tab it numbers in the strip.
func TestADigitJumpsToTheTabItNumbers(t *testing.T) {
	t.Parallel()
	m := tabbedBoard(100, 32)
	for i, tb := range tabs {
		leaveTaskFind(m)
		key(m, string(rune('1'+i)))
		if m.screen != tb.screen {
			t.Errorf("%d reached %q, want %q", i+1, m.tabName(), tb.name)
		}
	}
}

// Every tab is named in the strip on every tab, and in the help on every tab:
// a screen reachable only by a key nobody listed is the defect this replaced.
func TestEveryTabIsListedInTheStripAndInTheHelp(t *testing.T) {
	t.Parallel()
	m := tabbedBoard(100, 40)
	for i := range tabs {
		leaveTaskFind(m)
		key(m, string(rune('1'+i)))

		shown := frame(m)
		strip := strings.Split(shown, "\n")[m.tabLine()]
		key(m, "?")
		help := frame(m)
		key(m, "?")

		for _, tb := range tabs {
			if !strings.Contains(strip, tb.name) {
				t.Errorf("on %s the strip %q does not name %s", m.tabName(), strip, tb.name)
			}
			if !strings.Contains(help, tb.name) {
				t.Errorf("on %s the help does not name %s:\n%s", m.tabName(), tb.name, help)
			}
		}
		if !underlined(shown, m.tabLine(), string(rune('1'+i))+" "+m.tabName()) {
			t.Errorf("the strip %q does not mark %s as showing with styling stripped", strip, m.tabName())
		}
	}
}

// A click on a tab in the strip switches to it, at the column the renderer put
// it — read off the frame, so the test clicks where an operator would.
func TestClickingATabInTheStripSwitchesToIt(t *testing.T) {
	t.Parallel()
	m := tabbedBoard(100, 32)
	for _, name := range []string{"sessions", "tasks", "plan", "quota", "log", "repos", "cockpit"} {
		strip := strings.Split(frame(m), "\n")[m.tabLine()]
		col := strings.Index(strip, name)
		if col < 0 {
			t.Fatalf("the strip %q has no %s", strip, name)
		}
		click(m, col, m.tabLine())
		if m.tabName() != name {
			t.Errorf("a click on %s reached %s", name, m.tabName())
		}
	}
}

// While the board is asking, nothing switches the tab under the question: y
// would otherwise answer about a row the operator can no longer see.
func TestNeitherAClickNorATabKeySwitchesTabsUnderAnOpenQuestion(t *testing.T) {
	t.Parallel()
	m := removable(&stubRemover{})
	selectBranch(t, m, "object-store")
	key(m, "x")
	if !m.confirming.open() {
		t.Fatal("x did not ask")
	}

	click(m, strings.Index(strings.Split(frame(m), "\n")[m.tabLine()], "sessions"), m.tabLine())
	if m.screen != screenBoard || !m.confirming.open() {
		t.Errorf("a click on the strip left screen %q, confirming %v", m.tabName(), m.confirming.open())
	}

	pressTab(m, false)
	if m.screen != screenBoard {
		t.Errorf("tab under an open question reached %q", m.tabName())
	}
	if !m.Declined() {
		t.Error("tab was not the declining answer every non-y key is")
	}
}

// Every shortcut the help lists, on every tab, is lowercase — and the capitals
// that used to turn the board over, review, bind a key now do nothing.
func TestEveryShortcutIsLowercase(t *testing.T) {
	t.Parallel()
	m := tabbedBoard(100, 32)
	for i := range tabs {
		key(m, string(rune('1'+i)))
		for _, line := range append(tabHelp(), m.screenHelp()...) {
			for _, r := range line[0] {
				if unicode.IsUpper(r) {
					t.Errorf("on %s the help lists %q, which is not lowercase", m.tabName(), line[0])
				}
			}
		}
	}

	m = tabbedBoard(100, 32)
	showTab(m, "repos")
	for _, k := range []string{"W", "A", "T", "R", "H", "G"} {
		key(m, k)
		if m.screen != screenBoard || m.confirming.open() || m.hotkeys.open {
			t.Errorf("%s still does something: screen %q, confirming %v", k, m.tabName(), m.confirming.open())
		}
	}
}

// The theme's rule, across every tab and its help: a line fits the terminal it
// is read on, at the widths cappy promises.
func TestEveryTabFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 60, 80} {
		m := tabbedBoard(width, 32)
		WithWatch(&stubWatch{state: WatchState{Conflict: true, PollerPID: 4242}})(m)
		m.burn, m.burnRead = BurnReading{Known: true, Ratio: 12.5}, true
		for i := range tabs {
			key(m, string(rune('1'+i)))
			for _, helping := range []bool{false, true} {
				m.helping = helping
				for _, line := range strings.Split(strings.TrimRight(frame(m), "\n"), "\n") {
					if got := lipgloss.Width(line); got > width {
						t.Errorf("at %d columns on %s (help %v) a line is %d wide: %q", width, m.tabName(), helping, got, line)
					}
				}
			}
			m.helping = false
		}
	}
}

// The quota and log tabs draw no title row under the strip: the strip
// already names the tab, so the rule follows it and the line goes to the tab's
// body.
func TestTheQuotaAndLogTabsDrawNoTitleRowUnderTheStrip(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"quota", "log"} {
		m := tabbedBoard(80, 32)
		showTab(m, name)
		lines := strings.Split(strings.TrimRight(frame(m), "\n"), "\n")
		if got := strings.Trim(lines[m.tabLine()+2], "─ "); got != "" {
			t.Errorf("on %s the line under the strip is %q, not the rule", name, lines[m.tabLine()+2])
		}
		if len(lines) != 32 {
			t.Errorf("on %s the frame is %d lines, not the terminal's 32", name, len(lines))
		}
	}
}

// Esc backs out of one thing and never quits; ctrl+c, ctrl+q and ctrl+d quit
// every tab, whatever is open over it — help, the find, the task form.
func TestEscQuitsNoTabAndTheControlKeysQuitEvery(t *testing.T) {
	t.Parallel()
	quits := func(m *Model, k tea.KeyPressMsg) bool {
		_, cmd := m.Update(k)
		if cmd == nil {
			return false
		}
		_, ok := cmd().(tea.QuitMsg)
		return ok
	}
	opens := map[string]func(*Model){
		"nothing": func(*Model) {},
		"help":    func(m *Model) { key(m, "?") },
		"a find":  func(m *Model) { key(m, "/") },
		"a form":  func(m *Model) { key(m, "n") },
	}
	for _, tb := range tabs {
		for what, open := range opens {
			m := newModel(t, 100, 32)
			m.screen = tb.screen
			open(m)
			if quits(m, tea.KeyPressMsg{Code: tea.KeyEscape}) {
				t.Errorf("esc quit the %s tab over %s", tb.name, what)
			}
			for _, r := range "cqd" {
				m := newModel(t, 100, 32)
				m.screen = tb.screen
				open(m)
				if k := (tea.KeyPressMsg{Code: r, Mod: tea.ModCtrl}); !quits(m, k) {
					t.Errorf("%s did not quit the %s tab over %s", k, tb.name, what)
				}
			}
		}
	}
}

// One key convention on every tab the strip registers, walked from tabs rather
// than listed, so a tab added tomorrow is held to it the day it exists: the
// arrows navigate and j and k do nothing; ? opens theme's modal listing the
// global keys, and esc closes it on the same tab; / focuses a find or says the
// tab has none; and no footer spends room on tab, n or q, which keep working.
func TestEveryTabKeepsTheOneKeyConvention(t *testing.T) {
	t.Parallel()
	for i, tb := range tabs {
		t.Run(tb.name, func(t *testing.T) {
			m := tabbedBoard(100, 32)
			WithTaskSaver(&stubSaver{})(m)
			WithTaskDrafter(&stubDrafter{})(m)
			press(m, string(rune('1'+i)))
			if m.screen != tb.screen {
				t.Fatalf("digit %d showed %q", i+1, m.tabName())
			}

			footer := ansi.Strip(m.footer())
			for _, banned := range []string{"j/k", "next tab", "quit", "new task"} {
				if strings.Contains(footer, banned) {
					t.Errorf("the footer lists %q: %q", banned, footer)
				}
			}

			before := ansi.Strip(m.Render())
			for _, k := range []string{"j", "k"} {
				key(m, k)
				if got := ansi.Strip(m.Render()); got != before {
					t.Errorf("%s moved something; navigation is the arrows", k)
				}
			}

			key(m, "?")
			modal := m.overlays().Modal
			if modal == nil || !m.helping {
				t.Fatal("? opened no modal")
			}
			help := ansi.Strip(modal.Body)
			for _, global := range tabHelp() {
				if !strings.Contains(help, global[0]) {
					t.Errorf("the help lists no %q", global[0])
				}
			}
			if strings.Contains(help, "j / k") {
				t.Error("the help still offers j / k")
			}
			m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
			if m.helping || m.screen != tb.screen {
				t.Errorf("esc left the help open or changed tab to %q", m.tabName())
			}

			key(m, "/")
			switch {
			case m.filtering, !m.taskListFocus, m.runFilter.focused:
			case strings.Contains(m.notice, "has no find"):
			default:
				t.Error("/ neither focused a find nor said the tab has none")
			}
			m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
			// The sessions tab's first esc puts its filter menu away, the
			// second the line: esc backs out of one thing at a time.
			if m.runFilter.focused {
				m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
			}
			m.filtering, m.taskListFocus = false, true

			key(m, "n")
			if !m.form.open {
				t.Error("n opened no task form")
			}
			m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

			pressTab(m, false)
			if m.screen == tb.screen {
				t.Error("tab did not change tab")
			}
			if _, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"}); cmd == nil {
				t.Error("q did not quit")
			}
		})
	}
}
