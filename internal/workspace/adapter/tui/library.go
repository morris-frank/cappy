package tui

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// The task-library screen: `cappy launch`'s tasks tab. It lists every task somebody wrote down and says where each one
// stands — saved and not claimed, claimed and still running, or done.
//
// Running and done are the queue's answer and never this screen's. A claim is
// a file in the queue's started/ directory, and nothing about that file changes
// when its agent exits, so a screen that read the directory alone would draw a
// task claimed last month and finished the same day as running forever. The
// composition root asks the queue's own reconciliation against the run log and
// hands this package the verdict.
//
// The list is a column from the slot's left edge, grouped by that
// verdict — running, saved, unknown, done — each group under one faint
// heading with its count and a blank line before it, as the repos tab's
// groups are. Within a group a task keeps the library's order, the find field
// narrows within groups and an emptied group loses its heading, and a heading
// is never selected: the selection, j and k, and the preview all step over it.
//
// The list has two sections, open and done, and the selection is in one of
// them: up, down and the wheel stay inside it, and f — or a click on the
// other section's line at the column's foot — is the one way across, so a
// scroll through what is open never runs on into everything ever finished.
//
// Above the list, fixed while it scrolls, under an "asking" heading, are the
// open questions agents ended on, which questions.go draws and answers: enter
// on one answers it and x dismisses it, and neither reaches a task. They are
// the open section's first rows. Right of the list, in a narrower column, are
// the selected task's words as markdown and under them the open tasks'
// summary the watch last composed, scrolled by pgdn, pgup and the wheel: a
// model's words, so drawn as inferred with its age, "?" where the worker could
// not read it, and nothing where none was composed. Where the terminal has no
// room for the column the words are the details pane's. Neither is selected.
// The selected task or question is the details pane under the list, which
// carries s and d as buttons.
//
// A state nobody could read is UNKNOWN, and it is drawn as such rather than as
// "saved": a queue whose run log would not open has not said that nothing was
// claimed, and a row that claimed so would be the board's oldest defect — a
// source that was not consulted reported as one that found nothing.
//
// The screen saves and claims nothing, starts one thing — s starts the
// selected saved task on the worker after y, outside the loop, as chat's
// /tasks pick does — and removes one thing: d forgets
// the selected task after y, and only one the agent context says nothing ever
// acted on — any other is refused before anything is asked. Its n — or a
// click on the new-task button in the controls row under the tab bar — opens
// the one form that writes a task down, which lives in task.go: the library is
// where a task is written down, so it is where writing one starts. Its i
// installs the loop's schedule after a question, which lives in loop.go.

// TaskState is where one saved task stands. The zero value is unknown, so a
// row nobody decided says exactly that.
type TaskState int

const (
	TaskStateUnknown TaskState = iota
	TaskSaved
	TaskRunning
	TaskDone
)

func (s TaskState) String() string {
	switch s {
	case TaskSaved:
		return "saved"
	case TaskRunning:
		return "running"
	case TaskDone:
		return "done"
	default:
		return "unknown"
	}
}

// TaskCounts is the library by state: the one bucketing of it, which the
// tasks tab and the cockpit both draw, so neither counts a bucket the other
// does not.
type TaskCounts struct {
	Saved, Running, Done, Unknown int
}

// Counts buckets every task by its state, unknown included.
func (l TaskList) Counts() TaskCounts {
	var c TaskCounts
	for _, task := range l.Tasks {
		switch task.State {
		case TaskSaved:
			c.Saved++
		case TaskRunning:
			c.Running++
		case TaskDone:
			c.Done++
		default:
			c.Unknown++
		}
	}
	return c
}

// LibraryTask is one saved task as this screen draws it. This package's own
// value, for the reason Launch is: a driving adapter declares the shape it
// needs and the composition root converts.
type LibraryTask struct {
	ID      string
	Title   string
	Created time.Time
	State   TaskState
	// PullRequest is the pull request the library records as having finished
	// the task — `cappy-worker backlog finish`'s mark — and empty where it records
	// none. A task carrying one is done whatever the queue said.
	PullRequest string
	// Origin is where the task was written down, as agentrun's TaskOrigin
	// spells it; empty is a task saved before origins were recorded, drawn
	// as unknown.
	Origin string
	// Prompt is the words a launch of the task would be handed, drawn in the
	// quickview; empty is drawn as no prompt rather than blank.
	Prompt string
}

// TaskList is one read of the library. StateErr is why no task's state could
// be decided — every task is then TaskStateUnknown — and nil when they were.
// It travels beside the tasks rather than as the read's error, because a
// library that listed is still worth drawing when the queue would not answer.
type TaskList struct {
	Tasks    []LibraryTask
	StateErr error
}

// TaskStates reads the library and each task's state. Declared here beside its
// consumer; which library, which queue and which run log are the composition
// root's.
type TaskStates interface {
	TaskStates(ctx context.Context) (TaskList, error)
}

// WithTaskStates is what makes the screen more than a line saying nothing was
// wired. A board built without one still has the screen.
func WithTaskStates(states TaskStates) Option {
	return func(m *Model) { m.taskStates = states }
}

// OpenSummary is the open half of the task digest the watch last composed:
// agentrun's DigestRecord's Open, and its ComposedAt, whose zero is none
// composed. This package's own value, for the reason LibraryTask is.
type OpenSummary struct {
	Text       string
	Tasks      int
	ComposedAt time.Time
}

// OpenSummaries reads the open tasks' summary. An error is a record the
// worker could not read; none composed is the zero summary and no error.
type OpenSummaries interface {
	OpenSummary(ctx context.Context) (OpenSummary, error)
}

// WithOpenSummary wires the summary. A board built without one draws none.
func WithOpenSummary(source OpenSummaries) Option {
	return func(m *Model) { m.summarySource = source }
}

type openSummaryMsg struct {
	summary OpenSummary
	err     error
}

