package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/platform/theme"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// The plan tab: the work loop as the orchestrator wrote it down, read from
// loop.go's state. PLAN as markdown across the tab's whole width on top, and
// beneath it what is upcoming beside the wave history, each a table; a
// terminal too narrow for two columns stacks the three in one. The controls
// row carries the loop schedule's shield, and i or a click on it is the
// install loop.go asks about.
//
// PLAN is the one part that scrolls, because it is the one that runs longer
// than any terminal, and it is the tab's only focus, so no key moves focus off
// it: the arrows, page keys, g and end scroll it, and the wheel scrolls it
// under the pointer. Taller than its window, its header says which lines it
// shows and theme's scrollbar stands beside it; a PLAN that fits draws neither.
// Upcoming and history count what they cut and never wrap.

// planColumnsFloor is the width below which upcoming and wave history stack
// under PLAN rather than sitting side by side.
const planColumnsFloor = tasksPaneFloor

func (m *Model) planColumns() bool { return m.width >= planColumnsFloor }

// planLayout is the rows PLAN's window takes and the rows each block under it
// gets, its section header included: a third of the content shared by the two
// blocks side by side, or a quarter each stacked. PLAN keeps the rest, less
// its header and the blank lines between blocks.
func (m *Model) planLayout() (room, below int) {
	h := m.contentHeight()
	if m.planColumns() {
		below = max(3, h/3)
		return max(1, h-below-2), below
	}
	below = max(3, h/4)
	return max(1, h-2*below-3), below
}

// planRoom is how many PLAN lines the tab shows.
func (m *Model) planRoom() int {
	room, _ := m.planLayout()
	return room
}

// planTextWidth is the width PLAN's words get beside theme's scrollbar.
func (m *Model) planTextWidth() int { return max(1, m.width-2) }

// historyWidth is wave history's column beside upcoming.
func (m *Model) historyWidth() int { return min(max(m.width*2/5, 34), 64) }

// handlePlanTabKey is the plan tab's own keymap.
func (m *Model) handlePlanTabKey(key string) (tea.Model, tea.Cmd) {
	room := m.planRoom()
	switch key {
	case "q":
		return m, tea.Quit
	case "r":
		return m, m.refreshPlanTab()
	case "?":
		m.helping = !m.helping
	case "esc":
		m.helping = false
	case "down":
		m.scrollPlan(1)
	case "up":
		m.scrollPlan(-1)
	case "pgdown":
		m.scrollPlan(max(1, room/2))
	case "pgup":
		m.scrollPlan(-max(1, room/2))
	case "g", "home":
		m.planOffset = 0
	case "end":
		m.scrollPlan(len(m.planContent(m.planTextWidth())))
	}
	return m, nil
}

// scrollPlan moves PLAN by delta lines, bounded at both ends.
func (m *Model) scrollPlan(delta int) {
	n := len(m.planContent(m.planTextWidth()))
	m.planOffset = max(0, min(m.planOffset+delta, n-m.planRoom()))
}

// planControlsLine is the plan tab's controls row: the loop's shield at the
// right edge.
func (m *Model) planControlsLine(width int) string {
	shield, ok := m.loopShield()
	if !ok || shield.Width > width {
		return ""
	}
	return theme.Justify("", shield.View, width, theme.CutLeft)
}

// planBody draws the tab in the content slot: PLAN under its header, then
// upcoming and wave history side by side, or stacked where the terminal is
// too narrow for two.
func (m *Model) planBody() string {
	width, height := m.width, m.contentHeight()
	room, below := m.planLayout()
	plan := m.planContent(m.planTextWidth())
	offset := max(0, min(m.planOffset, len(plan)-room))
	note := ""
	if len(plan) > room {
		note = fmt.Sprintf("%d–%d of %d", offset+1, offset+room, len(plan))
	}
	lines := []string{m.parts.SectionHeader("PLAN", note, "", width)}
	if len(plan) > room {
		lines = append(lines, strings.Split(m.parts.ScrollWindow(plan, width, room, offset), "\n")...)
	} else {
		lines = append(lines, padLines(plan, room)...)
	}
	lines = append(lines, "")
	if m.planColumns() {
		histW := m.historyWidth()
		upW := width - histW - 3
		up, hist := m.upcomingBlock(upW, below), m.historyBlock(histW, below)
		for i := range up {
			lines = append(lines, theme.Pad(up[i], upW)+" "+m.parts.Divider(false).View+" "+hist[i])
		}
	} else {
		lines = append(lines, m.upcomingBlock(width, below)...)
		lines = append(lines, "")
		lines = append(lines, m.historyBlock(width, below)...)
	}
	for i := range lines {
		lines[i] = theme.Truncate(lines[i], width)
	}
	return strings.Join(padLines(lines, height), "\n") + "\n"
}

