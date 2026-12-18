package tui

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/theme"
	publish "github.com/morris-frank/cappy/internal/publish/app"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// The sessions list: every session `cappy launch`'s sessions tab can enter —
// measured running, unmeasured, and the launches that ended — as one selection,
// with the selected one's transcript beside it.
//
// It reads the same launches as the wave from the same port: the run log is
// one fact and a second reader over it would be free to disagree about which
// launches are recent.
//
// Two things about the pane are load-bearing.
//
// A board session's transcript is READ, by the registry's own id
// (transcript.Reader.Named). A recorded launch's is INFERRED: a run record
// carries no session id and no transcript path, so what is shown is the session cappy believes ran in that
// launch's working directory inside that launch's window — the join, and what
// it cannot promise, is argued once at transcript.Reader.Locate and not
// re-derived here. The pane names the file it is showing for that reason: an
// operator who needs to be sure can look, and c hands them the path to look
// with.
//
// And the screen WRITES NOTHING. It reads the run log and it reads files
// another program owns — and e hands a session to the focus port, which
// writes nothing either; it records no run of its own, takes custody of no
// bytes, and keeps no copy of what it drew. A board that logged which
// transcripts an operator had read would be taking custody of an agent's
// working session by accident.

// runsPreviewFloor is the terminal width below which there is no pane at all.
// Two unreadable columns are worse than one readable one, so a narrow terminal
// keeps the list of launches and loses the preview rather than the reverse —
// the list is what the screen is for.
const runsPreviewFloor = 90

// runsListWidth is what the list gets where there is a pane. A third, floored
// so the repos tab's four columns still hold a repository and a branch, and
// capped so a very wide terminal spends its extra columns on the transcript,
// which is the part with something long to say.
const (
	runsListFloor = 56
	runsListCap   = 72
)

// Transcript is what cappy could find of one launch's session. Path is empty
// where nothing was found, which is an ordinary state — a pruned transcript, a
// working directory since removed — and not a failure.
type Transcript struct {
	Path string
	// Turns are the shared kernel's: a session's turn is one value whichever
	// context read it.
	Turns []agentlog.Turn
}

// Transcripts answers with the transcript of one session the tab lists.
// Declared here beside its consumer; how a launch is joined to a session file,
// and how weak that join is, are the agent context's and the composition
// root's.
//
// The two methods are two kinds of answer. Transcript is an INFERENCE over a
// recorded launch, which carries no session id. Session is a READING: a board
// session carries the id the registry holds, and the vendor names the file
// after it, so the answer is that file or nothing.
type Transcripts interface {
	Transcript(ctx context.Context, launch Launch) (Transcript, error)
	Session(ctx context.Context, dir, id string) (Transcript, error)
}

// WithTranscripts is what makes the pane more than a column saying nothing was
// wired. A board built without one still has the screen and still lists every
// session; it says the preview is not wired rather than drawing an empty pane,
// which would read as a session that said nothing.
func WithTranscripts(transcripts Transcripts) Option {
	return func(m *Model) { m.transcripts = transcripts }
}

// sessionEntry is one row of the sessions tab's list: a board session —
// measured running, or unmeasured — or a launch the run log recorded. Exactly
// one of session and launch is meaningful, and session says which.
type sessionEntry struct {
	session *runningAgent
	launch  Launch
}

// key names the entry across reads, so a pane answer arriving after the list
// moved under it is matched to the row it was asked for and not to an index.
func (e sessionEntry) key() string {
	if e.session != nil {
		return "session " + string(e.session.kind) + " " + e.session.id
	}
	return "launch " + e.launch.RepoPath + " " + e.launch.FinishedAt.Format(time.RFC3339Nano) + " " + e.launch.Summary
}