func (m *Model) refreshOpenSummary() tea.Cmd {
	source := m.summarySource
	if source == nil {
		return nil
	}
	return func() tea.Msg {
		summary, err := source.OpenSummary(context.Background())
		return openSummaryMsg{summary: summary, err: err}
	}
}

// summaryShown says there is a summary to draw: one composed, or one the
// worker could not read.
func (m *Model) summaryShown() bool {
	return m.summarySource != nil && (m.summaryErr != nil || !m.openSummary.ComposedAt.IsZero())
}

// summaryLines is the summary in height rows of width cells: a heading
// saying it is inferred and how old it is, then its words as markdown from
// summaryOffset, what is cut above or below counted, or the heading alone
// with "?" when it could not be read.
func (m *Model) summaryLines(width, height int) []string {
	if m.summaryErr != nil {
		return []string{m.parts.Faint("open summary · ") + m.unreadMark()}
	}
	text := strings.TrimSpace(m.openSummary.Text)
	if text == "" {
		text = "nothing is open"
	}
	if m.summaryDrawnFor != text || m.summaryDrawnWidth != width {
		m.summaryDrawn, m.summaryDrawnFor, m.summaryDrawnWidth = m.parts.Markdown(text, width), text, width
	}
	room := max(0, height-2)
	m.summaryEnd = max(0, len(m.summaryDrawn)-room)
	offset := min(m.summaryOffset, m.summaryEnd)
	body := m.summaryDrawn[offset:]
	if offset > 0 && room > 1 {
		body = append([]string{m.parts.Overflow(offset+1, "lines above").View}, m.summaryDrawn[offset+1:]...)
	}
	if len(body) > room {
		body = append(body[:max(0, room-1):max(0, room-1)], m.parts.Overflow(len(body)-room+1, "lines").View)
	}
	lines := append([]string{m.parts.Faint(theme.Truncate("open summary · inferred · "+m.agoText(m.openSummary.ComposedAt), width)), ""}, body...)
	for i := range lines {
		lines[i] = theme.Truncate(lines[i], width)
	}
	return lines
}

// scrollSummary moves the summary by delta lines, from no further down than
// its last drawing could show.
func (m *Model) scrollSummary(delta int) {
	m.summaryOffset = max(0, min(m.summaryOffset, m.summaryEnd)+delta)
}

// libraryMsg carries one read.
type libraryMsg struct {
	list TaskList
	err  error
}

// refreshLibrary reads the library off the renderer's goroutine.
func (m *Model) refreshLibrary() tea.Cmd {
	states := m.taskStates
	if states == nil {
		return nil
	}
	return func() tea.Msg {
		list, err := states.TaskStates(context.Background())
		return libraryMsg{list: list, err: err}
	}
}

// handleLibraryKey is the screen's own keymap while the list has focus.
// Separate from the board's for the reason the wave's is: every acting key the
// board has acts on a selected repository row, and this screen has none. Up
// and down choose the task the pane previews; / gives focus to the find
// field, as does up from the first row.
func (m *Model) handleLibraryKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "q":
		return m, tea.Quit
	case "?":
		m.helping = !m.helping
	case "esc":
		m.helping = false
	case "r":
		return m, m.refreshTasksTab()
	case "s":
		m.askToStart()
	case "c":
		m.openScheduleView()
	case "d":
		m.askToDelete()
	case "enter":
		m.openAnswerForm()
	case "x":
		m.askToDismiss()
	case "f":
		m.toggleSection()
	case "/":
		m.focusTaskFind()
	case "pgdown":
		m.scrollSummary(max(1, m.libraryHeight()/2))
	case "pgup":
		m.scrollSummary(-max(1, m.libraryHeight()/2))
	case "down":
		m.scrollLibrary(1)
	case "up":
		rows := m.shownRows()
		if atFirstTask(rows, m.libraryIndex(rows)) {
			m.focusTaskFind()
			return m, nil
		}
		m.scrollRows(rows, -1)
	}
	return m, nil
}

// toggleSection is f: the selection to the other section's first row.
func (m *Model) toggleSection() {
	m.doneSection = !m.doneSection
	m.libraryCursor, m.libraryTop = 0, 0
}

// focusTaskFind hands the keys from the list to the find field.
func (m *Model) focusTaskFind() {
	m.taskListFocus = false
	m.taskFind.Focus()
}

// handleTaskFindKey is the keymap while the find field has focus, which /
// gives it: every printable key is theme's text input's, so n, s, i,
// q and the digits type rather than act or jump. tab and shift+tab never
// reach here — the field asks nothing, so trapping
// them would strand the operator on the tab — and the controls row's buttons
// stay clickable. ? still opens the help, which is where this rule is said. Down
// moves focus to the first row.
func (m *Model) handleTaskFindKey(msg tea.KeyPressMsg, key string) (tea.Model, tea.Cmd) {
	if m.helping {
		if key == "?" || key == "esc" {
			m.helping = false
		}
		return m, nil
	}
	switch key {
	case "?":
		m.helping = true
	case "down", "enter":
		m.taskListFocus = true
		m.taskFind.Blur()
		m.libraryCursor = 0
	case "esc":
		m.taskFind.SetValue("")
		m.libraryCursor = 0
	default:
		// The cursor's blink is dropped: theme's cursor is steady.
		before := m.taskFind.Value()
		m.taskFind, _ = m.taskFind.Update(msg)
		if m.taskFind.Value() != before {
			// The row the selection was on may no longer be listed.
			m.libraryCursor = 0
		}
	}
	return m, nil
}

// findField is the tab's find field as it opens: theme's text input, empty
// and blurred, because the tab opens on its first task. Its width is set where it is drawn.
func (m *Model) findField() textinput.Model {
	in := m.parts.TextInput(theme.FieldFocus, m.width)
	in.Blur()
	return in
}

// taskQuery is what the find field holds.
func (m *Model) taskQuery() string { return m.taskFind.Value() }