// planContent is every line PLAN folds to at width, or why there are none.
func (m *Model) planContent(width int) []string {
	switch {
	case m.loopFiles == nil:
		return m.empty(theme.EmptyNotWired, "the loop's files are not wired to this board", width)
	case !m.loop.read:
		return m.empty(theme.EmptyReading, "reading PLAN…", width)
	case m.loop.planErr != nil:
		return m.empty(theme.EmptyUnreadable, "PLAN unreadable: "+m.loop.planErr.Error(), width)
	case strings.TrimSpace(m.loop.plan) == "":
		return m.empty(theme.EmptyNothing, "PLAN is empty", width)
	}
	if m.loop.drawn == nil || m.loop.drawnWidth != width {
		m.loop.drawn, m.loop.drawnWidth = m.parts.Markdown(m.loop.plan, width), width
		for i, l := range m.loop.drawn {
			m.loop.drawn[i] = theme.Truncate(l, width)
		}
	}
	return m.loop.drawn
}

// historyBlock is wave history under theme's section header in height rows.
func (m *Model) historyBlock(width, height int) []string {
	lines := append([]string{m.parts.SectionHeader("wave history", "", "", width)}, m.historyLines(width, max(1, height-1))...)
	for i := range lines {
		lines[i] = theme.Truncate(lines[i], width)
	}
	return padLines(lines, height)
}

// historyLines is the loop's passes newest first as a table in room rows, its
// header and rule included: when each ended, the pass, how long it ran, and
// its outcome in runlog's words under theme's mark and tone.
func (m *Model) historyLines(width, room int) []string {
	switch {
	case m.launchSource == nil:
		return m.empty(theme.EmptyNotWired, "the run log is not wired to this board", width)
	case !m.loop.read:
		return m.empty(theme.EmptyReading, "reading the run log…", width)
	case m.loop.historyErr != nil:
		return m.empty(theme.EmptyUnreadable, "run log unreadable: "+m.loop.historyErr.Error(), width)
	case len(m.loop.history) == 0:
		return m.empty(theme.EmptyNothing, "no loop pass is recorded", width)
	}
	history, more := cutRows(m.loop.history, room-2)
	outcomeW := 0
	for _, w := range runlogapp.RunWords() {
		outcomeW = max(outcomeW, theme.Cells(m.glyphs.Status(w)))
	}
	rows := make([]table.Row, len(history))
	endedW, ranW := len("ended"), len("ran")
	for i, l := range history {
		ran := "-"
		if d := l.Ran(); d > 0 {
			ran = domain.ShortDuration(d)
		}
		ended := m.ageText(l.FinishedAt)
		rows[i] = table.Row{ended, l.LoopPass, ran, m.outcomeCell(l.Failed)}
		endedW, ranW = max(endedW, theme.Cells(ended)), max(ranW, theme.Cells(ran))
	}
	cols := []table.Column{
		{Title: "ended", Width: endedW},
		{Title: "pass", Width: max(1, width-8-endedW-ranW-outcomeW)},
		{Title: "ran", Width: ranW},
		{Title: "outcome", Width: outcomeW},
	}
	return m.tableLines(cols, rows, width, more)
}

// outcomeCell is a run's outcome as its word under theme's mark, in the tone
// the word means, so a failure reads as one with colour or glyphs stripped.
func (m *Model) outcomeCell(failed bool) string {
	word, tone := runlogapp.OutcomeWord(failed), theme.StatusPositive
	if failed {
		tone = theme.StatusNegative
	}
	return m.parts.Tone(tone, m.glyphs.Status(word))
}

// upcomingBlock is upcoming under theme's section header in height rows.
func (m *Model) upcomingBlock(width, height int) []string {
	lines := append([]string{m.parts.SectionHeader("upcoming", "", "", width)}, m.upcomingLines(width, max(1, height-1))...)
	for i := range lines {
		lines[i] = theme.Truncate(lines[i], width)
	}
	return padLines(lines, height)
}

