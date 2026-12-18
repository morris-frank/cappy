package tui

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/theme"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// The cockpit: `cappy launch`'s first tab and the one it opens on, a
// dashboard of four cards drawn in theme's Card — the task loop, the repos,
// the finished tasks' summary and the quota — each answered from the reading its own tab already takes
// rather than a reader of its own: the library, schedule, LAUNCH and run log
// the tasks tab reads, the loop and launches the sessions tab reads, the
// header's burn and pacing, the board the repos tab collects, and the board
// `cappy-worker account show` draws for the quota tab. Two readers of one source would
// be two answers to one question. The summary card is the exception: it reads
// the watch's task digest through TaskDigest, a port no tab reads.
//
// A source that was not read is said, never drawn as empty: an unread value
// is a question mark and never zero, a library nobody read is not zero tasks,
// and a board not yet collected is not a workspace with nothing to do. It
// writes nothing itself: o, after y, opens an overview session (overview.go), and the boost and hold switches are the
// header's u, from every tab, drawn where the loop is read.

// refreshCockpit re-reads what the cockpit draws: the tasks tab's library,
// loop and questions, the run log's launches and the loop's phase, the
// header's burn, and the quota board, whose read asks each subscription's
// usage endpoint, so it is read only while the cockpit or the quota tab
// shows.
func (m *Model) refreshCockpit() tea.Cmd {
	return tea.Batch(m.refreshTasksTab(), m.refreshLoop(), m.readWave(m.launchSource, nil, m.chainSource), m.readBurn(), m.refreshQuota(), m.readDigest())
}

// TaskDigest answers the task digest the watch last composed: an error when
// it could not be read, and a zero ComposedAt when none was composed yet.
type TaskDigest interface {
	TaskDigest(ctx context.Context) (agentrun.DigestRecord, error)
}

// WithDigest wires the cockpit's summary card; without one it says so.
func WithDigest(d TaskDigest) Option {
	return func(m *Model) { m.digestSource = d }
}

type digestMsg struct {
	record agentrun.DigestRecord
	err    error
}

func (m *Model) readDigest() tea.Cmd {
	source := m.digestSource
	if source == nil {
		return nil
	}
	return func() tea.Msg {
		record, err := source.TaskDigest(context.Background())
		return digestMsg{record, err}
	}
}

// summaryCard is the finished tasks' recap, a model's reading and marked as
// the claim its provenance names, with how old it is; an absence is said in
// theme's empty state, a record nobody could read a question mark.
func (m *Model) summaryCard(width, height int) []string {
	inner := max(1, width-4)
	r := m.digest
	var note string
	var body []string
	switch {
	case m.digestSource == nil:
		body = []string{m.cardEmpty(theme.EmptyNotWired, "no task digest is wired for this board", inner)}
	case m.digestErr != nil:
		body = []string{m.unreadMark() + " " + m.parts.Muted(theme.Truncate("the summary could not be read", max(1, inner-2)))}
	case !m.digestRead:
		body = []string{m.cardEmpty(theme.EmptyReading, "reading the summary…", inner)}
	case r.ComposedAt.IsZero():
		body = []string{m.cardEmpty(theme.EmptyNothing, "no summary yet", inner)}
	case r.Finished.Tasks == 0:
		body = []string{m.cardEmpty(theme.EmptyNothing, "no task finished lately", inner)}
	default:
		note = string(r.Finished.Provenance.Claim) + " · " + strings.TrimSpace(m.ageText(r.ComposedAt)) + " ago"
		body = m.parts.Markdown(r.Finished.Text, inner)
	}
	return m.parts.Card("summary", note, body, width, height)
}

// handleCockpitKey is the keys every tab has, refresh, and the overview's o.
func (m *Model) handleCockpitKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "q":
		return m, tea.Quit
	case "?":
		m.helping = !m.helping
	case "esc":
		m.helping = false
	case "r":
		return m, tea.Batch(m.collect(), m.refreshCockpit())
	case "o":
		m.askForOverview()
	}
	return m, nil
}

// cockpitWide is the width from which the task-loop and repo cards sit side
// by side above the quota card; narrower, the three are stacked in order.
const cockpitWide = 96

// cockpitBody is the cards, drawn to the content slot's height.
func (m *Model) cockpitBody() string {
	lines, _ := m.cockpitLines()
	var b strings.Builder
	for _, line := range padLines(lines, m.logHeight()) {
		b.WriteString(theme.Truncate(line, m.width))
		b.WriteByte('\n')
	}
	return b.String()
}