// taskGroups is the order the list draws its groups in: what is moving, what
// is waiting to be claimed, what nobody could decide, and what is finished.
var taskGroups = [...]TaskState{TaskRunning, TaskSaved, TaskStateUnknown, TaskDone}

// libraryRow is one line of the list: a task, an open question, or the
// heading of its group, which carries the group's state and count and is
// never selected. asking marks the questions' group; spacer is the blank
// line before a group's heading, a heading too.
type libraryRow struct {
	spacer   bool
	heading  bool
	asking   bool
	state    TaskState
	count    int
	task     LibraryTask
	question OpenQuestion
}

// shownRows is the selection's section: in the open one the open questions
// under their heading, then shownTasks but the done under their state
// headings, in taskGroups' order; in the done one the done tasks alone. The
// partition is stable, so a group keeps the library's order, and an empty
// group has no heading. The selection indexes this slice.
func (m *Model) shownRows() []libraryRow {
	tasks := m.shownTasks()
	var rows []libraryRow
	if !m.doneSection {
		if questions := m.shownQuestions(); len(questions) > 0 {
			rows = append(rows, libraryRow{heading: true, asking: true, count: len(questions)})
			for _, q := range questions {
				rows = append(rows, libraryRow{asking: true, question: q})
			}
		}
	}
	grouped := false
	for _, state := range taskGroups {
		if (state == TaskDone) != m.doneSection {
			continue
		}
		var members []libraryRow
		for _, task := range tasks {
			if task.State == state {
				members = append(members, libraryRow{state: state, task: task})
			}
		}
		if len(members) > 0 {
			if grouped {
				rows = append(rows, libraryRow{heading: true, spacer: true})
			}
			grouped = true
			rows = append(rows, libraryRow{heading: true, state: state, count: len(members)})
			rows = append(rows, members...)
		}
	}
	return rows
}

// askedRows is how many of rows are the questions and their heading, which
// the list draws above its window rather than in it.
func askedRows(rows []libraryRow) int {
	n := 0
	for n < len(rows) && rows[n].asking {
		n++
	}
	return n
}

// otherSection is the shown tasks in the section the selection is not in.
func (m *Model) otherSection() int {
	n := 0
	for _, task := range m.shownTasks() {
		if (task.State == TaskDone) != m.doneSection {
			n++
		}
	}
	if m.doneSection {
		n += len(m.shownQuestions())
	}
	return n
}

// sectionLine is the column's foot: the other section, its count, and f,
// or nothing in the open section while nothing listed is done.
func (m *Model) sectionLine(width int) string {
	if !m.doneSection && m.otherSection() == 0 {
		return ""
	}
	text := "done · " + strconv.Itoa(m.otherSection()) + " · f shows them"
	if m.doneSection {
		text = "open · " + strconv.Itoa(m.otherSection()) + " · f goes back"
	}
	return m.parts.Faint(theme.Truncate("  "+text, width))
}

// shownTasks is the library narrowed by the find field, in the library's
// order.
func (m *Model) shownTasks() []LibraryTask {
	if strings.TrimSpace(m.taskQuery()) == "" {
		return m.library.Tasks
	}
	var shown []LibraryTask
	for _, task := range m.library.Tasks {
		if fuzzyMatches(m.taskQuery(), task.Title, task.Prompt) {
			shown = append(shown, task)
		}
	}
	return shown
}