// sessionEntries is the list, in the order it is drawn: the sessions measured
// running, those nothing could measure, then the launches that ended, newest
// first as the run log hands them over.
//
// The filter line narrows it (filter.go), so every key and click here answers
// about the rows it leaves.
func (m *Model) sessionEntries() []sessionEntry {
	entries := m.allSessionEntries()
	line := m.runFilter.input.Value()
	if line == "" {
		return entries
	}
	f := parseRunFilter(line, m.now())
	kept := entries[:0]
	for _, e := range entries {
		if f.keeps(e, m.entryRepo(e)) {
			kept = append(kept, e)
		}
	}
	return kept
}

// selectedKey is the key of the row under the cursor, or empty where there is
// none — a value no entry's key can be.
func (m *Model) selectedKey() string {
	entries := m.sessionEntries()
	if m.runsCursor < 0 || m.runsCursor >= len(entries) {
		return ""
	}
	return entries[m.runsCursor].key()
}

// transcriptMsg carries one pane read. It names the entry it was asked for,
// because a cursor that moved while the file was being read must not be shown
// the answer to the question it has stopped asking — though the board still
// holds it, for when the cursor comes back.
//
// It carries the transcript already drawn at the pane's width, because drawing
// forty turns as chat costs hundreds of milliseconds, and spent on the event
// loop that is a tab nobody can scroll, switch away from or quit.
type transcriptMsg struct {
	forEntry string
	value    Transcript
	err      error
	width    int
	lines    []string
	// lastWrite is the board's last write for a session as it stood when the
	// read was asked, so a write during the read is still a change.
	lastWrite time.Time
}

// paneLines is the selected transcript drawn at one width: drawn once per
// session and width, and windowed by the viewport, never redrawn per frame.
type paneLines struct {
	forEntry string
	width    int
	lines    []string
}

// transcriptSettle is how long the selection rests before its transcript is
// asked for. On a remote worker every read is a request, and a row scrolled
// past is a request nobody reads the answer to.
const transcriptSettle = 150 * time.Millisecond

// transcriptMaxAge is how long a board session's held transcript is drawn
// without being asked for again while the board reports no write. The board's
// last write is a measurement that can lag the file, so it is not the only
// word on whether a session moved.
const transcriptMaxAge = 15 * time.Second

// heldTranscript is one session's transcript as the board last read it, kept
// for the life of the board so a session returned to is drawn at once. It is
// the pane's memory, not custody: nothing is written anywhere.
type heldTranscript struct {
	value     Transcript
	lastWrite time.Time
	readAt    time.Time
	pane      paneLines
}

// transcriptSettledMsg is a selection that rested: seq names the move it
// followed, and a later move makes it nobody's.
type transcriptSettledMsg struct{ seq int }

// fresh reports whether what is held for entry still answers for it. An ended
// launch's transcript does not move; a board session's is asked for again once
// the board saw it write since, or once held long enough to doubt.
func (m *Model) fresh(entry sessionEntry, held heldTranscript) bool {
	if entry.session == nil {
		return true
	}
	return held.lastWrite.Equal(entry.session.lastWrite) && m.now().Sub(held.readAt) < transcriptMaxAge
}

// readTranscript puts the selected entry's held transcript in the pane, and
// asks for it where nothing is held or what is held has gone stale — unless
// the selection is still moving or a read for it is already in flight. The
// pane keeps drawing what it holds until the answer arrives.
func (m *Model) readTranscript() tea.Cmd {
	entries := m.sessionEntries()
	if m.transcripts == nil || m.runsCursor < 0 || m.runsCursor >= len(entries) {
		return nil
	}
	entry := entries[m.runsCursor]
	key := entry.key()
	held, ok := m.held[key]
	if ok {
		m.transcriptFor, m.transcript, m.transcriptErr = key, held.value, nil
		m.paneCache = held.pane
	}
	if m.restless || m.reading[key] || ok && m.fresh(entry, held) {
		return nil
	}
	return m.fetchTranscript(entry)
}