// upcomingLines is LAUNCH's items, then PLAN's not-yet-merged items as a
// tree, as a table in room rows: each item's lane, the branch or item id, its
// state, what it bundles — the library tasks it names, their titles
// highlighted — and its lane's repositories. Each item once, under the last
// open item it is behind. What does not fit is counted, never wrapped.
func (m *Model) upcomingLines(width, room int) []string {
	var note []string
	switch {
	case m.loopFiles == nil:
		return m.empty(theme.EmptyNotWired, "the loop's files are not wired to this board", width)
	case !m.loop.read:
		return m.empty(theme.EmptyReading, "reading LAUNCH…", width)
	case m.loop.upcomingErr != nil:
		note = m.empty(theme.EmptyUnreadable, "LAUNCH unreadable: "+m.loop.upcomingErr.Error(), width)
	case len(m.loop.upcoming) == 0:
		note = m.empty(theme.EmptyNothing, "LAUNCH names nothing to start", width)
	}
	type item struct {
		lane, id, state, bundles string
		repos                    []string
	}
	var items []item
	for _, u := range m.loop.upcoming {
		items = append(items, item{u.Lane, u.Branch, m.parts.Strong(theme.StatusInfo, "next"), m.requestBundles(u.Request), u.Repos})
	}
	for _, r := range planTree(m.loop.order) {
		indent := ""
		if r.depth > 0 {
			indent = strings.Repeat("  ", r.depth-1) + "└ "
		}
		items = append(items, item{r.item.Lane, indent + r.item.ID, m.parts.Muted(r.item.State), m.taskBundle(r.item.Task), r.item.Repos})
	}
	if len(items) == 0 || room-len(note) < 3 {
		return padLines(note, min(len(note), room))
	}
	shown, more := cutRows(items, room-len(note)-2)
	laneW, idW, stateW, reposW := len("lane"), len("item"), len("state"), len("repos")
	rows := make([]table.Row, len(shown))
	for i, it := range shown {
		repos := m.repoChips(it.repos)
		rows[i] = table.Row{it.lane, it.id, it.state, it.bundles, repos}
		laneW, idW = max(laneW, theme.Cells(it.lane)), max(idW, theme.Cells(it.id))
		stateW, reposW = max(stateW, theme.Cells(it.state)), max(reposW, theme.Cells(repos))
	}
	inner := max(5, width-10)
	idW, reposW = min(idW, inner/4), min(reposW, inner/4)
	cols := []table.Column{
		{Title: "lane", Width: laneW},
		{Title: "item", Width: idW},
		{Title: "state", Width: stateW},
		{Title: "bundles", Width: max(1, inner-laneW-idW-stateW-reposW)},
		{Title: "repos", Width: reposW},
	}
	return append(note, m.tableLines(cols, rows, width, more)...)
}

// requestBundles is the library tasks a LAUNCH request names, their titles
// highlighted, or the request's own words muted where it names none the
// library holds.
func (m *Model) requestBundles(request string) string {
	var titles []string
	for _, t := range m.library.Tasks {
		if t.ID != "" && strings.Contains(request, t.ID) {
			titles = append(titles, m.parts.Heading(taskTitle(t)))
		}
	}
	if len(titles) == 0 {
		return m.parts.Muted(request)
	}
	return strings.Join(titles, m.parts.Faint(", "))
}

// taskBundle is a PLAN item's task as the library titles it, highlighted, or
// its id muted where the library holds no such task.
func (m *Model) taskBundle(id string) string {
	for _, t := range m.library.Tasks {
		if t.ID == id {
			return m.parts.Heading(taskTitle(t))
		}
	}
	return m.parts.Muted(id)
}

func taskTitle(t LibraryTask) string {
	if t.Title != "" {
		return t.Title
	}
	return t.ID
}

// repoChips is a lane's repositories by name, each in its owner's ink through
// theme's renderer.
func (m *Model) repoChips(repos []string) string {
	chips := make([]string, len(repos))
	for i, r := range repos {
		chips[i] = m.parts.RepoNameAlone(r, theme.Cells(r))
	}
	return strings.Join(chips, " ")
}

// cutRows is rows cut to at most n, with how many were cut; where any are,
// one row less is kept so the count fits under the table.
func cutRows[T any](rows []T, n int) ([]T, int) {
	n = max(1, n)
	if len(rows) <= n {
		return rows, 0
	}
	n = max(1, n-1)
	return rows[:n], len(rows) - n
}

// tableLines is theme's static table at width, then the count of what was cut.
func (m *Model) tableLines(cols []table.Column, rows []table.Row, width, more int) []string {
	lines := strings.Split(m.parts.StaticTable(cols, rows, width, len(rows)+2).View(), "\n")
	if more > 0 {
		lines = append(lines, theme.Truncate(m.parts.Overflow(more, "").View, width))
	}
	return lines
}
