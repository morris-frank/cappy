package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// tab is one of the board's screens as the strip at the top names it.
//
// Every screen is a tab and every tab is reached the same three ways: tab and
// shift+tab step through them, a digit jumps to one, and a click on the strip
// picks one. That is the keymap's resolution of what used to be W, A and T —
// three capitals that turned the board over and were listed nowhere a reader
// looked, one of which (W) sat on the same letter as w cutting a worktree.
// Screens moved to tab and the digits so that every shortcut on every screen
// is lowercase and no letter means two things; a letter is never spent on
// changing screen, because a letter is what an acting key needs.
//
// The order is the operator's task of 2026-09-24: cockpit, repos, tasks,
// sessions, pads, log. It supersedes the order of the same day that put repos
// first and opened the board there, which had itself superseded the one that
// made claude a tab of its own. The board opens on the cockpit. quota joined
// on 2026-09-25, before log, so no tab already reached by a digit moved but
// log. questions joined on 2026-09-26, last, so no digit moved, and
// explanations on 2026-10-01 after it, for the same reason. questions left
// on 2026-10-03, folded into the tasks tab as its first section (see
// questions.go): an open question is work its operator owes, read beside the
// rest of it, so explanations moved up one digit. plan joined on 2026-10-16,
// beside tasks, taking the work loop's PLAN, upcoming and wave history off the
// tasks tab (see plan.go): what the loop will do next is read as its own
// question, and the task list keeps the tab's whole width beside the selected
// task; every tab after it moved down one digit. explanations left on
// 2026-11-14, nothing having written one since 2026-10-18; it was last, so no
// digit moved.
//
// Where a screen came from: the cockpit is new, a dashboard of cards over
// the tabs after it drawn from their own readings — see cockpit.go; repos is
// the status board; tasks is the task
// library; sessions is what the board and claude tabs were, folded into one —
// the wave (the pacing line and what is measured running now) over the agent
// runs (every recorded launch, the selected one's transcript beside it). They
// were two tabs over one run log, read by one port, and the operator reads
// them as one question: what have my agents been doing. log is the hosted
// watch's log, tailed live — see log.go.
//
// quota is where quota and subscriptions are drawn, which was the open
// decision stated here until the operator's task of 2026-09-25 made it: the
// board `cappy-worker account show` draws, through the Quota port the composition root
// answers with the command's own readings and rendering — see quota.go. The
// cockpit's quota card draws the rotation's entries from the same reading,
// and the sessions tab still draws only the cap and the burn the wave has
// always drawn.
type tab struct {
	name   string
	screen screen
}

var tabs = []tab{
	{"cockpit", screenCockpit},
	{"repos", screenBoard},
	{"tasks", screenTasks},
	{"plan", screenPlan},
	{"sessions", screenSessions},
	{"quota", screenQuota},
	{"log", screenLog},
}

// tabIndex is where the showing screen sits in the strip.
func (m *Model) tabIndex() int {
	for i, t := range tabs {
		if t.screen == m.screen {
			return i
		}
	}
	return 0
}

// tabName is the showing screen's name in the strip.
func (m *Model) tabName() string { return tabs[m.tabIndex()].name }

// switchTo shows a screen and reads what it draws the moment it is shown,
// rather than waiting for the next full tick: a screen opened stale is a
// screen an operator reads as current. Help closes, because help is about the
// screen it was opened on.
func (m *Model) switchTo(s screen) tea.Cmd {
	m.screen = s
	m.helping = false
	m.geo = nil
	switch s {
	case screenSessions:
		return m.refreshWave()
	case screenTasks:
		m.taskFind, m.taskListFocus = m.findField(), true
		m.libraryCursor, m.libraryTop, m.doneSection = 0, 0, false
		m.scheduleView = false
		return m.refreshTasksTab()
	case screenPlan:
		return m.refreshPlanTab()
	case screenCockpit:
		return m.refreshCockpit()
	case screenQuota:
		return m.refreshQuota()
	case screenLog:
		return m.tailLog()
	}
	return nil
}

// handleTabKey answers the keys that change screen, and reports whether key
// was one of them. They are answered before any screen's own keymap, so no
// screen can shadow them.
func (m *Model) handleTabKey(key string) (tea.Cmd, bool) {
	i := m.tabIndex()
	switch key {
	case "tab":
		return m.switchTo(tabs[(i+1)%len(tabs)].screen), true
	case "shift+tab":
		return m.switchTo(tabs[(i+len(tabs)-1)%len(tabs)].screen), true
	}
	if len(key) == 1 && key[0] >= '1' && int(key[0]-'1') < len(tabs) {
		return m.switchTo(tabs[key[0]-'1'].screen), true
	}
	return nil, false
}

// tabHelp is the part of every screen's help that lists every tab and the
// global keys, which is why no footer spends room on tab, n or q. It comes
// first, so a terminal short enough to clip the help still shows how to leave,
// and it is a few lines rather than one per tab because the repos tab's own keys
// already fill a common terminal's help.
func tabHelp() [][2]string {
	names := make([]string, len(tabs))
	for i, t := range tabs {
		names[i] = t.name
	}
	return [][2]string{
		{"tab / shift+tab", "next / previous tab, or click one in the strip"},
		{fmt.Sprintf("1 … %d", len(tabs)), strings.Join(names, " ")},
		{"n", "write a task down, from any tab: enter drafts its title and prompt, enter again saves"},
		{"m", "scratch pad: one task per line, ctrl+s drafts them together and saves each"},
		{"/", "find, on a tab that has one; a tab without says so"},
		{"? / esc", "this help / close it, or back out of one thing"},
		{"q / ctrl+c", "quit; ctrl+c, ctrl+q and ctrl+d from anywhere, a text field too"},
	}
}

// logHeight is how many rows the log, pads, quota and cockpit tabs have for
// their body: the content slot.
func (m *Model) logHeight() int { return m.contentHeight() }