// fetchTranscript reads entry off the renderer's goroutine: a board session
// by its own id, a recorded launch by the run-window join.
func (m *Model) fetchTranscript(entry sessionEntry) tea.Cmd {
	key, transcripts, parts, width, now := entry.key(), m.transcripts, m.parts, m.transcriptWidth(), m.now()
	var lastWrite time.Time
	if entry.session != nil {
		lastWrite = entry.session.lastWrite
	}
	m.reading[key] = true
	return func() tea.Msg {
		var value Transcript
		var err error
		if entry.session != nil {
			value, err = transcripts.Session(context.Background(), entry.session.dir, entry.session.id)
		} else {
			value, err = transcripts.Transcript(context.Background(), entry.launch)
		}
		msg := transcriptMsg{forEntry: key, value: value, err: err, width: width, lastWrite: lastWrite}
		if err == nil {
			msg.lines = transcriptLines(parts, value.Turns, width, now)
		}
		return msg
	}
}

// heldTranscriptRead keeps a read's answer, whichever row is selected now.
func (m *Model) heldTranscriptRead(msg transcriptMsg) {
	delete(m.reading, msg.forEntry)
	if msg.err == nil {
		m.held[msg.forEntry] = heldTranscript{
			value: msg.value, lastWrite: msg.lastWrite, readAt: m.now(),
			pane: paneLines{forEntry: msg.forEntry, width: msg.width, lines: msg.lines},
		}
	}
}

// paneFocused reports whether the transcript pane holds focus. A terminal too
// narrow for the pane has none to focus, whatever was focused before it shrank.
func (m *Model) paneFocused() bool { return m.runsFocus && m.previewing() }

// handleSessionsKey is the sessions tab's own keymap.
//
// Separate from the board's because every acting key the board has — w, x, v,
// enter — acts on a repository row, and this tab's rows are sessions. Up and
// down move whichever pane has focus: the selection in the list, or the
// transcript in the pane. The wheel needs no focus: it scrolls the pane under
// the pointer (handleWheel). Right focuses the pane and left gives the list back,
// as cappy-corpus's browsers do, and a click focuses the side it lands on. Focused,
// the transcript scrolls bounded at its ends while the selection stays; left or
// esc gives the list back, and the footer names the way back. enter puts the
// selected session's transcript path on the clipboard and shift+enter its
// transcript as publish's session note (transcriptNote), both through bubbletea's OSC 52
// rather than a pbcopy, and the board stays up. The heading's open badge brings
// a board session forward through the focus port (session_open.go); a recorded
// launch carries no session id, so it has nothing to open. Nothing here removes
// or launches anything, so the two-keystroke confirmation the board owes has
// nothing to guard.
func (m *Model) handleSessionsKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "q":
		return m, tea.Quit
	case "?":
		m.helping = !m.helping
	case "esc":
		// One thing at a time: the help, the pane's focus, then the filter.
		switch {
		case m.helping:
			m.helping = false
		case m.runsFocus:
			m.runsFocus = false
		case m.runFilter.input.Value() != "":
			return m, m.clearRunFilter()
		}
	case "/":
		m.runsFocus = false
		m.openRunFilter()
	case "r":
		// A refresh asks again for the selection whatever is held for it.
		delete(m.held, m.selectedKey())
		return m, tea.Batch(m.collect(), m.refreshWave(), m.readTranscript())
	case "right":
		m.runsFocus = m.previewing()
	case "left":
		m.runsFocus = false
	case "down":
		if m.paneFocused() {
			m.scrollPane(1)
			return m, nil
		}
		return m, m.moveRuns(1)
	case "up":
		if m.paneFocused() {
			m.scrollPane(-1)
			return m, nil
		}
		return m, m.moveRuns(-1)
	case "g", "home":
		if m.paneFocused() {
			m.previewOffset = 0
			return m, nil
		}
		return m, m.moveRunsTo(0)
	case "end":
		if m.paneFocused() {
			m.scrollPane(m.paneLineCount())
			return m, nil
		}
		return m, m.moveRunsTo(len(m.sessionEntries()) - 1)
	case "pgdown":
		m.scrollPane(m.runsHeight() / 2)
	case "pgup":
		m.scrollPane(-m.runsHeight() / 2)
	case "enter":
		return m, m.copyTranscript(func(t Transcript) (string, string) { return t.Path, "copied " + t.Path })
	case "shift+enter":
		entries := m.sessionEntries()
		if m.runsCursor < 0 || m.runsCursor >= len(entries) {
			return m, nil
		}
		entry := entries[m.runsCursor]
		return m, m.copyTranscript(func(t Transcript) (string, string) {
			return transcriptNote(entry, t), "copied the transcript as markdown"
		})
	}
	return m, nil
}