// cockpitLines is the cards' lines and the local-work line's click targets,
// placed where the repo card puts that line. Each card is as tall as what it
// holds while the body has room, the repo card cut first, and cards side by
// side as tall as the taller.
func (m *Model) cockpitLines() ([]string, []localTarget) {
	height, width := m.logHeight(), m.width
	loop, quota := m.loopCardBody(), m.quotaCardBody(width-4)
	quotaH := min(len(quota)+2, max(3, height/3))
	summaryH := min(len(m.summaryCard(width, 0)), max(3, height/4))
	quotaH = min(quotaH, max(3, height-summaryH))
	if width < cockpitWide {
		gaps := 3 * theme.CardGap
		loopH := min(len(loop)+2, max(3, height-quotaH-summaryH-4-gaps))
		repoH := max(3, min(m.repoNatural(width), height-loopH-quotaH-summaryH-gaps))
		repo, targets := m.repoCard(width, repoH)
		for i := range targets {
			targets[i].row += loopH + theme.CardGap
		}
		return theme.Stack(m.parts.Card("task loop", "", loop, width, loopH), repo,
			m.summaryCard(width, summaryH), m.parts.Card("quota", "", quota, width, quotaH)), targets
	}
	left := m.loopCardWidth()
	right := width - left - theme.CardGap
	topH := max(3, min(max(len(loop)+2, m.repoNatural(right)), height-quotaH-summaryH-2*theme.CardGap))
	repo, targets := m.repoCard(right, topH)
	for i := range targets {
		targets[i].col += left + theme.CardGap
	}
	return theme.Stack(theme.Beside(m.parts.Card("task loop", "", loop, left, topH), repo),
		m.summaryCard(width, summaryH), m.parts.Card("quota", "", quota, width, quotaH)), targets
}

// repoNatural is the repo card's height with every row it holds drawn.
func (m *Model) repoNatural(width int) int {
	lines, _ := m.repoCard(width, 0)
	return len(lines)
}

// cardEmpty is an absence inside a card as theme's empty state, which says
// which absence it is: nothing, not read yet, failed or not wired.
func (m *Model) cardEmpty(k theme.EmptyKind, text string, width int) string {
	return m.parts.EmptyState(k, theme.Truncate(text, max(1, width-2))).View
}

// unread says the workspace has not been collected yet: a board nobody read
// is not a workspace with nothing to do.
func (m *Model) unread() bool { return len(m.board.Sources) == 0 && len(m.board.Repos) == 0 }

// unreadMark is a value nobody read: a question mark, never zero.
func (m *Model) unreadMark() string { return m.parts.Faint("?") }

// loopCardBody is the task loop as label-value rows: the library by state,
// the open questions and the schedule's badge, the loop's pacing and phase, the lanes LAUNCH
// names, the boost and hold switches, the burn, the last plan, what the
// launches took and the wave's outcomes.
func (m *Model) loopCardBody() []string {
	var tasks string
	switch {
	case m.taskStates == nil:
		tasks = m.parts.Muted("library not wired")
	case m.libraryErr != nil:
		tasks = m.parts.Tone(theme.StatusWarning, "library failed to read")
	case !m.libraryRead:
		tasks = m.parts.Muted("library not read yet")
	default:
		tasks = m.taskCounts(m.library.Counts())
	}
	rows := []theme.Detail{{Label: "tasks", Value: tasks}, m.questionsDetail()}
	if shield, ok := m.loopShield(); ok {
		rows = append(rows, theme.Detail{Label: "schedule", Value: shield.View})
	}
	loop := m.parts.Muted("not wired")
	switch {
	case m.chainSource == nil:
	case !m.chainRead:
		loop = m.parts.Muted("not read yet")
	default:
		loop = m.parts.Muted(loopPacingText(m.chain) + " · " + m.loopPhaseText(m.chain.step))
	}
	boost, hold := m.pacingSwitches()
	rows = append(rows,
		theme.Detail{Label: "loop", Value: loop},
		theme.Detail{Label: "lanes", Value: m.lanesValue()},
		theme.Detail{Label: "boost", Value: boost},
		theme.Detail{Label: "hold", Value: hold},
		theme.Detail{Label: "burn", Value: m.burnValue()},
		theme.Detail{Label: "plan", Value: m.planValue()},
		theme.Detail{Label: "runs", Value: m.runsValue()},
		theme.Detail{Label: "wave", Value: m.waveValue()},
	)
	return m.parts.DetailRows(rows, max(1, m.loopCardWidth()-4))
}

