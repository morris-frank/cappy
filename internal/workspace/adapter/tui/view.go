package tui

import (
	"fmt"
	"image"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	binding "charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// Minimum usable size. Below it the board says so rather than drawing a
// scrambled one.
const (
	minWidth  = 50
	minHeight = 16
)

// ageWidth is the right-hand column every row shares: how long ago the row
// last moved, right-aligned so the units line up down the edge of the screen.
const ageWidth = 4

// remoteMark prefixes a pull request with no local branch. A row that is not a
// branch of this checkout has to say so with styling stripped, and the badge
// cannot: "review" means the same thing either way.
const remoteMark = "↗ "

// View satisfies bubbletea. The rendering itself is Render, which is an
// ordinary function of the model's state and so can be asserted on without a
// terminal.
//
// The board runs in the alternate screen: it repaints every second, and a
// dashboard that does that in the primary buffer destroys the scrollback the
// operator was reading before they opened it.
func (m *Model) View() tea.View {
	v := tea.NewView(m.Render())
	v.AltScreen = true
	// Cell motion rather than all motion: the board wants clicks on its chips
	// and nothing about where the pointer is between them, and all-motion
	// tracking sends a message per cell crossed to a dashboard that already
	// repaints every second.
	v.MouseMode = tea.MouseModeCellMotion
	v.ProgressBar = m.progressBar()
	return v
}

// progressBar is the terminal's own bar for the board's reads that spend a
// request and the desk's operations: none of them counts a fraction, so it is
// indeterminate while any runs. A failed quota read is the error state only
// while its tab says so.
func (m *Model) progressBar() *tea.ProgressBar {
	running, failed := m.quotaReading, m.screen == screenQuota && m.quotaErr != nil
	return theme.NativeProgress(running, failed)
}

// Render draws the whole board at the model's current size.
func (m *Model) Render() string {
	if m.width < minWidth || m.height < minHeight {
		return fmt.Sprintf("cappy-worker: this board needs at least %dx%d; the terminal is %dx%d\n",
			minWidth, minHeight, m.width, m.height)
	}
	return m.screenFrame().View + "\n"
}

// screenFrame is the board as theme's standard screen: the header, the tab
// bar, the showing tab's body in the content slot and its pane in the
// quickview, the shortcut bar, and over them the help modal and the toasts.
// A tab's body is the tab's own, drawn to the slot's height; the frame is the
// one layout every tab shares, which is what makes turning a tab read as
// turning the board over rather than as leaving it.
func (m *Model) screenFrame() theme.Frame {
	s := m.chrome()
	s.Controls = m.controls()
	s.Content = m.body()
	s.Quickview = m.quickview()
	return m.overlays().Draw(m.parts, s.Render(m.parts, m.width, m.height))
}

// named is the binary the header names: the one WithTheme dressed the board
// in, cappy's since the board left cappy-worker, and cappy-worker's where none did.
func (m *Model) named() string {
	if m.binary == "" {
		return "cappy-worker"
	}
	return m.binary
}

func (m *Model) title() string {
	name := m.named()
	return strings.ToUpper(name[:1]) + name[1:]
}

// chrome is the screen's slots every tab fills alike: the header — the mark,
// the binary's title, the version it stamped, the sprout at the right, and
// under it the status badges, the indicators and the worker at the edge —
// the tab bar and the shortcut bar. The title no longer names the tab: the bar
// under it does, with the selection bar on the showing one.
func (m *Model) chrome() theme.Screen {
	names := make([]string, len(tabs))
	for i, t := range tabs {
		names[i] = fmt.Sprintf("%d %s", i+1, t.name)
	}
	return theme.Screen{
		Mark: m.mark, Phase: m.markPhase, Compact: m.compact,
		Binary: m.named(), Title: m.title(), Version: m.version,
		TitleBadge: m.workerBadge(),
		Spinner:    m.spinner(),
		Indicators: m.indicators(),
		Status:     m.statusBadges(),
		Tabs:       names,
		Active:     m.tabIndex(),
		Shortcuts:  strings.TrimSuffix(m.footer(), "\n"),
	}
}

// geometry is where the frame puts the content, the quickview and the tab
// bar at this size, on this tab. It is measured off a frame drawn with no
// body, because a body is drawn to the height its slot has.
type geometry struct {
	content, quick image.Rectangle
	quickShown     bool
	tabs           int
}

// geometryKey is everything the slots' sizes depend on; the badges and the
// shortcuts never change a row count.
type geometryKey struct {
	width, height int
	pane, mark    bool
}

// geometry measures the slots, once per size and pane.
func (m *Model) geometry() geometry {
	k := geometryKey{m.width, m.height, m.hasPane(), m.mark != nil}
	if m.geo != nil && m.geoKey == k {
		return *m.geo
	}
	s := theme.Screen{Mark: m.mark, Compact: m.compact, Title: m.title(), Version: m.version, Tabs: []string{""}, Shortcuts: " "}
	if k.pane && m.height >= 20 {
		s.Quickview = strings.Repeat(" \n", detailRows)
	}
	f := s.Render(m.parts, m.width, m.height)
	var g geometry
	g.content, _ = f.Bounds(theme.RegionContent)
	g.quick, g.quickShown = f.Bounds(theme.RegionQuickview)
	tabs, _ := f.Bounds(theme.RegionTabs)
	g.tabs = tabs.Min.Y
	m.geo, m.geoKey = &g, k
	return g
}

// controlsBox is where the controls row sits under the tab bar, measured off
// a frame with a blank one: a tab's buttons are laid out from it, so it
// cannot ask them.
func (m *Model) controlsBox() (image.Rectangle, bool) {
	s := m.chrome()
	s.Controls = " "
	return s.Render(m.parts, m.width, m.height).Bounds(theme.RegionControls)
}

// controlCol is where the controls row starts, which is where a tab's
// buttons are drawn and clicked.
func (m *Model) controlCol() int {
	box, _ := m.controlsBox()
	return box.Min.X
}

// controls is the showing tab's row under the tab bar: its buttons — the
// repos tab's band counters, the tasks tab's n and S with the loop schedule's
// shield at the right edge — and, right of the tasks tab's buttons and alone on the sessions tab's row,
// the reading only that tab is about. The
// header carries none: its lower line is the same on every tab.
func (m *Model) controls() string {
	switch m.screen {
	case screenBoard:
		return m.summary(m.width)
	case screenTasks:
		return m.taskControlsLine(m.width)
	case screenPlan:
		return m.planControlsLine(m.width)
	case screenSessions:
		return theme.Truncate(m.parts.Muted(m.phaseText()+" · ")+m.sessionStats(), m.width)
	}
	return ""
}

// contentHeight is the rows the showing tab's body has.
func (m *Model) contentHeight() int { return max(1, m.geometry().content.Dy()) }

// hasPane says the showing tab draws a pane under its body: the repos tab's
// detail and the task preview while no form is open.
func (m *Model) hasPane() bool {
	switch m.screen {
	case screenBoard:
		return true
	case screenTasks:
		return !m.form.open && !m.scheduling.open && !m.answering.open && !m.scheduleView
	}
	return false
}

// statusBadges are the header's lower line, left of the indicators: source
// health — a source that is off or that failed, the task library failing, and
// the watch this launch hosted failing — then chat's poll held elsewhere, the
// same on every tab. A board is a set of claims about a moment,
// and an operator acting on a partial one has to be able to see that it is
// partial, which is the rule TestUnknownIsNotAbsent holds the header to; a
// healthy source is not named, because "git now" on every frame was a
// duration nobody acts on in the width a real warning needs.
//
// Each claim is a badge of its own, so a narrow header cuts the last whole
// rather than half of one; health leads, so a warning is cut last.
func (m *Model) statusBadges() []string {
	states := map[domain.SourceName]domain.SourceState{}
	for _, s := range m.board.Sources {
		states[s.Name] = s
	}
	var claims []string
	for _, name := range []domain.SourceName{domain.SourceGit, domain.SourceGitHub, domain.SourceAgents} {
		state, ok := states[name]
		switch {
		case !ok:
		case state.Skipped:
			claims = append(claims, m.parts.Muted(string(name)+" off"))
		case state.Err != nil:
			claims = append(claims, m.parts.Tone(theme.StatusWarning, string(name)+" failed"))
		case state.RefreshedAt.IsZero():
			claims = append(claims, m.parts.Muted(string(name)+" not yet read"))
		case m.stale(state):
			claims = append(claims, m.parts.Tone(theme.StatusWarning,
				string(name)+" "+domain.ShortDuration(m.now().Sub(state.RefreshedAt))+" old"))
		}
	}
	switch {
	case m.libraryErr != nil:
		claims = append(claims, m.parts.Tone(theme.StatusWarning, "tasks failed"))
	case m.library.StateErr != nil:
		claims = append(claims, m.parts.Tone(theme.StatusWarning, "task states unknown"))
	}
	if m.watchState.Err != nil {
		claims = append(claims, m.parts.Tone(theme.StatusWarning, "watch failed"))
	}
	if line := m.watchLine(); line != "" {
		claims = append(claims, m.parts.Tone(theme.StatusNegative, line))
	}
	switch copies := m.watchState.VaultCopies; len(copies) {
	case 0:
	case 1:
		claims = append(claims, m.parts.Tone(theme.StatusWarning, "vault conflict: "+copies[0]))
	default:
		claims = append(claims, m.parts.Tone(theme.StatusWarning, fmt.Sprintf("%d vault conflicts", len(copies))))
	}
	return claims
}

// grown is the sprout's tallest frame: the plant the spinner rests on.
const grown = 7

// spinner is the title row's right: the sprout growing while the board is
// collected, and the grown plant at rest.
func (m *Model) spinner() string {
	if m.loading {
		return m.parts.Sprout(m.frame)
	}
	return m.parts.Sprout(grown)
}

// body is the showing tab's own screen, drawn to the content slot's height.
func (m *Model) body() string {
	switch m.screen {
	case screenCockpit:
		return m.cockpitBody()
	case screenQuota:
		return m.quotaBody()
	case screenLog:
		return m.logBody()
	case screenSessions:
		return m.sessionsBody()
	case screenTasks:
		switch {
		case m.answering.open:
			return m.answerFormBody()
		case m.form.open && m.form.batch:
			return m.scratchBody()
		case m.form.open:
			return m.taskFormBody()
		case m.scheduling.open:
			return m.scheduleFormBody()
		case m.scheduleView:
			return m.scheduleViewBody()
		}
		return m.libraryList()
	case screenPlan:
		return m.planBody()
	}
	if m.hotkeys.open {
		return m.hotkeyFormBody()
	}
	return m.list()
}

// quickview is the showing tab's pane, or nothing where it has none or the
// frame has no room for one.
func (m *Model) quickview() string {
	if m.detailHeight() == 0 {
		return ""
	}
	switch m.screen {
	case screenTasks:
		return m.libraryPreview()
	}
	return m.detail()
}

// overlays are the modal, the hover-card and the toasts over the frame. The
// modal is an open question or ?, and it traps every key: a question's reach
// its answer and nothing else, ?'s only close it. A toast traps nothing.
//
// The hover-card stands in for a collapsed pane, as cappy-corpus's browsers'
// does: where the frame has no room for the repos tab's detail, the selected
// row's reasons are drawn under it. Where the pane is drawn it says them, and
// a card would only cover the row beneath.
func (m *Model) overlays() theme.Overlays {
	o := theme.Overlays{Toasts: m.toasts}
	switch {
	case m.confirming.open():
		o.Modal = m.questionModal()
	case m.helping:
		o.Modal = &theme.Modal{Title: "keys", Body: m.help()}
	}
	if r, ok := m.selected(); ok && m.screen == screenBoard && m.detailHeight() == 0 &&
		!m.hotkeys.open && !m.filtering {
		o.Hover = &theme.HoverCard{Body: reasons(r), X: 2, Row: m.geometry().content.Min.Y + m.listRow()}
	}
	return o
}

// questionModal is the open question as theme's modal: what would be done,
// every path in full and hard-wrapped rather than cut, because a path is what
// is being checked, then how it is answered.
func (m *Model) questionModal() *theme.Modal {
	return &theme.Modal{Title: "confirm", Body: strings.Join(m.questionLines(m.confirming), "\n")}
}

// questionLines is q's modal body, as wide as the modal's inside can be.
func (m *Model) questionLines(q question) []string {
	width := max(1, m.width-8)
	question, answer := q.ask()
	body := wrap(question, width)
	if q.kind == pruneWorktrees {
		body = append(body, m.pruneLines(q.prune, width)...)
	}
	return append(body, "", answer)
}

// modalRows is how many body lines theme's modal draws before it cuts: its
// border, and a row of scrim above and below.
func (m *Model) modalRows() int { return m.height - 4 }

// summary is the whole board in one line: how many branches sit in each band,
// and how much there is in total. It is the only place a count appears, and it
// stays visible while a filter hides most of the rows, so narrowing the board
// never hides how much was narrowed away.
//
// The totals lead and the legend is right-aligned: each band as its mark and
// its count as a number, the word under --no-glyphs. Where both will not fit it is the
// legend that is cut, a chip at a time from the quiet end, before the totals.
// It is the repos tab's controls row, width wide.
func (m *Model) summary(width int) string {
	right := m.summaryTotals()
	chips := m.chips(0, width)
	if len(chips) == 0 {
		return theme.Justify(m.parts.Muted(right), m.parts.Muted("nothing found"), width, theme.DropRight)
	}

	var legend strings.Builder
	for i, c := range chips {
		if i > 0 {
			legend.WriteString(chipGap)
		}
		legend.WriteString(c.text)
	}
	return theme.Justify(m.parts.Muted(right), legend.String(), width, theme.DropRight)
}

// summaryTotals is the summary's plain half: repositories, branches, pull
// requests, and the filter narrowing them.
func (m *Model) summaryTotals() string {
	_, branches, prs := tally(&m.board, m.now(), m.policy)
	right := fmt.Sprintf("%d repos · %d branches", len(m.board.Repos), branches)
	if prs > 0 {
		// Counted apart from the branches because a pull request with nothing
		// checked out here is not a branch of this workspace, and one total
		// covering both would say the machine holds work it does not. The
		// noun is short because this line shares its width with the chips and
		// with "showing <filter>".
		right += fmt.Sprintf(" · %d PRs", prs)
	}
	if m.view.filter != showAll || m.view.query != "" {
		right = fmt.Sprintf("showing %s · %s", m.view.filter, right)
	}
	return right
}

// chipGap separates the summary's chips. It is a constant because the click
// handler measures with it too: a chip's column is where the renderer put it,
// or the board narrows to whichever band happens to sit near the pointer.
const chipGap = "   "

// chip is one band's count in the summary strip, drawn, and where the strip
// puts it.
//
// Both the renderer and the click handler read this one slice rather than each
// deriving the layout for itself. A chip is pure geometry over the board, the
// clock and the policy, so it is recomputed on a click instead of cached — a
// cached rectangle is a second copy of where something is, and the board
// repaints every second.
type chip struct {
	band  domain.Band
	text  string
	col   int
	width int
}

// chips are the legend's bands that fit beside the totals, right-aligned in
// width cells from column x: a chip that would not fit is dropped with every
// quieter one after it.
func (m *Model) chips(x, width int) []chip {
	counts, _, _ := tally(&m.board, m.now(), m.policy)

	// Loudest first, and quiet last: the summary reads in the order the list
	// below it ranks.
	order := []domain.Band{
		domain.BandLive, domain.BandBlocked, domain.BandAct,
		domain.BandWaiting, domain.BandTidy, domain.BandQuiet,
	}

	room := width - lipgloss.Width(m.summaryTotals()) - 1
	chips := make([]chip, 0, len(order))
	used := 0
	for _, band := range order {
		if counts[band] == 0 {
			continue
		}
		text := m.bandStyle(band).Render(m.glyphs.Band(band.Label())) + " " +
			m.parts.Heading(strconv.Itoa(counts[band]))
		width := lipgloss.Width(text)
		if len(chips) > 0 {
			width += len(chipGap)
		}
		if used+width > room {
			break
		}
		chips = append(chips, chip{band: band, text: text, col: used + width - lipgloss.Width(text), width: lipgloss.Width(text)})
		used += width
	}
	for i := range chips {
		chips[i].col += x + width - used
	}
	return chips
}

// listHeight is how many rows the list has: the whole content slot.
func (m *Model) listHeight() int { return m.contentHeight() }

// detailRows is the pane's height where the frame has room for it.
const detailRows = 6

// detailHeight is the size of the pane below the list — the frame's
// quickview — or zero on a terminal too short or too narrow to spare it. The
// list is what the board is for; the detail is what yields first.
func (m *Model) detailHeight() int {
	g := m.geometry()
	if !g.quickShown {
		return 0
	}
	return g.quick.Dy()
}

func (m *Model) list() string {
	height := m.listHeight()
	if len(m.rows) == 0 {
		empty := "  nothing matches this filter"
		if m.view.filter == defaultFilter && m.view.query == "" {
			// The default is a filter too, and an empty one must not read as an
			// empty workspace: the summary above still counts what it hides.
			empty = "  nothing needs you · a shows everything"
		}
		return m.parts.Muted(theme.Truncate(empty, m.width)) + "\n" +
			strings.Repeat("\n", max(0, height-1))
	}

	items := make([]list.Item, len(m.rows))
	for i, r := range m.rows {
		items[i] = r
	}
	l := m.parts.List(items, m.width, height)
	l.SetShowPagination(false)
	l.SetDelegate(rowDelegate{m: m, cols: m.columns()})
	l.Select(m.cursor)
	return strings.Join(padLines(strings.Split(l.View(), "\n"), height), "\n") + "\n"
}

// FilterValue is nothing: the list's own filter is off, and / is the board's.
func (row) FilterValue() string { return "" }

// rowDelegate draws a row in the grid, the selected one under theme's one
// selection bar.
type rowDelegate struct {
	m    *Model
	cols columns
}

func (rowDelegate) Height() int                         { return 1 }
func (rowDelegate) Spacing() int                        { return 0 }
func (rowDelegate) Update(tea.Msg, *list.Model) tea.Cmd { return nil }

func (d rowDelegate) Render(w io.Writer, l list.Model, index int, item list.Item) {
	if r := item.(row); r.kind == rowHeading {
		_, _ = io.WriteString(w, d.m.parts.Faint(theme.Truncate("  "+r.group.String()+" · "+strconv.Itoa(r.count), l.Width())))
		return
	}
	line := d.m.line(item.(row), d.cols)
	if index == l.Index() {
		line = d.m.parts.TableStyles().Selected.Render(theme.Pad(line, l.Width()))
	}
	_, _ = io.WriteString(w, line)
}

// listRow is the content row the selected row is drawn on: theme's list
// pages, so it is the cursor's place on its page.
func (m *Model) listRow() int { return m.cursor % max(1, m.listHeight()) }

// columns is the row grid's widths, measured once over every row the view
// holds rather than per screenful, so scrolling never moves a column.
//
// A row is four columns and the cursor: the status badge, the repository, the
// branch, and the age at the right edge. The repository takes what its longest
// name needs up to half of what the badge and the age leave; the branch takes
// the rest, because a branch is the part of a row that tells two of the same
// repository's apart.
type columns struct {
	badge, repo, branch int
}

func (m *Model) columns() columns {
	repos := make([]*domain.Repo, 0, len(m.rows))
	for _, r := range m.rows {
		if r.kind != rowHeading {
			repos = append(repos, r.repo)
		}
	}
	return m.columnsFor(m.width, repos)
}

// columnsFor is that grid for any list of rows width wide, which is how the
// sessions tab draws its launches in the repos tab's shape rather than a copy
// of it.
func (m *Model) columnsFor(width int, repos []*domain.Repo) columns {
	badge := m.glyphs.StatusWidth()
	rest := max(2, width-2-badge-1-1-1-ageWidth)
	longest := 0
	for _, repo := range repos {
		longest = max(longest, theme.Cells(repoLabel(repo)))
	}
	repo := max(1, min(longest, rest/2))
	return columns{badge: badge, repo: repo, branch: rest - repo}
}

// line draws one row, unselected: the list's delegate lays the one selection
// bar over it.
func (m *Model) line(r row, cols columns) string {
	return m.gridLine(m.cells(r, cols))
}

// gridLine draws one row of cells.
func (m *Model) gridLine(cells cells) string {
	return "  " + strings.Join(cells.styled, "")
}

// cells holds a row's columns, styled.
type cells struct {
	styled []string
}

// cells draws one row: its status badge, its repository, its branch, and when
// it last moved.
//
// The badge is the one column the band and the reasons behind it collapsed
// into. It is a word before it is a mark or a colour — the mark is theme's and
// only under the font, the ink is the band's — so the board still reads with
// styling stripped, and every reason the badge does not name is in the detail
// pane under the list.
//
// The repository is the GitHub owner/name, branded by its owner and linked to
// its page where a remote is known, and linked to the checkout where it is
// not. A pull request with no local branch links its head ref to itself.
func (m *Model) cells(r row, cols columns) cells {
	word, badgeStyle := m.badge(r)
	g := gridRow{
		word: word, badgeStyle: badgeStyle,
		repo:        r.repo,
		branchStyle: m.parts.InkStyle(), age: r.age,
	}
	switch r.kind {
	case rowRepo:
		g.branch, g.branchStyle = "unreadable", m.parts.ToneStyle(theme.StatusNegative)
	case rowPullRequest:
		g.branch, g.branchTarget = remoteMark+r.pr.HeadRef, r.pr.URL
	default:
		g.branch = r.branch.Name
		if r.branch.IsDefault {
			g.branchStyle = m.parts.HeadingStyle()
		}
	}
	return m.gridCells(g, cols)
}

// gridRow is what one row in the repos tab's shape says, whichever tab built
// it: the repos tab from a branch, the sessions tab from a session or a launch.
type gridRow struct {
	word       string
	badgeStyle lipgloss.Style

	repo *domain.Repo

	branch       string
	branchStyle  lipgloss.Style
	branchTarget string
	// extra follows the branch in its column, in meta ink, as far as it fits:
	// what a sessions row says that no column is for.
	extra string

	age time.Time
}

// gridCells draws a gridRow into the four columns.
func (m *Model) gridCells(g gridRow, cols columns) cells {
	badge := theme.Pad(m.glyphs.Status(g.word), cols.badge)
	repo := theme.Truncate(repoLabel(g.repo), cols.repo)

	name := theme.Truncate(g.branch, cols.branch)
	extra := ""
	if room := cols.branch - theme.Cells(name) - 2; g.extra != "" && room > 0 {
		extra = "  " + theme.Truncate(g.extra, room)
	}
	styledExtra := ""
	if extra != "" {
		styledExtra = m.parts.Muted(extra)
	}

	age := m.ageText(g.age)
	age = strings.Repeat(" ", max(0, ageWidth-theme.Cells(age))) + age

	return cells{
		styled: []string{
			g.badgeStyle.Render(badge), " ",
			theme.Hyperlink(repoTarget(g.repo), m.parts.RepoName(repoLabel(g.repo), cols.repo)) + strings.TrimPrefix(theme.Pad(repo, cols.repo), repo), " ",
			theme.Hyperlink(g.branchTarget, g.branchStyle.Render(name)) + styledExtra + strings.TrimPrefix(theme.Pad(name+extra, cols.branch), name+extra), " ",
			m.parts.Muted(age),
		},
	}
}

// badge is the word a row's status badge says, and the ink it says it in.
//
// The word is the row's loudest reason, which is the one that set its band:
// the reasons are sorted that way, so the badge and the ranking cannot
// disagree. Two words are careful about what cappy knows. A session nobody
// measured is "writing" while its transcript is fresh — never "running", which
// only a measured process earns — and "unknown" after that; and a row with
// nothing to say is "quiet" only where its tree was measured, and "unknown"
// where a worktree's dirtiness could not be, because a clean tree is a claim.
func (m *Model) badge(r row) (string, lipgloss.Style) {
	if r.kind == rowRepo {
		return "error", m.parts.ToneStyle(theme.StatusNegative).Bold(true)
	}
	if len(r.signals) == 0 {
		if r.branch != nil && r.branch.Worktree != nil && !r.branch.Worktree.DirtyKnown {
			return "unknown", m.parts.FaintStyle()
		}
		return "quiet", m.parts.FaintStyle()
	}

	lead := r.signals[0]
	style := m.bandStyle(r.band)
	if lead.Kind == domain.SignalAgentDead {
		style = m.signalStyle(lead.Kind)
	}
	return statusWord(r, lead.Kind), style
}

// statusWord is the one word each kind of reason is badged as. Every word is
// in theme's status vocabulary, which is what draws its mark.
func statusWord(r row, kind domain.SignalKind) string {
	switch kind {
	case domain.SignalAgentLive:
		if agent, ok := r.branch.LatestAgent(); ok && agent.Live == domain.LivenessRunning {
			return "running"
		}
		return "writing"
	case domain.SignalAgentRecent:
		return "unknown"
	case domain.SignalAgentDead:
		return "dead"
	case domain.SignalChecksFailing:
		return "failing"
	case domain.SignalChangesRequested:
		return "changes"
	case domain.SignalUpstreamGone:
		return "gone"
	case domain.SignalDirty:
		return "dirty"
	case domain.SignalUnpushed:
		return "unpushed"
	case domain.SignalReadyToMerge:
		return "ready"
	case domain.SignalBehind:
		return "behind"
	case domain.SignalReviewRequested:
		return "review"
	case domain.SignalAwaitingReview:
		return "waiting"
	case domain.SignalChecksRunning:
		return "checks"
	case domain.SignalDraft:
		return "draft"
	case domain.SignalMerged:
		return "merged"
	case domain.SignalStale:
		return "stale"
	case domain.SignalNoPR:
		return "pushed"
	case domain.SignalPROpen, domain.SignalPRAuthor:
		if r.pr != nil && r.pr.Draft {
			return "draft"
		}
		return "open"
	}
	return "quiet"
}

func (m *Model) bandStyle(band domain.Band) lipgloss.Style {
	switch band {
	case domain.BandLive:
		return m.parts.ToneStyle(theme.StatusInfo).Bold(true)
	case domain.BandBlocked:
		return m.parts.ToneStyle(theme.StatusNegative).Bold(true)
	case domain.BandAct:
		return m.parts.ToneStyle(theme.StatusWarning).Bold(true)
	case domain.BandWaiting:
		return m.parts.ToneStyle(theme.StatusInfo)
	case domain.BandTidy:
		return m.parts.MutedStyle()
	default:
		return m.parts.FaintStyle()
	}
}

func (m *Model) signalStyle(kind domain.SignalKind) lipgloss.Style {
	// A dead session is named before the bands are consulted, because it is
	// the one signal whose ink has to differ from a neighbouring state rather
	// than from a band: "claude running" and "claude dead" are the same row's
	// two answers, and drawing both in the band's colour would make the words
	// the only difference between them.
	if kind == domain.SignalAgentDead {
		return m.parts.FaintStyle()
	}

	switch kind.Band() {
	case domain.BandLive:
		return m.parts.ToneStyle(theme.StatusInfo).Bold(true)
	case domain.BandBlocked:
		return m.parts.ToneStyle(theme.StatusNegative)
	case domain.BandAct:
		return m.parts.ToneStyle(theme.StatusWarning)
	case domain.BandWaiting:
		return m.parts.ToneStyle(theme.StatusInfo)
	default:
		return m.parts.MutedStyle()
	}
}

// sinceText reads as English for both ends of the scale: "just now" rather
// than "now ago", "2d ago" rather than "2d".
func sinceText(d time.Duration) string {
	if short := domain.ShortDuration(d); short != "now" {
		return short + " ago"
	}
	return "just now"
}

func (m *Model) ageText(at time.Time) string {
	if at.IsZero() {
		return "   -"
	}
	return fmt.Sprintf("%4s", domain.ShortDuration(m.now().Sub(at)))
}

// detail describes the selected row in the space one glance can hold.
func (m *Model) detail() string {
	height := m.detailHeight()
	r, ok := m.selected()
	if !ok {
		return strings.Repeat("\n", height)
	}

	var lines []string
	switch r.kind {
	case rowRepo:
		lines = []string{
			theme.Hyperlink(repoTarget(r.repo), m.parts.RepoName(repoLabel(r.repo), m.width)),
			m.parts.InkStyle().Render(r.repo.Err.Error()),
			theme.Hyperlink(fileTarget(r.repo.Path), m.parts.Muted(r.repo.Path)),
		}
	case rowPullRequest:
		head, rows := m.pullRequestDetail(r)
		lines = append([]string{head}, m.parts.DetailRows(rows, m.width)...)
	default:
		head, rows := m.branchDetail(r)
		lines = append([]string{head}, m.parts.DetailRows(rows, m.width)...)
	}
	// The badges keep the pane's last row whatever the row above them holds,
	// so a click lands on the same line for every selection.
	if line := m.badgeLine(); line != "" {
		lines = append(lines[:min(len(lines), height-1)], make([]string, max(0, height-1-len(lines)))...)
		lines = append(lines, line)
	}

	var b strings.Builder
	for i := 0; i < height; i++ {
		if i < len(lines) {
			b.WriteString(theme.Truncate(lines[i], m.width))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// branchDetail is a branch's head line and its detail rows.
func (m *Model) branchDetail(r row) (string, []theme.Detail) {
	branch := r.branch

	head := m.parts.InkStyle().Render(branch.Name) +
		m.parts.Muted("  in  ") +
		m.parts.RepoName(repoLabel(r.repo), m.width)
	switch wt := branch.Worktree; {
	case wt == nil:
		// The affordance is on the row it applies to, as the footer's w is.
		head += m.parts.Muted("  no worktree — w cuts one")
	case !wt.Main:
		// The same affordance-on-the-row rule w follows: the footer says the
		// key exists, this says the selected branch is one of the few rows it
		// means anything on. It replaces the word "worktree" rather than
		// following the path, because a hint after a path this long is a hint
		// the truncation eats.
		label := "  worktree "
		if domain.RemovableWorktree(*r.repo, *branch, r.band) == nil {
			label = "  x removes "
		}
		head += m.parts.Muted(label + wt.Path)
	}

	rows := []theme.Detail{m.statusDetail(r)}

	if pr := branch.PR; pr != nil {
		text := fmt.Sprintf("#%d %s · %s", pr.Number, pr.Title, pr.State)
		if pr.Review != domain.ReviewNone {
			text += " · " + string(pr.Review)
		}
		if pr.Checks != domain.CheckUnknown {
			text += " · checks " + string(pr.Checks)
		}
		rows = append(rows, m.detailRow("pull request", text))
	} else {
		rows = append(rows, m.detailRow("pull request", m.pullRequestAbsence()))
	}

	local := branch.Head.Subject
	if local == "" {
		local = "no commits yet"
	}
	if up := branch.Upstream; up != nil {
		switch {
		case up.Gone:
			local = fmt.Sprintf("%s · upstream %s is gone", local, up.Ref)
		default:
			local = fmt.Sprintf("%s · %d ahead, %d behind %s", local, up.Ahead, up.Behind, up.Ref)
		}
	}
	rows = append(rows, m.detailRow("last commit", local))

	// The session line says which agent, which state, and when it last wrote.
	// The state is always one of three words — an unmeasured session says
	// "liveness unknown" rather than nothing, because a row that simply
	// omitted it would read as a session cappy had checked and found dead.
	if agent, ok := branch.LatestAgent(); ok {
		state := agent.Live.Label()
		if agent.Live == domain.LivenessUnknown {
			state = "liveness unknown"
		}
		text := fmt.Sprintf("%s %s · %s · wrote %s",
			agent.Agent(), agent.SessionID, state, sinceText(m.now().Sub(agent.LastWrite)))
		// The affordance sits on the row it means something on, as w and x do,
		// and it goes before the directory: a path is the one part of this
		// line long enough to be truncated, and it must not take the hint with
		// it.
		text += " · c prints a cd line"
		if dir := agent.Dir; dir != "" {
			text += " · in " + dir
		}
		rows = append(rows, m.detailRow("agent", text))
	}

	return head, rows
}

// pullRequestDetail describes a pull request with nothing checked out here.
// It names the author because that is what the row cannot: whose work this is
// is the first thing an operator asks of a branch they do not have.
func (m *Model) pullRequestDetail(r row) (string, []theme.Detail) {
	pr := r.pr

	head := m.parts.InkStyle().Render(fmt.Sprintf("#%d %s", pr.Number, pr.Title)) +
		m.parts.Muted("  in  ") +
		m.parts.RepoName(repoLabel(r.repo), m.width)

	text := string(pr.State)
	if pr.Draft {
		text += " · draft"
	}
	if pr.Review != domain.ReviewNone {
		text += " · " + string(pr.Review)
	}
	if pr.Checks != domain.CheckUnknown {
		text += " · checks " + string(pr.Checks)
	}
	if pr.ReviewRequested {
		text += " · your review is requested"
	}

	author := pr.Author
	if author == "" {
		author = "unknown"
	}

	// The affordance is on the row it applies to, the rule w and x follow: the
	// footer's R says the key exists, this says the selected row is one it
	// means something on. A board wired without a reviewer offers nothing,
	// because on that board the key does nothing.
	if m.reviewer != nil {
		text += " · v reviews it"
	}

	return head, []theme.Detail{
		m.statusDetail(r),
		m.detailRow("pull request", text),
		m.detailRow("author", author+" · "+pr.HeadRef),
		{Label: "page", Value: theme.Hyperlink(pr.URL, m.parts.InkStyle().Render(pr.URL))},
	}
}

// reasons is every reason behind the row's badge, with the band they ranked
// it into: the badge names the loudest, and this is where the rest are read —
// the pane's status row, or the hover-card where the pane collapsed.
func reasons(r row) string {
	if r.kind == rowRepo {
		return "unreadable · " + r.repo.Err.Error()
	}
	text := r.band.Label()
	for _, s := range r.signals {
		text += " · " + s.Text
	}
	return text
}

func (m *Model) statusDetail(r row) theme.Detail { return m.detailRow("status", reasons(r)) }

// badge is one place the selected row can take the operator, drawn on the
// pane's last line. The renderer and the click handler read one slice, for
// the chips' reason: two derivations of where a badge sits are two answers to
// which one was clicked.
type badge struct {
	kind  string // theme.Glyphs' key for the mark
	label string
	// url is a page, drawn as an OSC 8 hyperlink and opened on a click as o
	// opens it; line is a command a click ends the board on, unless dir
	// names where a wired focus port opens a shell instead, as enter does;
	// open hands the row's session to the focus port, as e does.
	url, line  string
	dir        string
	open       bool
	col, width int
}

// badgeGap separates two badges, and badgeIndent is DetailRows' value
// column: the pane's widest label, "pull request", and two. The badge line's
// own label is padded to it, so the badges line up under every other value in
// the pane and a click is measured from one column.
const (
	badgeGap    = " "
	badgeIndent = len("pull request") + 2
)

// badges are the targets the selected row actually has. A target that does
// not exist draws no badge: a badge that did nothing when clicked would read
// as the board being broken rather than as the row having nowhere to go.
func (m *Model) badges() []badge {
	r, ok := m.selected()
	if !ok {
		return nil
	}

	var out []badge
	if pr := selectedPR(r); pr != nil && pr.URL != "" {
		out = append(out, badge{kind: "pull-request", label: fmt.Sprintf("PR #%d", pr.Number), url: pr.URL})
	}

	worktree, worktreeDir := "", ""
	if r.branch != nil && r.branch.Worktree != nil && r.branch.Worktree.Path != "" {
		worktreeDir = r.branch.Worktree.Path
		worktree = "cd " + shellQuote(worktreeDir)
	}

	// The session line is spelled as agentrun's Notice footer spells it. Only
	// a Claude session is resumed by its id: codex publishes no resume cappy
	// has established, so it gets the directory alone. It names the profile
	// the session was found under, since resuming under another finds nothing. A line that would only
	// repeat the worktree's is not a second badge.
	if r.branch != nil {
		if agent, ok := r.branch.LatestAgent(); ok {
			dir := agent.Dir
			if dir == "" && r.branch.Worktree != nil {
				dir = r.branch.Worktree.Path
			}
			if dir != "" {
				line, label, opens := "cd "+shellQuote(dir), "cd session", dir
				if agent.Harness == agentlog.HarnessClaudeCode && agent.SessionID != "" {
					resume := "claude -r " + shellQuote(agent.SessionID)
					if agent.ConfigDir != "" {
						resume = "CLAUDE_CONFIG_DIR=" + shellQuote(agent.ConfigDir) + " " + resume
					}
					line, label, opens = line+" && "+resume, "resume", ""
				}
				if line != worktree {
					out = append(out, badge{kind: "session", label: label, line: line, dir: opens})
				}
			}
		}
	}

	// Opening reaches the session by its id, so only a session with one is
	// offered, and only where a focus port is wired to reach it.
	if _, ok := m.openableSession(); ok {
		out = append(out, badge{kind: "session", label: "open", open: true})
	}

	if worktree != "" {
		out = append(out, badge{kind: "worktree", label: "cd worktree", line: worktree, dir: worktreeDir})
	}

	// A badge the line has no room for is dropped whole, with every one after
	// it: half a button is a click that lands on nothing it names.
	col := badgeIndent
	for i := range out {
		if i > 0 {
			col += len(badgeGap)
		}
		out[i].col = col
		out[i].width = m.badgePiece(out[i]).Width
		if col+out[i].width > m.width {
			return out[:i]
		}
		col += out[i].width
	}
	return out
}

// badgePiece draws a badge: a page is theme's link, a command theme's text
// button.
func (m *Model) badgePiece(b badge) theme.Piece {
	label := m.glyphs.Badge(b.kind, b.label)
	if b.url != "" {
		return m.parts.Link(b.url, label)
	}
	return m.parts.Button(theme.Button{Label: label, Kind: theme.ButtonText})
}

// badgeLine draws the badges, or nothing for a row with nowhere to go.
func (m *Model) badgeLine() string {
	badges := m.badges()
	if len(badges) == 0 {
		return ""
	}
	parts := make([]string, len(badges))
	for i, b := range badges {
		parts[i] = m.badgePiece(b).View
	}
	label := theme.Pad("go to", badgeIndent-2)
	return m.parts.DetailRows([]theme.Detail{{Label: label, Value: strings.Join(parts, badgeGap)}}, m.width)[0]
}

// badgeLineY is the row the badge line is drawn on: the pane's last.
func (m *Model) badgeLineY() int { return m.geometry().quick.Max.Y - 1 }

// shellQuote quotes s for a POSIX shell only when it needs it, as agentrun's
// Notice footer does, so the common line is the one a person would have typed.
func shellQuote(s string) string {
	if s != "" && shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// staleAfter is how old a source's reading may be before the board says its
// age: GitHub is read behind the board about once a minute, so a reading five
// times that old is one the refresh is not keeping up with.
const staleAfter = 5 * time.Minute

// stale is whether state's reading is older than staleAfter.
func (m *Model) stale(state domain.SourceState) bool {
	return !state.RefreshedAt.IsZero() && m.now().Sub(state.RefreshedAt) > staleAfter
}

// pullRequestAbsence is careful about which absence it is reporting. With the
// GitHub source off or failing, cappy does not know that a branch has no pull
// request — it knows it did not ask; before its first reading it has not
// heard; and an old reading's none is that reading's.
func (m *Model) pullRequestAbsence() string {
	for _, s := range m.board.Sources {
		if s.Name != domain.SourceGitHub {
			continue
		}
		switch {
		case s.Skipped:
			return "not checked — the GitHub source is off"
		case s.Err != nil:
			return "unknown — " + s.Err.Error()
		case s.RefreshedAt.IsZero():
			return "not yet read — GitHub has not answered yet"
		case m.stale(s):
			return "none, as of " + sinceText(m.now().Sub(s.RefreshedAt))
		}
	}
	return "none"
}

// detailRow is a label and its plain value, in the pane's value ink.
func (m *Model) detailRow(label, value string) theme.Detail {
	return theme.Detail{Label: label, Value: m.parts.InkStyle().Render(value)}
}

// footer carries the handful of keys that are always available, or the filter
// line while one is being typed. The rest live behind ?.
func (m *Model) footer() string {
	if line, ok := m.overlayFooter(); ok {
		return line
	}
	return m.screenFooter()
}

// overlayFooter is the footer of whatever is open over the tab, in precedence
// order, and false when nothing is.
func (m *Model) overlayFooter() (string, bool) {
	switch {
	case m.filtering:
		return m.parts.Heading("find: ") +
			m.parts.InkStyle().Render(m.view.query+"▏") + "\n", true
	case m.scheduling.open:
		return m.scheduleFooter(), true
	case m.err != nil:
		// An error's words outrank the keys on every tab until whatever failed
		// is tried again: its toast says only that something failed, because a
		// toast never carries an error's words — see theme.Toast.
		return m.parts.Tone(theme.StatusNegative, theme.Truncate("cappy-worker: "+m.err.Error(), m.width)) + "\n", true
	case m.form.open && m.form.batch:
		return m.scratchFooter(), true
	case m.form.open:
		return m.taskFormFooter(), true
	case m.hotkeys.open:
		return m.keyLine([][2]string{
			{"enter", "bind"},
			{"↑↓", "target"},
			{"esc", "close"},
		}), true
	case m.answering.open:
		return m.answerFooter(), true
	}
	return "", false
}

// taskFormFooter is the new-task form's keys at each step of a draft.
func (m *Model) taskFormFooter() string {
	if m.form.drafting {
		return m.keyLine([][2]string{{"esc", "discard"}})
	}
	if m.form.drafted {
		return m.keyLine([][2]string{
			{"enter", "save"},
			{"esc", "discard"},
		})
	}
	return m.keyLine([][2]string{
		{"enter", "draft"},
		{"esc", "discard"},
	})
}

// screenFooter is the showing tab's keys.
func (m *Model) screenFooter() string {
	switch m.screen {
	case screenCockpit:
		var keys [][2]string
		if m.overview != nil {
			keys = append(keys, [2]string{"o", "overview"})
		}
		return m.keyLine(append(keys, [][2]string{{"r", "refresh"}, {"?", "help"}}...))
	case screenPlan:
		return m.keyLine([][2]string{{"↑↓", "scroll PLAN"}, {"r", "refresh"}, {"?", "help"}})
	case screenQuota:
		return m.keyLine([][2]string{
			{"↑↓", "scroll"},
			{"r", "refresh"},
			{"?", "help"},
		})
	case screenLog:
		return m.keyLine([][2]string{
			{"↑↓", "scroll"},
			{"?", "help"},
		})
	case screenSessions:
		return m.sessionsFooter()
	case screenTasks:
		return m.tasksFooter()
	}
	return m.reposFooter()
}

// sessionsFooter is the sessions tab's keys: the transcript pane's, the filter
// line's, or the list's.
func (m *Model) sessionsFooter() string {
	if m.paneFocused() {
		return m.keyLine([][2]string{
			{"↑↓", "scroll"},
			{"←", "back to the list"},
		})
	}
	if m.runFilter.focused {
		pairs := [][2]string{{"type", "filter"}}
		if len(m.menu()) > 0 {
			pairs = append(pairs, [2]string{"↑↓", "choose"}, [2]string{"enter", "complete"}, [2]string{"esc", "close the menu"})
		} else {
			pairs = append(pairs, [2]string{"enter", "to the list"}, [2]string{"esc", "clear"})
		}
		return m.keyLine(pairs)
	}
	return m.keyLine([][2]string{
		{"↑↓", "move"},
		{"/", "filter"},
		{"→", "focus transcript"},
		{"enter", "copy path"},
		{"⇧enter", "copy markdown"},
		{"r", "refresh"},
		{"?", "help"},
	})
}

// tasksFooter is the tasks tab's keys: the schedules', the find line's, or the
// library's, whose actions are a question's where one is selected.
func (m *Model) tasksFooter() string {
	if m.scheduleView {
		return m.scheduleViewFooter()
	}
	if !m.taskListFocus {
		return m.keyLine([][2]string{
			{"type", "find"},
			{"↓", "to the list"},
			{"esc", "clear"},
			{"?", "help"},
		})
	}
	pairs := [][2]string{{"↑↓", "select"}}
	acts := [][2]string{{"s", "start"}, {"d", "delete"}, {"c", "schedules"}}
	if _, ok := m.selectedQuestion(); ok {
		acts = [][2]string{{"enter", "answer"}, {"x", "dismiss"}}
	}
	section := [2]string{"f", "done"}
	if m.doneSection {
		section = [2]string{"f", "open"}
	}
	pairs = append(append(pairs, [2]string{"/", "find"}, section), acts...)
	return m.keyLine(append(pairs, [][2]string{
		{"r", "refresh"},
		{"?", "help"},
	}...))
}

// reposFooter is the repos tab's keys.
func (m *Model) reposFooter() string {
	pairs := [][2]string{{"↑↓", "move"}}
	if m.opener != nil {
		pairs = append(pairs, [2]string{"enter", "open here"})
	}
	pairs = append(pairs, [][2]string{
		{"/", "find"},
		{"f", m.view.filter.String()},
		{"s", m.view.sort.String()},
		{"a", m.everythingLabel()},
	}...)
	// o and w are offered only on a row they act on: a key the footer names
	// on a row where it does nothing reads as the board being broken.
	row, selected := m.selected()
	if selected && newPRTarget(row) != "" {
		pairs = append(pairs, [2]string{"o", "open PR"})
	}
	if selected && m.cutsWorktree(row) {
		pairs = append(pairs, [2]string{"w", "worktree"})
	}
	pairs = append(pairs, [2]string{"r", "refresh"})
	if m.opener != nil {
		pairs = append(pairs, [2]string{"e", "open session"})
	}
	pairs = append(pairs, [][2]string{
		{"x", "remove"},
		{"p", "prune repo"},
		{"v", "review"},
		{"b", "desk key"},
		{"?", "help"},
	}...)
	if m.watchState.Conflict && m.watchState.PollerPID > 0 {
		// First, so it outlives every other key: the header names the pid and
		// this is how to stop it.
		pairs = append([][2]string{{"t", "stop poller"}}, pairs...)
	}
	return m.keyLine(pairs)
}

// everythingLabel is what a would show: everything, or back to what needs
// you once everything is showing.
func (m *Model) everythingLabel() string {
	if m.view.filter == showAll {
		return defaultFilter.String()
	}
	return showAll.String()
}

// keyLine renders a footer's keys as theme's help, dropping what will not fit.
//
// A narrow terminal drops keys off the right rather than wrapping the footer
// onto a second line, which would push the list out of alignment on every
// repaint. The order is most-used first, so what survives is what is worth
// surviving; ? stays last but one so the rest stays discoverable.
func (m *Model) keyLine(pairs [][2]string) string {
	keys := make([]binding.Binding, 0, len(pairs))
	for _, p := range pairs {
		keys = append(keys, binding.NewBinding(binding.WithKeys(p[0]), binding.WithHelp(p[0], p[1])))
	}
	return m.parts.ShortHelp(m.width, keys) + "\n"
}

// help is the full keybinding reference, the body of the modal ? opens over
// the tab. Every tab's help opens with every tab, from tabHelp, so the strip
// is never the only place a screen is named, and a terminal short enough to
// cut the modal still shows how to leave.
func (m *Model) help() string {
	every := tabHelp()
	if m.pacingDoor != nil {
		every = append(every[:3:3], append([][2]string{{"u / click pace", "start a boost, stop a live one, or lift a written hold — asks first; a quota-floor hold is said, never lifted"}}, every[3:]...)...)
	}
	if m.workerSwitch != nil {
		every = append(every[:3:3], append([][2]string{{"W / click worker", "send to the next listed worker — asks first; no worker stops and no work moves"}}, every[3:]...)...)
	}
	return m.helpSections(append(every, m.screenHelp()...))
}

// screenHelp is the showing tab's own keys.
func (m *Model) screenHelp() [][2]string {
	switch m.screen {
	case screenCockpit:
		return [][2]string{
			{"r", "re-read the workspace, the library, the loop, the run log, the burn and quota now"},
			{"o", "ask claude for an overview of the work, opened where [focus] open says — asks first"},
		}
	case screenLog:
		return [][2]string{
			{"↑ / ↓", "scroll the log; the wheel scrolls it too"},
			{"ctrl+f / ctrl+b", "page down / up"},
			{"g", "the oldest line held; scrolling back to the end follows it again"},
		}
	case screenQuota:
		return [][2]string{
			{"↑ / ↓", "scroll the board"},
			{"ctrl+f / ctrl+b", "page down / up"},
			{"r", "re-read quota now: every stored subscription's usage endpoint"},
		}
	case screenSessions:
		return append(append([][2]string{
			{"↑ / ↓", "select a session, or scroll the focused transcript"},
			{"→ / ←", "focus the transcript / give the list back"},
			{"g / end", "first / last"},
			{"/", "the filter line, its terms ANDed; a menu offers fields and values,"},
			{"", "↑↓ and enter to complete, esc closes it, then clears the line:"},
		}, runFilterHelp()...), [][2]string{
			{"click", "select a session, or focus the transcript"},
			{"pgdn / pgup", "scroll the transcript"},
			{"enter", "copy its transcript path to the clipboard"},
			{"shift+enter", "copy its transcript to the clipboard as markdown"},
			{"click open", "open the selected session as [focus] says for its harness"},
			{"r", "refresh the sessions, run log, cap and burn now"},
		}...)
	case screenTasks:
		if m.scheduleView {
			return scheduleViewHelp()
		}
		return append([][2]string{
			{"/", "the tab opens on the first task; / gives the find field focus, where"},
			{"", "every letter and digit is text, fuzzy-matching each task's title and"},
			{"", "prompt; tab still changes tab"},
			{"↓ / ↑", "from the field to the first task / from the first task back to it"},
			{"esc", "in the field, clear it"},
			{"↑ / ↓ / wheel", "select the task the details pane shows, within the open or the done section"},
			{"pgdn / pgup / wheel on it", "scroll the open summary right of the list"},
			{"f / click its line", "cross between the open section — the questions and every task not done — and the done"},
			{"click a task", "select it"},
			{"click new task", "n, from the button under the tab bar"},
			{"c / click schedules", "the scheduled tasks in the list's place, where n schedules one; esc comes back"},
			{"s / click start", "start the selected saved task now, on the worker and outside the loop — asks first; a running or done one is refused"},
			{"d / click delete", "delete the selected task if nothing ever ran, scheduled or finished it — asks first"},
			{"r", "re-read the questions, the library, the queue and the schedules now"},
		}, questionsHelp()...)
	case screenPlan:
		return [][2]string{
			{"↑ / ↓ / wheel", "scroll PLAN a line"},
			{"pgdn / pgup", "scroll PLAN half its window"},
			{"g / end", "PLAN's first / last line"},
			{"r", "re-read PLAN, LAUNCH, the run log and the schedule now"},
		}
	}
	return [][2]string{
		{"↑ / ↓", "move between rows"},
		{"g / end", "first / last row"},
		{"ctrl+f / ctrl+b", "page down / up"},
		{"enter", "open a shell in the row's session directory, else its worktree, where [focus] open says"},
		{"/", "find — matches repository, branch, pull request, signal"},
		{"a", "show everything, or back to what needs you"},
		{"f", "cycle filter: needs you, live, tidy up, all"},
		{"click a chip", "narrow to that band; click it again to clear"},
		{"s", "cycle sort: band, recent, name"},
		{"e / click open", "open the row's agent session as [focus] says for its harness"},
		{"w", "check the selected branch out here, and cd into the new worktree"},
		{"x", "remove a tidy branch's worktree — asks first, and refuses anything unsaved"},
		{"p", "prune the selected row's repository: every worktree x would remove there, and each merged branch — asks once"},
		{"o", "open a pull request for the selected pushed branch, where it has none"},
		{"v", "start an agent reviewing the selected pull request — asks first"},
		{"b", "bind or clear a desk key, read by serve at start — asks first"},
		{"t", "stop the other process polling chat, by its pid — asks first"},
		{"r", "refresh every source now"},
		{"esc", "clear the find, then back to what needs you"},
	}
}

func (m *Model) helpSections(sections [][2]string) string {
	lines := make([]string, len(sections))
	for i, sec := range sections {
		lines[i] = m.parts.Heading(fmt.Sprintf("%-16s", sec[0])) + m.parts.Muted(sec[1])
	}
	return strings.Join(lines, "\n")
}