// scrollPane moves the transcript by delta lines, bounded at both ends.
func (m *Model) scrollPane(delta int) {
	m.previewOffset = max(0, min(m.previewOffset+delta, m.paneLineCount()-m.runsHeight()))
}

// paneLineCount is how many lines the pane holds before it is windowed, at
// the width the viewport leaves its words beside the scrollbar.
func (m *Model) paneLineCount() int { return len(m.runsPaneContent(m.transcriptWidth())) }

// transcriptWidth is the width the transcript is drawn at.
func (m *Model) transcriptWidth() int { return max(0, m.paneWidth()-2) }

// paneWidth is what the pane gets beside the list and its separator.
func (m *Model) paneWidth() int { return m.width - m.runsListWidth() - 3 }

// copyTranscript puts what of the selected transcript as answers on the
// clipboard, and says so. A session with no transcript read copies nothing and
// says that instead, rather than overwrite the clipboard with nothing.
func (m *Model) copyTranscript(what func(Transcript) (text, said string)) tea.Cmd {
	if k := m.selectedKey(); k == "" || m.transcriptFor != k || m.transcript.Path == "" {
		m.notice = "no transcript to copy"
		return nil
	}
	text, said := what(m.transcript)
	m.notice = said
	return tea.SetClipboard(text)
}

// clickSession is a click on the sessions tab's content below its heading: on
// the list it selects the row under it and gives the list focus, on the pane
// it gives the pane focus.
func (m *Model) clickSession(x, y int) tea.Cmd {
	box := m.geometry().content
	if m.previewing() && x > box.Min.X+m.runsListWidth() {
		m.runsFocus = true
		return nil
	}
	m.runsFocus = false
	row := y - box.Min.Y - 1 - m.runFilterHeight()
	if row < 0 || row >= m.runsHeight() {
		return nil
	}
	// theme's list pages around the cursor, one row per entry.
	index := m.runsCursor - m.runsCursor%m.runsHeight() + row
	if index >= len(m.sessionEntries()) {
		return nil
	}
	return m.moveRunsTo(index)
}

// moveRuns steps the selection and asks for the newly selected transcript once
// it settles. The pane is read per selection rather than per screen because a
// screenful of transcripts is a screenful of files opened for one the operator
// is reading, and per settled selection because so is a scroll past them.
func (m *Model) moveRuns(delta int) tea.Cmd {
	return m.moveRunsTo(m.runsCursor + delta)
}

func (m *Model) moveRunsTo(index int) tea.Cmd {
	count := len(m.sessionEntries())
	if count == 0 {
		return nil
	}
	next := max(0, min(index, count-1))
	if next == m.runsCursor {
		return nil
	}
	m.runsCursor = next
	m.previewOffset = 0
	m.clampRuns()
	m.settling++
	m.restless = true
	m.readTranscript()
	seq := m.settling
	return tick(transcriptSettle, func(time.Time) tea.Msg { return transcriptSettledMsg{seq: seq} })
}

// settleTranscript asks for the selection's transcript once the move msg
// followed is the last one.
func (m *Model) settleTranscript(msg transcriptSettledMsg) tea.Cmd {
	if msg.seq != m.settling {
		return nil
	}
	m.restless = false
	if m.screen != screenSessions {
		return nil
	}
	return m.readTranscript()
}

// clampRuns keeps the cursor on the list; theme's list pages around it.
func (m *Model) clampRuns() {
	m.runsCursor = max(0, min(m.runsCursor, len(m.sessionEntries())-1))
}