// loopCardWidth is the task-loop card's width at this terminal.
func (m *Model) loopCardWidth() int {
	if m.width < cockpitWide {
		return m.width
	}
	return min(max(50, m.width/2), 64)
}

// lanesValue is how many lanes LAUNCH names, an item with no lane counted by
// its branch.
func (m *Model) lanesValue() string {
	if m.loopFiles == nil || !m.loop.read || m.loop.upcomingErr != nil {
		return m.unreadMark()
	}
	lanes := map[string]bool{}
	for _, u := range m.loop.upcoming {
		lanes[cmp.Or(u.Lane, u.Branch)] = true
	}
	return m.counter(len(lanes), "in LAUNCH")
}

// pacingSwitches are the boost and hold as theme's switches, read from the
// pacing the header's u acts on, each followed by what u would do to it now.
// A floor hold is measured, never written, so its switch is drawn disabled.
func (m *Model) pacingSwitches() (boost, hold string) {
	if !m.burnRead || !m.burn.PacingKnown {
		return m.unreadMark(), m.unreadMark()
	}
	p := m.burn.Pacing
	off := func() string { return m.parts.Switch(false, theme.ControlNormal).View + m.parts.Muted(" off") }
	boost, hold = off(), off()
	if p.Boosted > 0 {
		until := m.now().Add(p.Boosted).In(m.now().Location()).Format("15:04")
		boost = m.parts.Switch(true, theme.ControlNormal).View + m.parts.Muted(" on until "+until)
	}
	switch {
	case p.Held > 0:
		hold = m.parts.Switch(true, theme.ControlNormal).View + m.parts.Muted(" on · "+minutes(p.Held)+" left")
		if p.HoldReason != "" {
			hold += m.parts.Muted(" · " + p.HoldReason)
		}
	case m.paced && m.pacing.Floor.Held:
		hold = m.parts.Switch(true, theme.ControlDisabled).View + m.parts.Muted(" the quota floor holds")
	}
	if m.pacingDoor != nil {
		switch m.pacingOffer() {
		case offerStartBoost:
			boost += m.parts.Faint(" · u starts")
		case offerStopBoost:
			boost += m.parts.Faint(" · u stops")
		case offerLiftHold:
			hold += m.parts.Faint(" · u lifts")
		}
	}
	return boost, hold
}

// burnSeenCap is how many burn readings the sparkline keeps.
const burnSeenCap = 24

// keepBurn keeps one burn reading for the sparkline, oldest first.
func (m *Model) keepBurn(ratio float64) {
	m.burnSeen = append(m.burnSeen, ratio)
	if len(m.burnSeen) > burnSeenCap {
		m.burnSeen = m.burnSeen[len(m.burnSeen)-burnSeenCap:]
	}
}

// burnValue is the burn readings this board took as braille dots, two to a
// cell, and the last one's number. They are the readings of this launch and
// nothing older: no port keeps a history, and none is written for one.
func (m *Model) burnValue() string {
	if !m.burnRead || !m.burn.Known {
		return m.unreadMark()
	}
	value := m.parts.Heading(fmt.Sprintf("%.1f×", m.burn.Ratio))
	if seen := m.burnSeen[len(m.burnSeen)%2:]; len(seen) >= 2 {
		value = m.parts.BrailleSpark(seen, theme.Subject).View + " " + value
	}
	return value
}

// planValue is when the orchestrator last ended a pass, as the run log
// records it.
func (m *Model) planValue() string {
	if m.launchSource == nil || !m.launchesRead {
		return m.unreadMark()
	}
	for _, l := range m.launches {
		if strings.Contains(l.LoopPass, "orchestrator") && !l.FinishedAt.IsZero() {
			return m.parts.Heading(l.FinishedAt.In(m.now().Location()).Format("15:04")) +
				m.parts.Muted(" · "+strings.TrimSpace(m.ageText(l.FinishedAt))+" ago")
		}
	}
	return m.parts.Muted("no plan recorded")
}

// runEdges are the histogram's buckets' upper bounds; the last is open.
var runEdges = []time.Duration{5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour}