// fuzzyMatches reports whether every word of query is a case-insensitive
// subsequence of one field — the title or the prompt — so "fx flk" finds
// "fix the flake". Fuzzy here where rows.go's repos find is deliberately a
// substring: that find narrows rows x and p remove, and the one key here that
// destroys, d, names its task in the question and loses only unrun words, so a
// near match costs a glance and not a branch. A word
// is held to one field rather than the fields joined, cappy-corpus's measured
// rule, or a long prompt matches every word anybody types.
func fuzzyMatches(query string, fields ...string) bool {
	for _, word := range strings.Fields(strings.ToLower(query)) {
		found := false
		for _, field := range fields {
			if isSubsequence(word, strings.ToLower(field)) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func isSubsequence(needle, haystack string) bool {
	n := []rune(needle)
	i := 0
	for _, r := range haystack {
		if i < len(n) && r == n[i] {
			i++
		}
	}
	return i == len(n)
}

// libraryIndex is the row the selection is on: the cursor kept on the rows
// and stepped off a heading onto the first task under it. Read rather than
// stored, because a refresh that moves a task between groups moves the rows
// under a fixed cursor. A group is never empty, so the rows after a heading
// end in a task.
func (m *Model) libraryIndex(rows []libraryRow) int {
	i := max(0, min(m.libraryCursor, len(rows)-1))
	for i < len(rows)-1 && rows[i].heading {
		i++
	}
	return i
}

// scrollLibrary moves the selection by delta rows, a key's or a wheel
// notch's one, and the window with it.
func (m *Model) scrollLibrary(delta int) {
	if m.scheduleView {
		m.moveSchedule(delta)
		return
	}
	m.scrollRows(m.shownRows(), delta)
}

// scrollRows is scrollLibrary over rows already shown. Upwards onto a heading
// is the task above it, the last of the group before.
func (m *Model) scrollRows(rows []libraryRow, delta int) {
	i := max(0, min(m.libraryIndex(rows)+delta, len(rows)-1))
	for delta < 0 && i > 0 && rows[i].heading {
		i--
	}
	m.libraryCursor = i
	m.libraryTop = m.libraryWindow(rows, m.libraryPage())
}

// libraryPage is how many rows the list draws between libraryHead and its
// section line.
func (m *Model) libraryPage() int {
	height := m.libraryHeight()
	return height - len(m.libraryHead(m.libraryWidth(), height).lines) - 1
}

// libraryWindow is the first of page rows drawn after the questions, an index
// past askedRows: libraryTop moved no further than keeps the selection, and
// the headings straight above it, in view — so stepping past either edge
// shifts the window by one row, never by a page. A selected question moves
// nothing: the questions are drawn above the window.
func (m *Model) libraryWindow(rows []libraryRow, page int) int {
	asked := askedRows(rows)
	tasks := rows[asked:]
	i := m.libraryIndex(rows) - asked
	if i < 0 {
		return max(0, min(m.libraryTop, len(tasks)-page))
	}
	head := i
	for head > 0 && tasks[head-1].heading {
		head--
	}
	top := max(min(m.libraryTop, head), i-page+1)
	return max(0, min(top, len(tasks)-page))
}

// atFirstTask reports whether no task is listed above row i, which is where up
// gives focus back to the find field.
func atFirstTask(rows []libraryRow, i int) bool {
	for _, r := range rows[:max(0, i)] {
		if !r.heading {
			return false
		}
	}
	return true
}

// selectedTask is the task the list's selection is on, if any is listed.
func (m *Model) selectedTask() (LibraryTask, bool) {
	rows := m.shownRows()
	if len(rows) == 0 {
		return LibraryTask{}, false
	}
	r := rows[m.libraryIndex(rows)]
	if r.heading || r.asking {
		return LibraryTask{}, false
	}
	return r.task, true
}

// libraryHeight is how many rows the screen has: the content slot, the
// details pane being the frame's quickview under it.
func (m *Model) libraryHeight() int { return m.contentHeight() }

// control is one of the tasks tab's buttons on theme.RegionControls: the piece drawn, where
// it starts on the controls' line, and what a click on it does.
type control struct {
	theme.Piece
	col   int
	press func()
}

// taskControls are the tasks tab's controls row as it fits width cells from
// its first column: theme's buttons for n and c — the schedule view — or, in
// that view, for a new schedule and back to the tasks. A button the line has
// no room for is dropped whole, the last first.
// The renderer and pressControl read this one slice, for the reason the tab
// strip's cells are one. The loop's shield is the plan tab's (plan.go).
func (m *Model) taskControls(width int) []control {
	var buttons []control
	if m.scheduleView {
		buttons = []control{
			{Piece: m.parts.Button(theme.Button{Label: "n new schedule", Kind: theme.ButtonFilled}), press: m.openNewSchedule},
			{Piece: m.parts.Button(theme.Button{Label: "esc tasks", Kind: theme.ButtonFilled, Tone: theme.ToneSecondary}), press: func() { m.scheduleView = false }},
		}
	} else if m.saver != nil && m.drafter != nil {
		buttons = append(buttons, control{Piece: m.newTaskButton(), press: m.openTaskForm})
	}
	if m.taskSchedules != nil && !m.scheduleView {
		buttons = append(buttons, control{Piece: m.scheduleButton(), press: m.openScheduleView})
	}
	return placeControls(buttons, m.controlCol(), width)
}

// placeControls lays buttons out from column col a space apart, dropping
// whole those past width cells, the last first.
func placeControls(buttons []control, col, width int) []control {
	used := 0
	var out []control
	for _, b := range buttons {
		if used+b.Width > width {
			break
		}
		b.col = col + used
		used += b.Width + 1
		out = append(out, b)
	}
	return out
}

// pressAt presses the control under column x, if any.
func pressAt(controls []control, x int) {
	for _, c := range controls {
		if x >= c.col && x < c.col+c.Width {
			c.press()
			return
		}
	}
}

// controlsView draws controls a space apart.
func controlsView(controls []control) string {
	views := make([]string, len(controls))
	for i, c := range controls {
		views[i] = c.View
	}
	return strings.Join(views, " ")
}

// previewControls are the first line of the selected task's block in the
// details pane: s and d as theme's buttons, from the
// block's first column. A selected question has none.
func (m *Model) previewControls() []control {
	if _, ok := m.selectedTask(); !ok {
		return nil
	}
	var buttons []control
	if m.taskStarter != nil {
		buttons = append(buttons, control{Piece: m.startButton(), press: m.askToStart})
	}
	if m.taskDeleter != nil {
		buttons = append(buttons, control{Piece: m.deleteButton(), press: m.askToDelete})
	}
	return placeControls(buttons, 0, math.MaxInt/2)
}

// previewButtonsLine draws previewControls, or nothing where there are none.
func (m *Model) previewButtonsLine() []string {
	controls := m.previewControls()
	if len(controls) == 0 {
		return nil
	}
	return []string{controlsView(controls)}
}

// pressPreview is a click at column x of the selected task's block's first line.
func (m *Model) pressPreview(x int) { pressAt(m.previewControls(), x) }

// newTaskButton and scheduleButton are the controls row's clickable ways
// into a new task and the schedule view.
func (m *Model) newTaskButton() theme.Piece {
	return m.parts.Button(theme.Button{Label: "n new task", Kind: theme.ButtonFilled})
}

func (m *Model) scheduleButton() theme.Piece {
	return m.parts.Button(theme.Button{Label: "c schedules", Kind: theme.ButtonFilled, Tone: theme.ToneSecondary})
}

func (m *Model) startButton() theme.Piece {
	return m.parts.Button(theme.Button{Label: "s start", Kind: theme.ButtonFilled, Tone: theme.ToneSecondary})
}

func (m *Model) deleteButton() theme.Piece {
	return m.parts.Button(theme.Button{Label: "d delete", Kind: theme.ButtonFilled, Tone: theme.ToneDanger})
}

// TaskDeleter forgets a saved task nothing acted on. Declared here beside its
// consumer; the rule — what counts as acted on — is the agent context's, and
// CheckDelete is it, so a refusal is said before anything is asked.
type TaskDeleter interface {
	CheckDelete(ctx context.Context, task string) error
	DeleteTask(ctx context.Context, task string) (string, error)
}

// WithTaskDeleter is what makes d and its button more than absent.
func WithTaskDeleter(deleter TaskDeleter) Option {
	return func(m *Model) { m.taskDeleter = deleter }
}

// askToDelete is d, and the button: the question for the selected task, or
// the rule's refusal as the board's error, which is a toast.
func (m *Model) askToDelete() {
	task, ok := m.selectedTask()
	if m.taskDeleter == nil || !ok {
		return
	}
	if err := m.taskDeleter.CheckDelete(context.Background(), task.ID); err != nil {
		m.err = err
		return
	}
	m.err = nil
	m.confirming = question{kind: deleteTask, target: task.ID}
}

// actOnSelected is a start's or a delete's second act, against the task still
// selected: the use case asks its rule again, so a task launched in between is
// refused. done is what the act does, said where nothing was.
func (m *Model) actOnSelected(id, done string, act func(context.Context, string) (string, error)) (tea.Model, tea.Cmd) {
	if task, ok := m.selectedTask(); !ok || task.ID != id {
		m.err = fmt.Errorf("tui: %s is no longer the selected task; nothing was %s", id, done)
		return m, nil
	}
	line, err := act(context.Background(), id)
	if err != nil {
		m.err = err
		return m, nil
	}
	m.declined = false
	m.err = nil
	m.notice = line
	return m, m.refreshLibrary()
}

// TaskStarter launches a saved task now, outside the loop. Declared here
// beside its consumer; whether the caller may is the worker's to say, and its
// refusal is the answer.
type TaskStarter interface {
	StartTask(ctx context.Context, task string) (string, error)
}

// WithTaskStarter is what makes s and its button more than absent.
func WithTaskStarter(starter TaskStarter) Option {
	return func(m *Model) { m.taskStarter = starter }
}

// askToStart is s, and the button: the question for the selected saved task,
// or why a running or done one is not started, as a toast.
func (m *Model) askToStart() {
	task, ok := m.selectedTask()
	if m.taskStarter == nil || !ok {
		return
	}
	if task.State == TaskRunning || task.State == TaskDone || task.PullRequest != "" {
		m.err = fmt.Errorf("%s is already %s; nothing was started", task.ID, task.State)
		return
	}
	m.err = nil
	m.confirming = question{kind: startTask, target: task.ID}
}

// taskControlsLine draws the controls row at width: the buttons, then
// libraryStatus at the right edge where the line has room for it whole.
func (m *Model) taskControlsLine(width int) string {
	line := controlsView(m.taskControls(width))
	if status := m.libraryStatus(); line == "" {
		line = theme.Justify("", status, width, theme.CutLeft)
	} else if theme.Cells(line)+1+theme.Cells(status) <= width {
		line = theme.Justify(line, status, width, theme.CutLeft)
	}
	return theme.Truncate(line, width)
}

// pressControl is a click at column x on the controls row.
func (m *Model) pressControl(x int) { pressAt(m.taskControls(m.width), x) }

// libraryStatus is the tasks tab's reading, right of its buttons: the open
// questions, then the library by state, and — where the queue would not
// answer — why every state is unknown.
func (m *Model) libraryStatus() string {
	if asking := m.questionsStatus(); asking != "" {
		return asking + m.parts.Faint(" · ") + m.tasksStatus()
	}
	return m.tasksStatus()
}

// tasksStatus is the library's half of libraryStatus.
func (m *Model) tasksStatus() string {
	switch {
	case m.taskStates == nil:
		return m.parts.Muted("the task library is not wired to this board")
	case m.libraryErr != nil:
		return m.parts.Tone(theme.StatusNegative, "cappy-worker: "+m.libraryErr.Error())
	case m.library.StateErr != nil:
		return m.parts.Tone(theme.StatusWarning, "states unknown: "+m.library.StateErr.Error())
	}
	counts := m.taskCounts(m.library.Counts())
	if strings.TrimSpace(m.taskQuery()) != "" {
		counts = m.counter(len(m.shownTasks())+len(m.shownQuestions()), "match") + m.parts.Faint(" · ") + counts
	}
	return counts
}

// taskCounts draws TaskCounts as counts. A bucket that is every task
// being unknown is drawn alone, since zero running is a claim nobody made.
func (m *Model) taskCounts(c TaskCounts) string {
	if c.Unknown > 0 && c.Saved+c.Running+c.Done == 0 {
		return m.counter(c.Unknown, "unknown")
	}
	parts := []string{m.counter(c.Saved, "saved"), m.counter(c.Running, "running"), m.counter(c.Done, "done")}
	if c.Unknown > 0 {
		parts = append(parts, m.counter(c.Unknown, "unknown"))
	}
	return strings.Join(parts, m.parts.Faint(" · "))
}

// counter is the one way this board draws a count: the number in theme's
// heading treatment and what it counts, muted. The pill is the tab bar's.
func (m *Model) counter(n int, label string) string {
	return m.parts.Heading(strconv.Itoa(n)) + m.parts.Muted(" "+label)
}

// taskFindLine is theme's text input after the word find. Focused, it
// carries the cursor; blurred, its placeholder says how to come back to it.
func (m *Model) taskFindLine(width int) string {
	const label = "find "
	in := m.taskFind
	in.SetWidth(max(1, width-len(label)-theme.Cells(in.Prompt)-1))
	in.Placeholder = "a title or a prompt"
	if m.taskListFocus {
		in.Placeholder = "/ to find"
	}
	return m.parts.Heading(label) + in.View()
}

// head is every line of the list above its window, and which of them are
// questions, by their index in the open section's rows.
type head struct {
	lines     []string
	questions map[int]int
	find      int
}

// libraryHead is every line of the list above its window: the open questions,
// the find field under them — it narrows the tasks and the questions — and
// why no row is listed where none is.
func (m *Model) libraryHead(width, height int) head {
	h := head{questions: map[int]int{}}
	h.lines = m.questionHead(width, height/2, &h)
	h.find = len(h.lines)
	h.lines = append(h.lines, m.taskFindLine(width), "")
	empty := func(k theme.EmptyKind, text string) {
		h.lines = append(h.lines, "  "+theme.Truncate(m.parts.EmptyState(k, text).View, width-2))
	}
	rows := m.shownRows()
	switch {
	case m.taskStates == nil:
		empty(theme.EmptyNotWired, "the task library is not wired to this board")
	case !m.libraryRead && m.libraryErr == nil:
		empty(theme.EmptyReading, "reading the task library…")
	case len(m.library.Tasks) == 0 && m.libraryErr == nil:
		empty(theme.EmptyNothing, "nothing is written down; n saves a task")
	case len(m.shownTasks()) == 0 && len(m.shownQuestions()) == 0 && m.libraryErr == nil:
		empty(theme.EmptyNothing, "no title or prompt matches "+m.taskQuery())
	case m.doneSection && len(rows) == 0:
		empty(theme.EmptyNothing, "nothing listed is done; f goes back")
	case len(rows) == askedRows(rows) && m.libraryErr == nil:
		empty(theme.EmptyNothing, "no open task is listed; f shows the done")
	}
	return h
}

// questionHead is the open questions under their heading and a blank line,
// at most room of them: those from the first, or ending at the selected one
// where it is further down, the rest counted.
func (m *Model) questionHead(width, room int, h *head) []string {
	questions := m.shownQuestions()
	if len(questions) == 0 {
		return nil
	}
	selected := -1
	if q, ok := m.selectedQuestion(); ok && m.taskListFocus {
		for i := range questions {
			if questions[i].ID == q.ID {
				selected = i
			}
		}
	}
	room = max(1, room-2)
	first := max(0, selected-room+1)
	lines := []string{m.libraryRowLine(libraryRow{heading: true, asking: true, count: len(questions)}, width, false)}
	for i := first; i < min(first+room, len(questions)); i++ {
		h.questions[len(lines)] = i
		lines = append(lines, m.libraryRowLine(libraryRow{asking: true, question: questions[i]}, width, i == selected))
	}
	if more := len(questions) - min(first+room, len(questions)) + first; more > 0 {
		lines = append(lines, "  "+m.parts.Overflow(more, "questions").View)
	}
	return append(lines, "")
}

// libraryList draws libraryHead, one row per task of the section from
// libraryWindow's top, grouped by state under shownRows' headings and newest
// first within a group as the library lists them, and the other section's
// line at the foot, as a column from the content slot's left edge with
// sideLines right of it where there is room. Only the window's rows are drawn.
func (m *Model) libraryList() string {
	height := m.libraryHeight()
	width, side := m.libraryLayout()
	rows := m.shownRows()
	lines := m.libraryHead(width, height).lines
	if page := height - len(lines) - 1; page > 0 {
		asked := askedRows(rows)
		selected, top := m.libraryIndex(rows)-asked, m.libraryWindow(rows, page)
		tasks := rows[asked:]
		for i := top; i < min(top+page, len(tasks)); i++ {
			lines = append(lines, m.libraryRowLine(tasks[i], width, m.taskListFocus && i == selected))
		}
	}
	lines = padLines(lines, height-1)
	lines = append(lines[:height-1], m.sectionLine(width))
	if side > 0 {
		for i, line := range m.sideLines(side, height) {
			lines[i] = theme.Pad(lines[i], width) + libraryGutter + line
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

// libraryGutter is the blank between the list and the column right of it.
const libraryGutter = "   "

// sideLines is the column right of the list in height rows of width cells:
// the selected task's words, all of them while they leave summaryFloor rows,
// then a blank line and the summary in the rest, where there is one.
func (m *Model) sideLines(width, height int) []string {
	var lines []string
	if task, ok := m.selectedTask(); ok {
		lines = m.taskWords(task, width)
		room := height
		if m.summaryShown() {
			room = max(1, height-summaryFloor)
		}
		if len(lines) > room {
			lines = append(lines[:room-1:room-1], m.parts.Overflow(len(lines)-room+1, "lines").View)
		}
		for i := range lines {
			lines[i] = theme.Truncate(lines[i], width)
		}
	}
	if m.summaryShown() {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, m.summaryLines(width, height-len(lines))...)
	}
	return lines
}

// summaryFloor is the rows a selected task's words leave the summary under
// them: its heading, a blank and a few of its lines.
const summaryFloor = 6

// clickTask is a click on the tasks tab's content: on a question or a task it
// selects that and gives the list focus, crossing into its section; on the
// find field it focuses that; on the section line it is f.
func (m *Model) clickTask(x, y int) {
	box := m.geometry().content
	width, _ := m.libraryLayout()
	if col := x - box.Min.X; col < 0 || col >= width {
		return
	}
	height := m.libraryHeight()
	row := y - box.Min.Y
	if row == height-1 && m.sectionLine(width) != "" {
		m.toggleSection()
		return
	}
	h := m.libraryHead(width, height)
	if q, ok := h.questions[row]; ok {
		m.doneSection = false
		m.libraryCursor = 1 + q
		m.taskListFocus = true
		m.taskFind.Blur()
		return
	}
	if row == h.find {
		m.focusTaskFind()
		return
	}
	rows, page := m.shownRows(), height-len(h.lines)-1
	row -= len(h.lines)
	if row < 0 || page <= 0 || row >= page {
		return
	}
	index := askedRows(rows) + m.libraryWindow(rows, page) + row
	if index >= len(rows) || rows[index].heading {
		return
	}
	m.libraryCursor = index
	m.libraryTop = m.libraryWindow(rows, page)
	m.taskListFocus = true
	m.taskFind.Blur()
}

// libraryRowLine draws one row of the list, a selected one under theme's one
// selection bar: only while the list, not the find field, has focus.
func (m *Model) libraryRowLine(r libraryRow, width int, selected bool) string {
	if r.spacer {
		return ""
	}
	if r.heading {
		name := r.state.String()
		if r.asking {
			name = "asking"
		}
		return m.parts.Faint(theme.Truncate("  "+name+" · "+strconv.Itoa(r.count), width))
	}
	line := m.libraryLine(r.task, width, selected)
	if r.asking {
		line = m.questionLine(r.question, width)
	}
	if selected {
		line = m.parts.TableStyles().Selected.Render(theme.Pad(line, width))
	}
	return line
}

// libraryStateWidth fits the longest state word and a space.
const libraryStateWidth = 8

// libraryLine draws a task: where it was written down and by whom, its state,
// its title, the pull request that finished it where the library records one,
// and when it was written. The origin leads as theme.Glyphs' Origin mark, its
// word under --no-glyphs, then senderLabel's prefix. A saved task draws no
// state word: its group heading already says it. A selected title that
// overflows its room scrolls as a ticker from tickerOffset; any other is cut.
func (m *Model) libraryLine(task LibraryTask, width int, selected bool) string {
	var state string
	switch word := theme.Pad(task.State.String(), libraryStateWidth); task.State {
	case TaskRunning:
		state = m.parts.ToneStyle(theme.StatusInfo).Bold(true).Render(word)
	case TaskDone:
		state = m.parts.Muted(word)
	case TaskSaved:
	default:
		state = m.parts.Tone(theme.StatusWarning, word)
	}
	title, origin, room, label := m.libraryParts(task, width)
	var pr string
	if label != "" {
		pr = " " + theme.Hyperlink(task.PullRequest, m.pullRequestView(label))
	}
	cut := theme.Truncate(title, room)
	if selected && theme.Cells(title) > room {
		cut = ticker(title, room, m.tickerOffset)
	}
	left := "  " + m.parts.Muted(origin) + state + m.parts.InkStyle().Render(cut) + pr
	return theme.Justify(left, m.parts.Muted(m.ageText(task.Created)), width, theme.CutLeft)
}

// libraryParts is a task row's title, its origin column, the cells left for
// the title, and the pull request's label cut to share them, empty where the
// library records none.
func (m *Model) libraryParts(task LibraryTask, width int) (title, origin string, room int, label string) {
	word := task.State.String()
	if task.State == TaskSaved {
		word = ""
	} else {
		word = theme.Pad(word, libraryStateWidth)
	}
	title = task.Title
	if title == "" {
		title = task.ID
	}
	origin = theme.Pad(m.glyphs.Origin(task.Origin), m.glyphs.OriginWidth()) + " "
	if senders, widest := m.librarySenders(); widest > 0 {
		origin += theme.Pad(senders[originMember(task.Origin)], widest) + " "
	}
	room = width - 2 - theme.Cells(origin) - theme.Cells(word) - theme.Cells(m.ageText(task.Created)) - 1
	if task.PullRequest != "" {
		label = theme.Truncate(pullRequestLabel(task.PullRequest), max(room/2, room-theme.Cells(title)-1))
		room -= theme.Cells(label) + 1
	}
	return title, origin, room, label
}

// tickerGap is the blank between a scrolling title's end and its start again.
const tickerGap = "   "

// ticker is room cells of title read from offset cells in, the title running
// on after tickerGap so the window wraps rather than running dry.
func ticker(title string, room, offset int) string {
	loop := title + tickerGap
	offset %= theme.Cells(loop)
	return ansi.Cut(loop+loop, offset, offset+max(0, room))
}

// tickerRuns reports whether the selected row's title is scrolling: the tasks
// tab shown, its list focused, and the selected task's title wider than its
// room. Only then does tickerTickMsg get scheduled, so an idle board does not
// redraw.
func (m *Model) tickerRuns() bool {
	if m.screen != screenTasks || !m.taskListFocus {
		return false
	}
	task, ok := m.selectedTask()
	if !ok {
		return false
	}
	title, _, room, _ := m.libraryParts(task, m.libraryWidth())
	return theme.Cells(title) > room
}

// originMember is who an origin records writing the task down, after its
// kind's ':' (savedtask's Origin.Member), and empty where it records nobody.
func originMember(origin string) string {
	_, member, _ := strings.Cut(origin, ":")
	return member
}

// librarySenders labels each member the listed tasks record by the shortest
// prefix of its local part no other listed member's shares — "mau.@" beside
// "mar.@", a lone sender "m.@" — beside the widest label's cells, the column
// every row pads to, zero where no task records a member.
func (m *Model) librarySenders() (map[string]string, int) {
	locals := map[string]string{}
	for _, task := range m.library.Tasks {
		if member := originMember(task.Origin); member != "" {
			local, _, _ := strings.Cut(member, "@")
			locals[member] = local
		}
	}
	labels := map[string]string{}
	widest := 0
	for member, local := range locals {
		runes := []rune(local)
		n := 1
		for ; n < len(runes); n++ {
			if !sharedPrefix(locals, member, string(runes[:n])) {
				break
			}
		}
		label := string(runes[:min(n, len(runes))]) + "."
		if strings.Contains(member, "@") {
			label += "@"
		}
		labels[member] = label
		widest = max(widest, theme.Cells(label))
	}
	return labels, widest
}

// sharedPrefix reports whether a member other than self, with a different
// local part, starts its local part with prefix.
func sharedPrefix(locals map[string]string, self, prefix string) bool {
	for member, local := range locals {
		if member != self && local != locals[self] && strings.HasPrefix(local, prefix) {
			return true
		}
	}
	return false
}

// pullRequestView draws a pull request's label: a GitHub one's owner/repo
// through theme's RepoName and its number muted, anything else muted.
func (m *Model) pullRequestView(label string) string {
	repo, number, found := strings.Cut(label, "#")
	if !found || !strings.Contains(repo, "/") {
		return m.parts.Muted(label)
	}
	return m.parts.RepoName(repo, theme.Cells(repo)) + m.parts.Muted("#"+number)
}

// pullRequestLabel names a pull request in the cells a row can spare: a
// GitHub one as owner/repo#N, anything else as its URL without the scheme.
func pullRequestLabel(url string) string {
	rest := strings.TrimPrefix(strings.TrimPrefix(url, "https://"), "http://")
	parts := strings.Split(strings.TrimSuffix(rest, "/"), "/")
	if len(parts) == 5 && parts[0] == "github.com" && parts[3] == "pull" {
		return parts[1] + "/" + parts[2] + "#" + parts[4]
	}
	return rest
}

// libraryPreview is the details pane: the selected task or question in the
// frame's quickview under the list, aligned with the list's column — the
// task's buttons, then taskLines cut at its foot.
//
// The quickview and not a hover-card, because a prompt runs to many lines and
// a card under the selected row would hide the rows below it on every frame.
// Where the frame has no room for the quickview the pane is not drawn, and
// the list, which is what the tab is for, keeps every row.
func (m *Model) libraryPreview() string {
	width, _ := m.libraryLayout()
	lines := m.selectedLines(width)
	if len(lines) == 0 {
		lines = m.empty(theme.EmptyNothing, "no task is selected", width)
	}
	for i := range lines {
		lines[i] = theme.Truncate(lines[i], width)
	}
	return m.heightLines(lines, m.detailHeight())
}

// heightLines is lines cut to the width, as exactly height rows.
func (m *Model) heightLines(lines []string, height int) string {
	var b strings.Builder
	for i := 0; i < height; i++ {
		if i < len(lines) {
			b.WriteString(theme.Truncate(lines[i], m.width))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// tasksPaneFloor is the width the tasks tab once dropped its right column
// under; the plan tab's columns still stack under it (plan.go).
const tasksPaneFloor = 80

// libraryMinWidth is the narrowest the list shrinks to and sideMinWidth the
// narrowest column beside it; with less room than both the list takes the
// width alone.
const (
	libraryMinWidth = 44
	sideMinWidth    = 32
)

// libraryLayout is the list's width and the column's right of it, zero where
// there is no room for one: two fifths of what the gutter leaves, so the list
// is always the wider.
func (m *Model) libraryLayout() (width, side int) {
	rest := m.width - len(libraryGutter)
	if rest < libraryMinWidth+sideMinWidth {
		return m.width, 0
	}
	side = max(sideMinWidth, rest*2/5)
	return rest - side, side
}

// libraryWidth is the list's column's width.
func (m *Model) libraryWidth() int {
	width, _ := m.libraryLayout()
	return width
}

// selectedLines is the selected task's block — its buttons line, then
// taskLines, then its words where no column beside the list draws them — or
// the selected question's, or nothing where neither is.
func (m *Model) selectedLines(width int) []string {
	if t, ok := m.selectedTask(); ok {
		lines := append(m.previewButtonsLine(), m.taskLines(t, width)...)
		if _, side := m.libraryLayout(); side == 0 {
			lines = append(lines, m.taskWords(t, width)...)
		}
		return lines
	}
	if q, ok := m.selectedQuestion(); ok {
		return m.openQuestionLines(q, width)
	}
	return nil
}

// taskLines is one task at width: its title and state, then its stored
// fields as one header of theme's detail rows — where it was written down and
// by whom, when, relative and absolute, its schedule, the pull request that
// finished it and its id.
func (m *Model) taskLines(task LibraryTask, width int) []string {
	title := task.Title
	if title == "" {
		title = task.ID
	}
	word := task.State.String()
	lines := []string{m.parts.InkStyle().Render(theme.Truncate(title, max(1, width-theme.Cells(word)-2))) + "  " + m.parts.Muted(word)}
	return append(lines, m.parts.DetailRows(m.taskDetails(task), width)...)
}

// taskWords is the task's prompt, its full words as the board's row carries
// them, drawn as markdown in width.
func (m *Model) taskWords(task LibraryTask, width int) []string {
	prompt := strings.TrimSpace(task.Prompt)
	if prompt == "" {
		return []string{theme.Truncate(m.parts.EmptyState(theme.EmptyNothing, "no prompt is recorded for this task").View, width)}
	}
	return m.parts.Markdown(prompt, width)
}

// taskDetails is every field the library stores for task beside its title,
// state and prompt, a field it does not record left out rather than drawn
// blank. The origin's kind is drawn as its mark and its word, because the
// header names it once where the list's column only repeats it.
func (m *Model) taskDetails(task LibraryTask) []theme.Detail {
	kind, member, _ := strings.Cut(task.Origin, ":")
	if kind == "" {
		kind = "unknown"
	}
	source := m.glyphs.Origin(kind)
	if source != kind {
		source += " " + kind
	}
	rows := []theme.Detail{m.detailRow("source", source)}
	if member != "" {
		rows = append(rows, m.detailRow("author", member))
	}
	if !task.Created.IsZero() {
		rows = append(rows, m.detailRow("submitted", domain.ShortDuration(m.now().Sub(task.Created))+" ago · "+
			task.Created.In(m.now().Location()).Format("2006-01-02 15:04")))
	}
	if s, ok := m.scheduleOf(task.ID); ok {
		rows = append(rows, m.detailRow("schedule", s.When+" · next "+m.nextText(s.Next)))
	}
	if task.PullRequest != "" {
		value := theme.Hyperlink(task.PullRequest, m.pullRequestView(pullRequestLabel(task.PullRequest)))
		if pr, ok := m.knownPullRequest(task.PullRequest); ok {
			value += m.parts.Muted(" · ") + m.parts.InkStyle().Render(pr.Title) + m.parts.Muted(" · "+string(pr.State))
		}
		rows = append(rows, theme.Detail{Label: "pull request", Value: value})
	}
	return append(rows, m.detailRow("id", task.ID))
}

// knownPullRequest is the board's pull request at url, a branch's or one no
// branch mirrors; a pull request the board does not hold is not known.
func (m *Model) knownPullRequest(url string) (domain.PullRequest, bool) {
	for _, repo := range m.board.Repos {
		for _, branch := range repo.Branches {
			if branch.PR != nil && branch.PR.URL == url {
				return *branch.PR, true
			}
		}
		for _, pr := range repo.PullRequests {
			if pr.URL == url {
				return pr, true
			}
		}
	}
	return domain.PullRequest{}, false
}