// resyncTranscript re-reads the pane where the row under the cursor is not the
// one it is showing — the board's sessions moved under it, say — or where the
// board says the session it is showing wrote since it was read.
func (m *Model) resyncTranscript() tea.Cmd {
	m.clampRuns()
	return m.readTranscript()
}

// runsHeight is how many rows the list has: what the tab has left under the
// list's own heading line and the filter line with its menu.
func (m *Model) runsHeight() int { return max(1, m.waveHeight()-1-m.runFilterHeight()) }

// previewing reports whether this terminal has room for the right-hand pane.
func (m *Model) previewing() bool { return m.width >= runsPreviewFloor }

// runsListWidth is the list's width: the whole terminal where there is no
// pane, and a bounded third of it where there is.
func (m *Model) runsListWidth() int {
	if !m.previewing() {
		return m.width
	}
	return min(max(m.width/3, runsListFloor), runsListCap)
}

// runsHeading is the list's heading: how many sessions are measured running —
// an unmeasured one said apart and never counted, as chat's /tasks does — how
// many launches the log holds, the open badge where the selected session has
// an id, and which file the pane is showing.
func (m *Model) runsHeading() string {
	line, _, _ := m.runsHeadingLayout()
	return line + "\n"
}

// runsHeadingParts is the heading's counts and, where the run log read, the
// transcript label for its right-hand end.
func (m *Model) runsHeadingParts() (string, string) {
	running, unknown := 0, 0
	for _, s := range m.sessions() {
		if s.live == domain.LivenessRunning {
			running++
		} else {
			unknown++
		}
	}
	left := m.parts.Heading(fmt.Sprintf("  running now (%d)", running))
	meta := ""
	if unknown > 0 {
		meta += fmt.Sprintf(" · %d unmeasured, not counted", unknown)
	}
	switch {
	case m.launchSource == nil:
		return left + m.parts.Muted(meta+" · the run log is not wired to this board"), ""
	case m.waveErr != nil:
		return left + m.parts.Muted(meta+" · ") + m.parts.Tone(theme.StatusNegative, "cappy-worker: "+m.waveErr.Error()), ""
	}
	left += m.parts.Muted(meta + fmt.Sprintf(" · %d agent run(s)", len(m.launches)))
	if m.runFilter.input.Value() != "" {
		left += m.parts.Muted(fmt.Sprintf(" · %d shown", len(m.sessionEntries())))
	}
	return left, m.parts.Muted(m.transcriptLabel())
}

// transcriptLabel says what the pane is showing, which is also what c would
// copy. A transcript nothing found and a preview nothing wired are different
// answers and are said differently.
func (m *Model) transcriptLabel() string {
	key := m.selectedKey()
	switch {
	case m.transcripts == nil:
		return "no transcript reader"
	case key == "":
		return ""
	case m.transcriptFor != key:
		return "reading…"
	case m.transcriptErr != nil:
		return "transcript unreadable"
	case m.transcript.Path == "":
		return "no transcript found"
	default:
		return m.transcript.Path
	}
}

// sessionsBody draws the list with its heading, and the pane beside the list
// where the terminal is wide enough for both.
func (m *Model) sessionsBody() string {
	head := m.runsHeading()
	if lines := m.runFilterLines(m.width); len(lines) > 0 {
		head += strings.Join(lines, "\n") + "\n"
	}
	return head + m.runsBody()
}

// runsBody draws the list, and the pane beside it where the terminal is wide
// enough for both. Focus is drawn on theme's divider: heavy while the pane
// holds it, a hairline while the list does.
func (m *Model) runsBody() string {
	height := m.runsHeight()
	list := m.runsListLines(m.runsListWidth(), height)

	if !m.previewing() {
		return strings.Join(list, "\n") + "\n"
	}

	pane := m.runsPaneLines(m.paneWidth(), height)
	separator := m.parts.Divider(m.paneFocused()).View

	lines := make([]string, height)
	for i := range lines {
		lines[i] = theme.Pad(list[i], m.runsListWidth()) + " " + separator + " " + pane[i]
	}
	return strings.Join(lines, "\n") + "\n"
}