// runsValue is what the recorded launches took, as one row of columns over
// runEdges' buckets, shortest left, then how many and their median. A launch
// whose record cannot say is not counted.
func (m *Model) runsValue() string {
	if m.launchSource == nil || !m.launchesRead {
		return m.unreadMark()
	}
	var took []time.Duration
	counts := make([]float64, len(runEdges)+1)
	for _, l := range m.launches {
		d := l.Ran()
		if d <= 0 {
			continue
		}
		took = append(took, d)
		i, _ := slices.BinarySearch(runEdges, d)
		counts[i]++
	}
	if len(took) == 0 {
		return m.parts.Muted("no run recorded")
	}
	slices.Sort(took)
	top := slices.Max(counts)
	return m.parts.Faint("5m ") + m.parts.Sparkline(counts, theme.Subject, 0, top).View + m.parts.Faint(" 2h+  ") +
		m.counter(len(took), "ended") + m.parts.Muted(" · median "+domain.ShortDuration(took[len(took)/2]))
}

// waveShown is how many of the wave's last outcomes are drawn as marks.
const waveShown = 12

// waveValue is the outcomes of the launches that were not a loop pass —
// the wave's lanes, and chat and board launches with them, which carry no
// About to tell apart — oldest left, then counted in runlog's words. Under
// --no-glyphs the counts alone say it.
func (m *Model) waveValue() string {
	if m.launchSource == nil || !m.launchesRead {
		return m.unreadMark()
	}
	var wave []Launch
	for _, l := range m.launches {
		if l.LoopPass == "" {
			wave = append(wave, l)
		}
	}
	if len(wave) == 0 {
		return m.parts.Muted("no launch recorded")
	}
	failed := 0
	for _, l := range wave {
		if l.Failed {
			failed++
		}
	}
	var marks string
	if mark := m.glyphs.StatusMark(runlogapp.WordOK); mark != runlogapp.WordOK {
		for i := min(len(wave), waveShown) - 1; i >= 0; i-- {
			if wave[i].Failed {
				marks += m.parts.Tone(theme.StatusNegative, m.glyphs.StatusMark(runlogapp.WordFailed))
			} else {
				marks += m.parts.Faint(mark)
			}
		}
		marks += " "
	}
	counts := m.counter(len(wave)-failed, runlogapp.WordOK)
	if failed > 0 {
		counts += m.parts.Muted(" · ") + m.parts.Tone(theme.StatusNegative, fmt.Sprintf("%d %s", failed, runlogapp.WordFailed))
	}
	return marks + counts
}

// repoCard is the repos tab's default view — the local work, then what needs
// you, ranked — closed by what is measured running, as one card height rows
// tall, or as tall as it holds at zero, with the local-work line's click
// targets placed in it.
func (m *Model) repoCard(width, height int) ([]string, []localTarget) {
	inner := max(1, width-4)
	if m.unread() {
		return m.parts.Card("repos", "", []string{m.cardEmpty(theme.EmptyReading, "the workspace has not been read yet", inner)}, width, height), nil
	}
	local, targets := m.cockpitLocalWork(inner)
	body := []string{local}
	for i := range targets {
		targets[i].row, targets[i].col = 1, targets[i].col+2
	}
	for _, s := range m.board.Sources {
		if s.Name == domain.SourceGit && s.Err != nil {
			body = append(body, m.cardEmpty(theme.EmptyUnreadable, "git failed: these rows may be partial", inner))
		}
	}
	running := m.runningLines(inner)
	rows := build(&m.board, view{sort: byBand, filter: defaultFilter}, m.now(), m.policy)
	room := max(0, height-2-len(body)-len(running))
	if height == 0 {
		room = len(rows)
	}
	switch {
	case len(rows) == 0:
		body = append(body, m.cardEmpty(theme.EmptyNothing, "nothing needs you", inner))
	default:
		repos := make([]*domain.Repo, len(rows))
		for i, r := range rows {
			repos[i] = r.repo
		}
		cols := m.columnsFor(inner+2, repos)
		for i, r := range rows {
			if i == room-1 && len(rows)-i > 1 {
				body = append(body, m.parts.Overflow(len(rows)-i, "on the repos tab").View)
				break
			}
			if i == room {
				break
			}
			body = append(body, strings.TrimPrefix(m.line(r, cols), "  "))
		}
	}
	return m.parts.Card("repos", fmt.Sprintf("%d need you", len(rows)), append(body, running...), width, height), targets
}