// runsListLines is the entries in theme's list, paged to height, the
// selected row under the one selection bar while the list holds focus.
func (m *Model) runsListLines(width, height int) []string {
	entries := m.sessionEntries()
	if len(entries) == 0 {
		return padLines([]string{m.parts.Muted("  " + theme.Truncate(runsEmptyNote(m.launchSource != nil), width-2))}, height)
	}
	d := sessionDelegate{m: m, repos: make([]*domain.Repo, len(entries))}
	items := make([]list.Item, len(entries))
	for i, entry := range entries {
		if entry.session != nil {
			d.repos[i] = entry.session.repo
		} else {
			d.repos[i] = m.launchRepo(entry.launch)
		}
		items[i] = entry
	}
	d.cols = m.columnsFor(width, d.repos)
	l := m.parts.List(items, width, height)
	l.SetShowPagination(false)
	l.SetDelegate(d)
	l.Select(m.runsCursor)
	return padLines(strings.Split(l.View(), "\n"), height)
}

// FilterValue is nothing: the list's own filter is off.
func (sessionEntry) FilterValue() string { return "" }

// sessionDelegate draws an entry in the repos tab's row shape.
type sessionDelegate struct {
	m     *Model
	repos []*domain.Repo
	cols  columns
}

func (sessionDelegate) Height() int                         { return 1 }
func (sessionDelegate) Spacing() int                        { return 0 }
func (sessionDelegate) Update(tea.Msg, *list.Model) tea.Cmd { return nil }

func (d sessionDelegate) Render(w io.Writer, l list.Model, index int, item list.Item) {
	m, entry, width := d.m, item.(sessionEntry), l.Width()
	var line string
	if entry.session != nil {
		line = m.runningLine(*entry.session, d.cols)
	} else {
		line = m.runsLine(entry.launch, d.repos[index], d.cols)
	}
	if index == l.Index() && !m.paneFocused() {
		line = m.parts.TableStyles().Selected.Render(theme.Pad(line, width))
	}
	_, _ = io.WriteString(w, line)
}

// padLines is lines cut or filled to height.
func padLines(lines []string, height int) []string {
	for len(lines) < height {
		lines = append(lines, "")
	}
	return lines[:height]
}

func runsEmptyNote(wired bool) string {
	if !wired {
		return "no session is running and the run log is not wired"
	}
	return "no session is running and no launch is recorded"
}

// runsLine draws one launch in the repos tab's row shape: runlog's ok or failed,
// the repository it ran in, its branch followed by how long it ran, which of
// the work loop's passes it was where the log can say, what it was and what
// it opened, and when it ended as the age.
//
// A row with no pass name is NOT a row that was not the work loop's. A pass
// names its agent definition in the launch's About and reaches the log through
// the invocation summary; a wave's lanes deliberately carry nothing there — a
// launch carries no lane, as AGENTS.md records at the wave screen, so its row
// draws the invocation and claims no origin.
func (m *Model) runsLine(launch Launch, repo *domain.Repo, cols columns) string {
	word, style := runlogapp.OutcomeWord(launch.Failed), m.parts.FaintStyle()
	if launch.Failed {
		style = m.parts.ToneStyle(theme.StatusNegative).Bold(true)
	}

	ran := "-"
	if d := launch.Ran(); d > 0 {
		ran = domain.ShortDuration(d)
	}
	extra := ran + " · "
	// Before what the launch was, so a narrow row keeps it: an account left
	// seatless or spend-capped stays so until somebody acts.
	if launch.Skipped != "" {
		extra += "skipped " + launch.Skipped + " · "
	}
	if launch.LoopPass != "" {
		extra += launch.LoopPass + " · "
	}
	extra += launchWhat(launch.Summary)
	if launch.PullRequest != "" {
		extra += " → " + prLabel(launch.PullRequest)
	}

	return m.gridLine(m.gridCells(gridRow{
		word: word, badgeStyle: style,
		repo:   repo,
		branch: branchName(launch.Branch), branchStyle: m.parts.InkStyle(),
		extra: extra, age: launch.FinishedAt,
	}, cols))
}

// launchRepo is the board's repository a launch ran in: the one whose own tree
// or one of whose worktrees is the launch's working directory, so the row is
// named, branded and linked exactly as the repos tab names it. A tree the
// board does not hold — pruned since, or outside the workspace — is named by
// its directory and linked to it, and a launch with no tree at all is a dash.
func (m *Model) launchRepo(launch Launch) *domain.Repo {
	if launch.RepoPath == "" {
		return &domain.Repo{Name: "-"}
	}
	for i := range m.board.Repos {
		repo := &m.board.Repos[i]
		if repo.Path == launch.RepoPath {
			return repo
		}
		for _, branch := range repo.Branches {
			if branch.Worktree != nil && branch.Worktree.Path == launch.RepoPath {
				return repo
			}
		}
	}
	return &domain.Repo{Name: filepath.Base(launch.RepoPath), Path: launch.RepoPath}
}

// runsPaneLines is the selected entry's transcript in theme's viewport,
// scrolled to previewOffset, its scrollbar saying how far down it is.
func (m *Model) runsPaneLines(width, height int) []string {
	return padLines(strings.Split(m.parts.ScrollWindow(m.runsPaneContent(max(0, width-2)), width, height, m.previewOffset), "\n"), height)
}

// runsPaneContent is the pane's lines before windowing.
//
// Every absence says which one it is. A pane that went blank for a transcript
// that could not be read, one nobody wired a reader for, and one the vendor
// has pruned would be three different facts drawn as the same nothing, and the
// first of them is a bug.
func (m *Model) runsPaneContent(width int) []string {
	lines := m.runsPaneBody(width)
	// A skip the row cut short is said whole above the transcript.
	if e := m.sessionEntries(); m.runsCursor >= 0 && m.runsCursor < len(e) && e[m.runsCursor].session == nil && e[m.runsCursor].launch.Skipped != "" {
		lines = append([]string{m.parts.Tone(theme.StatusWarning, "skipped "+e[m.runsCursor].launch.Skipped)}, lines...)
	}
	return lines
}

func (m *Model) runsPaneBody(width int) []string {
	entries := m.sessionEntries()
	key := m.selectedKey()
	switch {
	case key == "":
		return nil
	case m.transcripts == nil:
		return []string{m.parts.Muted("no transcript reader is wired to this board")}
	case m.transcriptFor != key:
		return []string{m.parts.Muted("reading the transcript…")}
	case m.transcriptErr != nil:
		return []string{m.parts.Tone(theme.StatusNegative, theme.Truncate("cappy-worker: "+m.transcriptErr.Error(), width))}
	case m.transcript.Path == "" && entries[m.runsCursor].session != nil:
		return []string{m.parts.Muted("no transcript is filed under this session's id")}
	case m.transcript.Path == "":
		return []string{
			m.parts.Muted("no session transcript was found for this launch"),
			m.parts.Muted("a run records no transcript; this is matched by"),
			m.parts.Muted("working directory and window, and may find none"),
		}
	}
	if c := m.paneCache; c.forEntry != key || c.width != width {
		// A resize, or a restyle: drawn again once, here, at the new width.
		m.paneCache = paneLines{forEntry: key, width: width, lines: transcriptLines(m.parts, m.transcript.Turns, width, m.now())}
	}
	return m.paneCache.lines
}