// runningLines is what is measured running, as the sessions tab counts it:
// a session nobody measured is counted apart and never drawn running, and an
// agents source that is off or failed is said.
func (m *Model) runningLines(width int) []string {
	for _, s := range m.board.Sources {
		if s.Name == domain.SourceAgents && (s.Err != nil || s.Skipped) {
			return []string{m.cardEmpty(theme.EmptyUnreadable, "agent sessions unknown: the source is off or failed", width)}
		}
	}
	unmeasured := 0
	for _, agent := range m.sessions() {
		if agent.live == domain.LivenessUnknown {
			unmeasured++
		}
	}
	summary := m.counter(len(m.running()), "measured running")
	if unmeasured == 0 {
		return []string{summary}
	}
	apart := m.counter(unmeasured, "unmeasured, not counted")
	if joined := summary + m.parts.Faint(" · ") + apart; lipgloss.Width(joined) <= width {
		return []string{joined}
	}
	return []string{summary, apart}
}

// quotaCardBody is each rotation entry's record line as the quota board drew
// it — its name, its meter and its state, which names the fuller window the
// meter is, an unmeasured entry keeping its dots — marked by its harness and laid side by side as width holds, or why
// there is none. The details under each entry are the quota tab's.
func (m *Model) quotaCardBody(width int) []string {
	switch {
	case m.quotaSource == nil:
		return []string{m.cardEmpty(theme.EmptyNotWired, "no quota reading is wired for this board", width)}
	case m.quotaErr != nil && len(m.quotaLines) == 0:
		return []string{m.parts.Tone(theme.StatusNegative, "quota could not be read: "+m.quotaErr.Error())}
	case !m.quotaRead:
		return []string{m.cardEmpty(theme.EmptyReading, "reading quota…", width)}
	}
	var entries, rest []string
	for start, i := 0, 0; i <= len(m.quotaLines); i++ {
		if i < len(m.quotaLines) && strings.TrimSpace(m.quotaLines[i]) != "" {
			continue
		}
		block := m.quotaLines[start:i]
		start = i + 1
		if len(block) == 0 || quotaHeading(block) != "rotation" {
			continue
		}
		lines := block[1:]
		for j := 0; j < len(lines); j++ {
			if isEntry(lines, j) {
				entries = append(entries, m.glyphs.FileKind(harnessOf(lines[j+1]))+" "+strings.TrimRight(lines[j], " "))
			} else if !isDetail(lines[j]) && len(entries) == 0 {
				rest = append(rest, lines[j])
			}
		}
	}
	var out []string
	if m.quotaErr != nil {
		out = append(out, m.parts.Tone(theme.StatusNegative, "quota could not be read: "+m.quotaErr.Error()))
	}
	if len(entries) == 0 {
		if len(rest) == 0 {
			rest = []string{m.cardEmpty(theme.EmptyNothing, "the quota board has no rotation", width)}
		}
		return append(out, rest...)
	}
	cell := 0
	for _, e := range entries {
		cell = max(cell, lipgloss.Width(e))
	}
	perRow := max(1, (width+accountGap)/(cell+accountGap))
	for len(entries) > 0 {
		row := entries[:min(perRow, len(entries))]
		entries = entries[len(row):]
		line := ""
		for i, e := range row {
			if i > 0 {
				line += strings.Repeat(" ", accountGap)
			}
			line += theme.Pad(e, cell)
		}
		out = append(out, strings.TrimRight(line, " "))
	}
	return out
}

// localTarget is where one repository's name is drawn on the local-work
// line: the body's row and the columns from col.
type localTarget struct {
	row, col, width int
	slug            string
}