// transcriptLines draws the turns as theme's chat, folded to the pane's width:
// each turn's prose a bubble, its markdown drawn, under a header naming the
// speaker and, where the turn carries one, its day and time — the user's on
// the right, every other role's on the left under its own name. The "› name"
// lines a turn's Brief writes for tool calls collapse, however many
// turns they span, into one step counting each name; a "✕ name" it writes for
// a failed result stays a step of its own beneath. A call is otherwise
// recorded without its outcome, so the summary is drawn called, not done.
func transcriptLines(parts theme.Components, turns []agentlog.Turn, width int, now time.Time) []string {
	var lines []string
	for _, s := range transcriptSteps(turns) {
		var b []string
		if s.role == "" {
			if len(s.calls) > 0 {
				b = parts.ToolStep(theme.ToolStep{Verb: toolSummary(s.calls), State: theme.StepCalled}, 0, width)
			}
			for _, name := range s.failed {
				b = append(b, parts.ToolStep(theme.ToolStep{Verb: name, Target: "failed", State: theme.StepFailed}, 0, width)...)
			}
		} else {
			from := theme.FromAssistant
			if s.role == "user" {
				from = theme.FromUser
			}
			b = parts.Bubble(theme.Message{From: from, Name: s.role, At: theme.DayTime(s.at, now), Text: s.text, Markdown: true}, width)
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, b...)
	}
	return lines
}

// step is one thing the transcript shows: a turn's prose, or — role empty — a
// run of tool calls and the failed results among them.
type step struct {
	role, text    string
	at            time.Time
	calls, failed []string
}

// transcriptSteps is the turns as the pane and the markdown both show them:
// the "› name" lines a turn's Brief writes for tool calls collected,
// however many turns they span, into one step before the next prose, a
// "✕ name" it writes for a failed result into the same step.
func transcriptSteps(turns []agentlog.Turn) []step {
	var steps []step
	var tools step
	for _, turn := range turns {
		var prose []string
		flush := func() {
			text := strings.TrimSpace(strings.Join(prose, "\n"))
			prose = nil
			if text == "" {
				return
			}
			if len(tools.calls)+len(tools.failed) > 0 {
				steps, tools = append(steps, tools), step{}
			}
			steps = append(steps, step{role: string(turn.Role), text: text, at: turn.Timestamp})
		}
		for _, raw := range strings.Split(turn.Brief(), "\n") {
			raw = strings.TrimRight(raw, " \t")
			if name, ok := strings.CutPrefix(raw, "› "); ok {
				flush()
				tools.calls = append(tools.calls, name)
				continue
			}
			if name, ok := strings.CutPrefix(raw, "✕ "); ok {
				flush()
				tools.failed = append(tools.failed, name)
				continue
			}
			prose = append(prose, raw)
		}
		flush()
	}
	if len(tools.calls)+len(tools.failed) > 0 {
		steps = append(steps, tools)
	}
	return steps
}

// transcriptNote is the selected session's transcript as publish's session
// note: the bytes chat's transcript.md draws of it.
func transcriptNote(entry sessionEntry, t Transcript) string {
	var session publish.Session
	if entry.session != nil {
		agent := entry.session.agent
		session = publish.Session{Identity: agent.Identity, Repository: agent.Path, Branch: entry.session.branch}
	} else {
		session = LaunchSession(entry.launch)
	}
	session.Turns = t.Turns
	return publish.RenderSession(session)
}

// LaunchSession is what a recorded launch states of its session, for its
// note: identity, where it ran, its window, the run log's outcome and its
// owner. A launch the run log never recorded states no outcome.
func LaunchSession(launch Launch) publish.Session {
	session := publish.Session{
		Identity:   launch.Session,
		Repository: launch.RepoPath,
		Branch:     launch.Branch,
		StartedAt:  launch.StartedAt,
		EndedAt:    launch.FinishedAt,
		Owner:      launch.Owner,
	}
	if !launch.StartedAt.IsZero() || !launch.FinishedAt.IsZero() {
		session.Outcome = runlogapp.OutcomeWord(launch.Failed)
	}
	return session
}

// toolSummary is a run of calls as one line: each name once, in the order it
// was first called, counted where it was called more than once.
func toolSummary(calls []string) string {
	count := map[string]int{}
	var names []string
	for _, name := range calls {
		if count[name] == 0 {
			names = append(names, name)
		}
		count[name]++
	}
	for i, name := range names {
		if n := count[name]; n > 1 {
			names[i] += " ×" + strconv.Itoa(n)
		}
	}
	return strings.Join(names, ", ")
}