// cockpitLocalWork is every repository holding work only this machine has —
// a measured dirty tree, or commits a local branch has not pushed — as one
// line of "<marks> <name>", newest domain.Activity.Last first and a
// repository with no reading last, with its click targets. Each mark is
// theme's icon badge over theme.Glyphs' mark, and the name the repository's
// without its owner, in the repos tab's ink; a click selects it on the repos
// tab, and what does not fit is counted as more on the repos tab. It reads
// the repos tab's board and nothing else. A pull request alone is not local
// work, since its commits are on the remote; a tree nobody measured is marked
// unknown, because leaving it out would draw it clean. There is no heading:
// the marks say what the line is.
func (m *Model) cockpitLocalWork(width int) (string, []localTarget) {
	for _, s := range m.board.Sources {
		if s.Name == domain.SourceGit && (s.Err != nil || s.Skipped) {
			return m.cardEmpty(theme.EmptyUnreadable, "git is off or failed: local work unknown", width), nil
		}
	}
	type item struct {
		view string
		repo *domain.Repo
	}
	var items []item
	for i := range m.board.Repos {
		repo := &m.board.Repos[i]
		marks := m.localWorkBadges(repo)
		if len(marks) == 0 {
			continue
		}
		prefix := strings.Join(marks, " ") + " "
		name := m.parts.RepoNameAlone(repoLabel(repo), max(1, width-lipgloss.Width(prefix)))
		items = append(items, item{prefix + name, repo})
	}
	if len(items) == 0 {
		return m.cardEmpty(theme.EmptyNothing, "no uncommitted or unpushed work", width), nil
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].repo.Activity.Last.After(items[j].repo.Activity.Last)
	})
	// Laid out by the drawn widths, two spaces between items; an item that
	// leaves no room for the count of those after it is where the line stops,
	// unless every one after it fits too, and the count says where the rest
	// are only where that fits.
	line, drawn := "", 0
	rest := 0
	for i, it := range items {
		rest += lipgloss.Width(it.view) + min(i, 1)*2
	}
	var targets []localTarget
	for i, it := range items {
		sep := 0
		if i > 0 {
			sep = 2
		}
		w := lipgloss.Width(it.view)
		need := drawn + sep + w
		if i < len(items)-1 && drawn+rest > width {
			need += 2 + lipgloss.Width(m.parts.Overflow(len(items)-i-1, "").View)
		}
		if need > width {
			more := m.parts.Overflow(len(items)-i, "on the repos tab").View
			if drawn+sep+lipgloss.Width(more) > width {
				more = m.parts.Overflow(len(items)-i, "").View
			}
			return line + strings.Repeat(" ", sep) + more, targets
		}
		line += strings.Repeat(" ", sep) + it.view
		targets = append(targets, localTarget{col: drawn + sep, width: w, slug: it.repo.Slug()})
		drawn += sep + w
		rest -= sep + w
	}
	return line, targets
}

// clickLocalWork selects the repository whose name is under (x, y) on the
// repos tab. Where the repos tab's narrowing hides it, the narrowing goes,
// since a selection nobody can see is none.
func (m *Model) clickLocalWork(x, y int) tea.Cmd {
	content := m.geometry().content
	_, targets := m.cockpitLines()
	for _, t := range targets {
		col := content.Min.X + t.col
		if y != content.Min.Y+t.row || x < col || x >= col+t.width {
			continue
		}
		if !m.selectRepo(t.slug) {
			m.view.filter, m.view.query = showAll, ""
			m.rebuild()
			m.selectRepo(t.slug)
		}
		return m.switchTo(screenBoard)
	}
	return nil
}

// selectRepo puts the cursor on the repository's first row, reporting whether
// it has one.
func (m *Model) selectRepo(slug string) bool {
	for i, r := range m.rows {
		if r.repo != nil && r.repo.Slug() == slug {
			m.cursor = i
			return true
		}
	}
	return false
}

// localWorkBadges are a repository's local-work marks as theme's icon
// badges: uncommitted work in a measured tree, commits ahead of upstream, and
// unknown for a tree or a repository nothing could read. A branch whose
// upstream is gone is none of them: the repos tab flags it as gone, and
// it is not local work. The mark is the word under --no-glyphs, so no badge
// relies on its colour.
func (m *Model) localWorkBadges(repo *domain.Repo) []string {
	var dirty, unpushed, unknown bool
	if repo.Err != nil {
		unknown = true
	}
	for _, b := range repo.Branches {
		if b.Upstream != nil && b.Upstream.Gone {
			continue
		}
		if wt := b.Worktree; wt != nil {
			switch {
			case !wt.DirtyKnown:
				unknown = true
			case wt.Dirty > 0:
				dirty = true
			}
		}
		if up := b.Upstream; up != nil && up.Ahead > 0 {
			unpushed = true
		}
	}
	var badges []string
	for _, mark := range []struct {
		on     bool
		word   string
		status theme.Status
	}{{dirty, "dirty", theme.StatusWarning}, {unpushed, "unpushed", theme.StatusInfo}, {unknown, "unknown", theme.StatusInfo}} {
		if mark.on {
			badges = append(badges, m.parts.IconBadge(m.glyphs.StatusMark(mark.word), mark.status, theme.FillNone).View)
		}
	}
	return badges
}

// ReadCockpit takes every reading the cockpit draws, once and in the caller's
// goroutine, which is what a single frame has in place of a running program.
func (m *Model) ReadCockpit() { m.settle(m.refreshCockpit()) }

// settle runs a command and every command a batch holds, handing each result
// to Update. What an answer asks for next is not run: a frame reads once.
func (m *Model) settle(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			m.settle(c)
		}
	case nil:
	default:
		m.Update(msg)
	}
}
