// Package tui is the workspace board's terminal dashboard: a driving adapter
// that turns the application's Board into rows, keeps it refreshed, and lets
// the operator narrow it.
//
// It reads, and what it does outside the terminal it does through ports
// declared here, so none of it is this package's to implement: it opens a
// browser on GitHub's page for opening a pull request, it cuts a worktree for a branch this checkout has never
// checked out, and — each once, with a question in between — it removes a
// worktree it cut for a branch that is finished with, it prunes every such
// worktree of one repository at once and each branch among them that is merged, it starts an
// agent reviewing a pull request, it writes a task down into the library
// /save writes to, and it installs the work loop's schedule. Nothing here deletes an unmerged branch, pushes a commit or
// merges a pull request, and the review it starts is asked for the same
// restraint in words, at agentrun/app's PullRequestReview.Prompt.
//
// Both acting keys are deliberately the narrowest version available and are
// two keystrokes rather than one. A dashboard that refreshes itself every few
// seconds, mutating repositories on a keystroke, is a dashboard whose worst bug
// is destructive — so x asks, naming the path, and v asks, naming the pull
// request, and only y answers either; the rule about what may be removed at
// all is domain.RemovableWorktree's and not this package's; and a refusal or a
// failure lands in the footer with the board still standing. Everything else
// about acting on what the board shows stays a decision the operator makes
// somewhere they can see the command — which is why w ends the board on the
// path it cut rather than staying up, and why v does not: a review is minutes
// of somebody else's process and there is no path to hand back.
package tui

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// Refresh cadences.
//
// They differ because the sources cost different amounts and change at
// different rates. The full collection walks every repository and asks GitHub,
// so it runs on the slow tick. Agent transcripts are a directory scan and a
// handful of stat calls, and they are the part of the board that moves while
// the operator is looking at it, so they run on the fast one. The frame tick
// repaints nothing new — it exists so that "3m ago" becomes "4m ago" without
// the operator touching a key.
const (
	FullInterval  = 30 * time.Second
	AgentInterval = 5 * time.Second
	FrameInterval = time.Second
	// MarkInterval is the header mark's frame rate, six a second: the idle
	// loop's own cadence, and the one tick that repaints only the mark.
	MarkInterval = time.Second / 6
	// TickerInterval is how often the selected task's overflowing title
	// moves one cell.
	TickerInterval = time.Second / 4
)

// Source is what the dashboard needs from the application, declared here
// beside its consumer.
//
// Agents is separate from Collect precisely so the fast tick can exist: it
// returns data rather than a board, and the model applies it on its own
// goroutine, which is what keeps a five-second refresh from racing the
// renderer for the board it is drawing.
type Source interface {
	Collect(ctx context.Context) (domain.Board, error)
	Agents(ctx context.Context, roots []string) (map[string][]domain.AgentSession, error)
}

// WorktreeCreator gives a branch this checkout has never checked out somewhere
// to stand, and returns where. Declared here beside its consumer; the
// implementation is an adapter the composition root passes in, and a board
// built without one simply has nothing to offer on such a row.
type WorktreeCreator interface {
	Create(ctx context.Context, repoPath, branch string) (string, error)
}

// WorktreeRemover takes a worktree the operator is finished with back off
// disk. Declared here beside its consumer, and separate from WorktreeCreator
// on purpose: the two are one adapter today, and a board wired to cut but not
// to remove is a configuration this port's absence expresses exactly.
type WorktreeRemover interface {
	Remove(ctx context.Context, repoPath, worktreePath string) error
}

// ReviewStarter starts a review of one pull request and returns as soon as it
// is running. Declared here beside its consumer; what a review is, what it
// asks for and what it runs under are the agent context's, and this package
// knows only that it started.
//
// There is no context here, which is the one place this package departs from
// passing one first, and the departure is the decision: a review outlives the
// keystroke that asked for it and must not outlive the command, so its
// lifetime belongs to the composition root that can cancel it and wait for the
// run to be recorded. A context taken from a key handler would be one or the
// other and never both.
type ReviewStarter interface {
	Review(repoPath string, pr domain.PullRequest) error
}

// Model is the dashboard.
type Model struct {
	source Source
	// binary and appearance are what parts are drawn in: see
	// WithTheme and restyle.
	binary     string
	appearance theme.Appearance
	glyphs     theme.Glyphs
	scopes     []theme.Scope
	policy     domain.Policy
	now        func() time.Time
	open       func(url string) error
	creator    WorktreeCreator
	remover    WorktreeRemover
	deleter    BranchDeleter
	reviewer   ReviewStarter
	// opener is the focus port e and the open badge hand a session to.
	opener   SessionOpener
	overview OverviewStarter
	saver    TaskSaver
	drafter  TaskDrafter
	// batchSaver is m's: the scratch pad's set, drafted and saved together.
	batchSaver TaskBatchSaver
	binder     HotkeyBinder

	// form is the task the tasks tab's n is writing down, open or not.
	form taskForm
	// hotkeys is H's form, open or not.
	hotkeys hotkeyForm

	board domain.Board
	view  view
	rows  []row

	// The sessions tab's wave half. It is separate from the board's because
	// the two are different questions over different evidence: see wave.go.
	launchSource Launches
	paceSource   Pace
	screen       screen
	launches     []Launch
	// launchesRead is the run log answered once: before it, no launch
	// is not an empty log.
	launchesRead bool
	pacing       Pacing
	paced        bool
	waveErr      error
	// The header's burn: see indicators.go.
	burnSource Burn
	pacingDoor PacingDoor
	burn       BurnReading
	burnRead   bool
	// burnSeen is the burns this board read, oldest first: the cockpit's
	// sparkline, kept in memory and nowhere else.
	burnSeen    []float64
	chainSource Loop
	// The header's worker button: see worker.go.
	workerSwitch WorkerSwitch
	worker       WorkerReading
	workerRead   bool

	// The cockpit's summary card: see cockpit.go.
	digestSource TaskDigest
	digest       agentrun.DigestRecord
	digestRead   bool
	digestErr    error

	// The quota tab's board, as `cappy-worker account show` draws it: see quota.go.
	quotaSource Quota
	quotaLines  []string
	quotaRead   bool
	quotaErr    error
	// quotaReading is a read in flight, which the terminal's own bar says.
	quotaReading bool
	quotaScroll  int
	chain        chainReading
	chainRead    bool

	// The log tab's tail: see log.go. logScrolled is the operator having
	// scrolled away from the end, which stops the view following it.
	logSource   WatchLog
	logLines    []string
	logNext     int64
	logRead     bool
	logReading  bool
	logErr      error
	logScroll   int
	logScrolled bool

	// The watch this launch keeps running: see watch.go.
	watch      Watch
	watchState WatchState

	// The sessions tab's agent-runs half: a selection over the launches, and a
	// pane read per selected launch. See runs.go.
	transcripts   Transcripts
	runsCursor    int
	transcript    Transcript
	transcriptFor string
	transcriptErr error
	paneCache     paneLines
	held          map[string]heldTranscript
	reading       map[string]bool
	settling      int
	restless      bool
	previewOffset int
	runsFocus     bool

	// The task-library screen's own state: see library.go.
	taskStates    TaskStates
	library       TaskList
	libraryRead   bool
	libraryErr    error
	libraryCursor int
	// libraryTop is the first row the list draws: libraryWindow moves it a
	// row at a time to keep the selection in view.
	libraryTop int
	// tickerOffset is how many cells the selected task's title has scrolled,
	// tickerFor the task it scrolls, and tickerPending a tickerTickMsg on its
	// way: see tickerRuns.
	tickerOffset  int
	tickerFor     string
	tickerPending bool
	// taskFind narrows the list and taskListFocus says the list, not the
	// find field above it, takes the keys; true is the list, as the tab
	// opens.
	taskFind      textinput.Model
	taskListFocus bool
	// runFilter is the sessions tab's filter line: see filter.go.
	runFilter runFilter
	// doneSection is the done tasks holding the selection: f enters and
	// leaves it, as a click on its line does, and plain up, down and the
	// wheel never cross between it and the open section.
	doneSection bool

	// The tasks tab's schedules: see schedules.go.
	taskSchedules TaskSchedules
	schedules     []TaskSchedule
	schedulesRead bool
	schedulesErr  error
	scheduling    scheduleForm
	// scheduleView is the schedules drawn in the task list's place.
	scheduleView   bool
	scheduleCursor int
	// planOffset is the first PLAN line the plan tab shows: see plan.go.
	planOffset int
	// taskDeleter is d's: see library.go.
	taskDeleter TaskDeleter
	// taskStarter is l's: see library.go.
	taskStarter TaskStarter

	// The tasks tab's questions: see questions.go.
	questionSource Questions
	questions      []OpenQuestion
	questionsRead  bool
	questionsErr   error
	answering      answerForm

	// The tasks tab's open summary: see library.go.
	summarySource OpenSummaries
	openSummary   OpenSummary
	summaryErr    error
	// summaryDrawn is the summary as markdown for summaryDrawnFor's text at
	// summaryDrawnWidth: glamour once per change, not per frame, as PLAN.
	summaryDrawn      []string
	summaryDrawnFor   string
	summaryDrawnWidth int
	// summaryOffset is the summary's first line drawn, which pgdn, pgup and
	// the wheel over it move.
	summaryOffset int
	// summaryEnd is the furthest summaryOffset the summary's last drawing
	// could show its foot from.
	summaryEnd int

	// The tasks tab's work-loop half: see loop.go.
	schedule  LoopSchedule
	loopFiles LoopFiles
	loop      loopState

	cursor int

	width  int
	height int

	filtering bool
	helping   bool
	loading   bool
	frame     int

	// mark is the mascot drawn in the header, and markPhase which of its
	// frames. The phase advances only on markTickMsg, which only Init starts,
	// so a board rendered without a program — --frame — draws phase 0.
	mark      *theme.MarkLoop
	compact   *theme.MarkLoop
	markPhase int
	// version is the header's, faint beside the title: cappy-worker's stamped
	// -X main.version, handed in by cmd/cappy-worker.
	version string

	// parts draws the frame; toasts are its notices; geo is the slots' last
	// measurement and geoKey what it was measured at. See view.go.
	parts  theme.Components
	toasts theme.Toasts
	geo    *geometry
	geoKey geometryKey

	err error

	// notice is what the board has to say about something it started and
	// cannot report the end of. It sits where m.err sits and is outranked by
	// it, and the next keystroke clears it: a dashboard that keeps announcing
	// a launch from ten minutes ago is a dashboard describing the past.
	notice string

	// confirming is the question the board is waiting on an answer to, or the
	// zero value when it is asking nothing. One field for both questions, so
	// the board can never be asking two things at once or drawing one answer
	// against the other.
	confirming question

	// declined records the last answer to that question. It is the command's
	// outcome as well as the board's state: a board the operator was asked
	// something on and said no to exits 3, which is the interaction contract's
	// "user declined" reaching the one surface that can ask. An answer that
	// went ahead clears it, so what the exit code reports is the last answer
	// and never an older one.
	declined bool
	// overviewing is the cockpit's overview between y and its first turn's
	// end, when a second o is refused.
	overviewing bool

	// copied is the line a command badge produced on the repository board, if
	// any. It is a second field rather than a second shape for chosen because
	// the two are for different readers: chosen is a bare path a shell
	// function captures and cds into, this is a line a person copies out of
	// their scrollback. One click or key sets one of them and quits, so the
	// board never ends holding both.
	copied string

	// chosen is the worktree path w cut, if any. The model never cds
	// itself — a subprocess cannot change its parent shell's directory — so it
	// only records the path and quits; the composition root prints it as the
	// command's result for a shell function to act on.
	chosen string
}

// Chosen reports the worktree path w cut, or "" if the operator quit without
// cutting one.
func (m *Model) Chosen() string {
	return m.chosen
}

// Copied reports the line a command badge produced, or "" if none was clicked.
func (m *Model) Copied() string { return m.copied }

// Option configures a Model.
type Option func(*Model)

// WithClock overrides the model's clock, which is what makes a rendered frame
// reproducible in a test.
func WithClock(now func() time.Time) Option {
	return func(m *Model) { m.now = now }
}

// WithSize sets the terminal size up front, for rendering a single frame
// without a terminal to be told about one.
func WithSize(width, height int) Option {
	return func(m *Model) { m.width, m.height = width, height }
}

// WithWorktreeRemover is what makes x more than a key that does nothing. A
// board built without one offers no removal at all, which is the read-only
// board every other caller gets.
func WithWorktreeRemover(remover WorktreeRemover) Option {
	return func(m *Model) { m.remover = remover }
}

// WithReviewStarter is what makes R more than a key that does nothing. A board
// built without one starts no agent at all, which is what --frame and every
// test that only renders get.
func WithReviewStarter(reviewer ReviewStarter) Option {
	return func(m *Model) { m.reviewer = reviewer }
}

// Declined reports that the last removal the board asked about was refused by
// the operator. The composition root turns it into exit 3.
func (m *Model) Declined() bool { return m.declined }

// WithGlyphs is the vocabulary a row's status badge is drawn in. A board
// handed none draws words, which is Glyphs' own zero value: a frame written
// to a pipe, and every test, asserts no font.
func WithGlyphs(g theme.Glyphs) Option {
	return func(m *Model) { m.glyphs = g }
}

// WithMark draws loop's frames in the header, left of the title. Only its
// Frame is read: the board repaints the whole screen, so the loop's own
// cursor-drawing Start is never called here.
func WithMark(loop *theme.MarkLoop) Option {
	return func(m *Model) { m.mark = loop }
}

// WithVersion is the version the header draws beside "cappy-worker".
func WithVersion(v string) Option {
	return func(m *Model) { m.version = v }
}

// WithBoard seeds an already-collected board, so a caller that has one need
// not collect it twice.
func WithBoard(board domain.Board) Option {
	return func(m *Model) { m.board = board }
}

// WithTheme draws the board in binary's scheme, in a's variant, and follows
// the appearance from there while the board is open — see restyle. None draws
// Lime's, dark, and still follows.
func WithTheme(binary string, a theme.Appearance) Option {
	return func(m *Model) { m.binary, m.appearance = binary, a }
}

// WithScopes brands the repositories of each scope's owner in its ink.
func WithScopes(scopes []theme.Scope) Option {
	return func(m *Model) { m.scopes = scopes }
}

// dress builds parts from binary and appearance.
func (m *Model) dress() {
	_, parts := theme.For(m.binary, m.appearance)
	m.parts = parts.WithGlyphs(m.glyphs).WithScopes(m.scopes)
	m.paneCache = paneLines{}
	// What is held was drawn in the old style; the pane draws it again.
	for k, h := range m.held {
		h.pane = paneLines{}
		m.held[k] = h
	}
}

// restyle redraws the board in a's variant: the terminal or the system moved
// while it was open. The find field is held across renders, so is restyled
// in place; every other bubble is built as it is drawn.
func (m *Model) restyle(a theme.Appearance) {
	m.appearance = a
	m.dress()
	m.taskFind.SetStyles(m.parts.TextInputStyles(theme.FieldFocus))
	m.runFilter.input.SetStyles(m.parts.TextInputStyles(theme.FieldFocus))
}

// New builds the dashboard over source.
func New(source Source, opts ...Option) *Model {
	m := &Model{
		source: source,
		policy: domain.DefaultPolicy(),
		now:    time.Now,
		open:   openInBrowser,
		width:  100,
		height: 32,
		// Spelled out rather than left to the zero value: the board opens on
		// what needs you, ranked by what it asks of you. That is the product's
		// default answer, not an accident of which constant happens to be first.
		view: view{sort: byBand, filter: defaultFilter},
		// The cockpit is the tab launch opens on: see tabs.go.
		screen:  screenCockpit,
		held:    map[string]heldTranscript{},
		reading: map[string]bool{},
	}
	for _, opt := range opts {
		opt(m)
	}
	m.dress()
	m.toasts = theme.NewToasts(3, toastTTL)
	m.taskFind = m.findField()
	m.runFilter.input = m.findField()
	m.rebuild()
	return m
}

// toastTTL is how long a toast is shown.
const toastTTL = 6 * time.Second

// failedToast is every error's toast: a sentence cappy wrote, the error's own
// words being the shortcut bar's — see theme.Toast.
const failedToast = "that failed · the reason is in the bar below"

// Update satisfies bubbletea. The overlays see a message first: a toast's
// expiry is theirs alone, and while the help modal is open every key is its
// — ? and esc close it, q still quits — and nothing under it moves. Before
// either, a quit key (theme.Quits) ends the board from any tab, modal, form or
// find; esc never does.
// What the board then says, a new error or a new notice, becomes a toast
// whichever tab is showing.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.geo = nil
	if a, cmd, ok := m.appearance.Follow(msg); ok {
		if a.Variant == m.appearance.Variant {
			m.appearance = a
			return m, cmd
		}
		m.restyle(a)
		return m, cmd
	}
	if theme.Quits(msg) {
		return m, tea.Quit
	}
	o, pass := m.overlays().Update(msg)
	m.toasts = o.Toasts
	// A question's modal traps keys for its answer, which handleKey reads.
	if !pass && !m.confirming.open() {
		if k, ok := msg.(tea.KeyPressMsg); ok {
			switch k.String() {
			case "?", "esc":
				m.helping = false
			case "q":
				return m, tea.Quit
			}
		}
		return m, nil
	}
	err, notice := m.err, m.notice
	model, cmd := m.update(msg)
	cmd = tea.Batch(cmd, m.scheduleTicker())
	var pushed []tea.Cmd
	if m.err != nil && (err == nil || err.Error() != m.err.Error()) {
		var c tea.Cmd
		m.toasts, _, c = m.toasts.Push(failedToast)
		pushed = append(pushed, c)
	}
	if m.notice != "" && m.notice != notice {
		var c tea.Cmd
		m.toasts, _, c = m.toasts.Push(m.notice)
		pushed = append(pushed, c)
	}
	if len(pushed) == 0 {
		return model, cmd
	}
	return model, tea.Batch(append(pushed, cmd)...)
}

// Message types. Each carries the result of one refresh; none of them carries
// a pointer into the board the renderer is holding.
type (
	boardMsg struct {
		board domain.Board
		err   error
	}
	agentsMsg struct {
		byRoot map[string][]domain.AgentSession
		err    error
	}
	fullTickMsg  time.Time
	agentTickMsg time.Time
	frameTickMsg time.Time
	markTickMsg  time.Time
	// tickerTickMsg moves the selected task's title one cell.
	tickerTickMsg time.Time
)

func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		m.collect(), tick(FullInterval, func(t time.Time) tea.Msg { return fullTickMsg(t) }),
		tick(AgentInterval, func(t time.Time) tea.Msg { return agentTickMsg(t) }),
		tick(FrameInterval, func(t time.Time) tea.Msg { return frameTickMsg(t) }),
	}
	// The header's indicators are on every tab, so what they read is read
	// whichever tab opens; the cockpit reads the library itself.
	cmds = append(cmds, m.readBurn(), m.readWorker())
	if m.screen == screenCockpit {
		cmds = append(cmds, m.refreshCockpit())
	} else {
		cmds = append(cmds, m.refreshLibrary())
	}
	if watch := m.appearance.Watch(); watch != nil {
		cmds = append(cmds, watch)
	}
	if m.mark != nil {
		cmds = append(cmds, tick(MarkInterval, func(t time.Time) tea.Msg { return markTickMsg(t) }))
	}
	return tea.Batch(cmds...)
}

// scheduleTicker restarts the selected title's ticker where the selection
// moved and schedules its next cell while tickerRuns, and nothing otherwise.
func (m *Model) scheduleTicker() tea.Cmd {
	if m.screen != screenTasks {
		return nil
	}
	if task, _ := m.selectedTask(); task.ID != m.tickerFor {
		m.tickerFor, m.tickerOffset = task.ID, 0
	}
	if m.tickerPending || !m.tickerRuns() {
		return nil
	}
	m.tickerPending = true
	return tick(TickerInterval, func(t time.Time) tea.Msg { return tickerTickMsg(t) })
}

// tick is tea.Tick with its timer started when the command runs rather than
// when it is made, so a test running it in a synctest bubble owns the timer
// and can tell a tick from work still answering (frame_test.go's answers).
func tick(d time.Duration, wrap func(time.Time) tea.Msg) tea.Cmd {
	return func() tea.Msg { return tea.Tick(d, wrap)() }
}

func (m *Model) collect() tea.Cmd {
	m.loading = true
	return func() tea.Msg {
		board, err := m.source.Collect(context.Background())
		return boardMsg{board: board, err: err}
	}
}

func (m *Model) refreshAgents() tea.Cmd {
	roots := m.roots()
	if len(roots) == 0 {
		return nil
	}
	return func() tea.Msg {
		byRoot, err := m.source.Agents(context.Background(), roots)
		return agentsMsg{byRoot: byRoot, err: err}
	}
}

// roots copies every working-tree path off the board. Strings rather than
// pointers, so the goroutine that uses them shares nothing with the renderer.
func (m *Model) roots() []string {
	var roots []string
	for i := range m.board.Repos {
		for j := range m.board.Repos[i].Branches {
			if wt := m.board.Repos[i].Branches[j].Worktree; wt != nil {
				roots = append(roots, wt.Path)
			}
		}
	}
	return roots
}

// update hands each message to its group: terminal input, a tick, or a
// data read or result coming back. A message no group knows changes nothing.
func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case tea.WindowSizeMsg, tea.KeyPressMsg, tea.PasteMsg, tea.MouseClickMsg, tea.MouseWheelMsg:
		return m.updateInput(msg)
	case fullTickMsg, agentTickMsg, frameTickMsg, tickerTickMsg, markTickMsg:
		return m.updateTick(msg)
	}
	return m.updateData(msg)
}

// updateInput takes what the terminal sends: its size, a key, a paste, the mouse.
func (m *Model) updateInput(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.clampCursor()
		return m, nil

	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case tea.PasteMsg:
		// A prompt is as often pasted as typed. Only a field takes one, and
		// never while it is asking: a paste is not an answer. A text input
		// folds a pasted line break to a space; the task form keeps it.
		switch {
		case m.confirming.open():
		case m.form.open && !m.form.drafting && !m.form.drafted:
			m.form.field, _ = m.form.field.Update(msg)
		case m.hotkeys.open:
			m.hotkeys.field, _ = m.hotkeys.field.Update(msg)
		case m.scheduling.open:
			m.scheduling.field, _ = m.scheduling.field.Update(msg)
		case m.answering.sending:
		case m.answering.open && m.answering.openKind():
			m.answering.area, _ = m.answering.area.Update(msg)
		case m.answering.open && m.answering.otherFocus:
			m.answering.other, _ = m.answering.other.Update(msg)
		}
		return m, nil

	case tea.MouseClickMsg:
		return m.handleClick(msg)

	case tea.MouseWheelMsg:
		return m.handleWheel(msg)
	}

	return m, nil
}

// updateData takes a read or a command's result coming back into the model,
// handing each kind to its handler (update_data.go and the files it names).
func (m *Model) updateData(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case overviewMsg:
		return m.openOverview(msg)
	case boardMsg:
		return m, m.applyBoard(msg)
	case agentsMsg:
		return m, m.applyAgentsRead(msg)
	case waveMsg:
		return m, m.applyWave(msg)
	case burnMsg:
		m.applyBurn(msg)
	case workerMsg:
		m.applyWorker(msg)
	case libraryMsg:
		m.applyLibrary(msg)
	case questionsMsg:
		m.applyQuestions(msg)
	case answeredMsg:
		return m.closeAnswer(msg)
	case openSummaryMsg:
		m.applyOpenSummary(msg)
	case loopMsg:
		m.applyLoop(msg)
	case schedulesMsg:
		m.applySchedules(msg)
	case draftMsg:
		m.applyDraft(msg)
	case taskSavedMsg:
		return m, m.applySaved(msg)
	case batchSavedMsg:
		return m, m.applyBatch(msg)
	case quotaMsg:
		m.applyQuota(msg)
	case digestMsg:
		m.applyDigest(msg)
	case logMsg:
		m.applyLog(msg)
	case sessionOpenedMsg:
		m.applySessionOpened(msg)
	case transcriptSettledMsg:
		return m, m.settleTranscript(msg)
	case transcriptMsg:
		m.applyTranscript(msg)
	}
	return m, nil
}

// updateTick takes the clock's ticks: the full and agent refreshes, the
// repaint, the title ticker and the header mark.
func (m *Model) updateTick(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case fullTickMsg:
		return m, m.fullTick()

	case agentTickMsg:
		return m, tea.Batch(m.refreshAgents(), tick(AgentInterval, func(t time.Time) tea.Msg { return agentTickMsg(t) }))

	case frameTickMsg:
		return m, m.frameTick()

	case tickerTickMsg:
		m.tickerPending = false
		m.tickerOffset++
		return m, nil

	case markTickMsg:
		m.markPhase++
		return m, tick(MarkInterval, func(t time.Time) tea.Msg { return markTickMsg(t) })
	}

	return m, nil
}

// applyWave takes a wave read into the model, and on the sessions tab re-reads
// the pane the read may have moved.
func (m *Model) applyWave(msg waveMsg) tea.Cmd {
	// A failed read leaves the last launches standing rather than blanking
	// the screen: the history is still true, and what changed is that
	// cappy could not re-read it.
	// A read that did not ask the run log — the cockpit's — leaves the
	// launches as they were.
	if msg.launchesRead || msg.err != nil {
		m.waveErr = msg.err
	}
	if msg.launchesRead && msg.err == nil {
		m.launches, m.launchesRead = msg.launches, true
	}
	if msg.paced {
		m.pacing, m.paced = msg.pacing, true
		m.burn.Known, m.burn.Ratio, m.burnRead = msg.pacing.BurnKnown, msg.pacing.BurnRatio, true
		if m.burn.Known {
			m.keepBurn(m.burn.Ratio)
		}
	}
	if msg.chainRead {
		m.chain, m.chainRead = msg.chain, true
	}
	if m.screen != screenSessions {
		return nil
	}
	// The list the pane is about may have moved under it — a launch that
	// ended since the last read is a new newest row — so the pane is
	// re-read rather than left describing whatever now sits at that index.
	m.clampRuns()
	return m.readTranscript()
}

// fullTick is the slow tick: the board's collection, the header's readings,
// and the reads the open tab rides on it.
func (m *Model) fullTick() tea.Cmd {
	// The wave rides the slow tick, and only while it is the screen being
	// looked at. Reading it costs a pass over the run log and a request to
	// each subscription's usage endpoint, and a dashboard that spent a
	// vendor round trip every thirty seconds for a screen nobody has
	// opened would be paying for a number nobody is reading.
	// The header's burn and task count ride it on every tab: both are
	// this machine's own files, and neither asks a vendor.
	cmds := []tea.Cmd{m.collect(), tick(FullInterval, func(t time.Time) tea.Msg { return fullTickMsg(t) }), m.readBurn(), m.readWorker()}
	if m.screen != screenTasks && m.screen != screenCockpit {
		cmds = append(cmds, m.refreshLibrary())
	}
	if m.screen == screenSessions {
		cmds = append(cmds, m.refreshWave())
	}
	if m.screen == screenTasks {
		cmds = append(cmds, m.refreshTasksTab())
	}
	if m.screen == screenPlan {
		cmds = append(cmds, m.refreshLoop())
	}
	if m.screen == screenCockpit {
		cmds = append(cmds, m.refreshCockpit())
	}
	if m.screen == screenQuota {
		cmds = append(cmds, m.refreshQuota())
	}
	return tea.Batch(cmds...)
}

// frameTick advances the frame and re-ranks the board, tailing the log
// tab's file while it is the screen.
func (m *Model) frameTick() tea.Cmd {
	m.frame++
	m.readWatch()
	// Bands move as time passes — a live agent becomes a recent one — so
	// the ordering is rebuilt, not just repainted.
	m.rebuild()
	next := tick(FrameInterval, func(t time.Time) tea.Msg { return frameTickMsg(t) })
	if m.screen == screenLog {
		// The log tab tails on the frame's tick, so a record appears
		// within a second of being written and nobody presses a key.
		return tea.Batch(next, m.tailLog())
	}
	return next
}

// applyAgents re-attaches the fast source's result to the board the model
// already holds, and refreshes the agent source's own freshness stamp so the
// header does not claim data is older than it is.
func (m *Model) applyAgents(byRoot map[string][]domain.AgentSession) {
	for i := range m.board.Repos {
		for j := range m.board.Repos[i].Branches {
			branch := &m.board.Repos[i].Branches[j]
			if branch.Worktree == nil {
				continue
			}
			branch.Agents = byRoot[branch.Worktree.Path]
		}
	}
	m.board.SetSource(domain.SourceState{Name: domain.SourceAgents, RefreshedAt: m.now()})
}

// handleClick routes a click by the frame's Hit, through theme.Mouse: a tab
// in the bar switches screen; on the repos tab a band chip in the stats slot
// narrows the board to that band — a click on the band already showing clears
// the narrowing — and a badge on the pane's last row goes where it says; on
// the tasks tab a button in the controls row (theme.RegionControls) acts; on
// the cockpit a name on the local-work line selects that repository on the
// repos tab.
//
// A chip click sets m.view.filter, which is the field the f key cycles — one
// filter state, so a click and a keystroke can never leave the board narrowed
// one way and saying it is narrowed another. Everything a click can select,
// esc and f already back out of.
//
// Nothing is clickable while the board is asking, finding or holding a form
// open: a tab switched under an open question would leave y answering about a
// row the operator can no longer see.
func (m *Model) handleClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if m.filtering || m.confirming.open() || m.form.open || m.hotkeys.open || m.scheduling.open || m.answering.open {
		return m, nil
	}
	var model tea.Model = m
	var cmd tea.Cmd
	mouse := msg.Mouse()
	theme.Mouse{Focus: func(hit theme.Hit) {
		model, cmd = m.clickRegion(hit, mouse.X, mouse.Y)
	}}.Route(m.screenFrame(), msg)
	return model, cmd
}

// regionTranscript is the sessions tab's transcript: the content slot right
// of the list's divider, which the frame knows only as content.
const regionTranscript theme.Region = "transcript"

// regionSummary is the tasks tab's column right of its list, whose wheel
// scrolls the summary.
const regionSummary theme.Region = "summary"

// handleWheel scrolls the pane under the pointer, whichever has focus: on the
// sessions tab the list moves its selection and the transcript scrolls; on
// the tasks tab the list moves its selection and the column right of it the
// summary; on the plan tab PLAN scrolls,
// wherever the pointer is; on the quota
// tab the board scrolls; on the repos tab the list moves. Nothing
// scrolls under a question or a form, for handleClick's reason.
func (m *Model) handleWheel(msg tea.MouseWheelMsg) (tea.Model, tea.Cmd) {
	if m.filtering || m.confirming.open() || m.form.open || m.hotkeys.open || m.scheduling.open || m.answering.open || m.helping {
		return m, nil
	}
	f := m.screenFrame()
	paneX := m.geometry().content.Min.X + m.runsListWidth() + 1
	hit := theme.HitFunc(func(x, y int) theme.Hit {
		h := f.Hit(x, y)
		if h.Region == theme.RegionContent && m.screen == screenSessions && m.previewing() && x >= paneX {
			h.Region = regionTranscript
		}
		if width, side := m.libraryLayout(); h.Region == theme.RegionContent && m.screen == screenTasks && side > 0 &&
			x >= m.geometry().content.Min.X+width+len(libraryGutter) {
			h.Region = regionSummary
		}
		return h
	})
	var cmd tea.Cmd
	scroll := map[theme.Region]func(int){}
	switch m.screen {
	case screenSessions:
		scroll[theme.RegionContent] = func(d int) { cmd = m.moveRuns(d) }
		scroll[regionTranscript] = m.scrollPane
	case screenTasks:
		scroll[theme.RegionContent] = m.scrollLibrary
		scroll[regionSummary] = m.scrollSummary
	case screenPlan:
		scroll[theme.RegionContent] = m.scrollPlan
	case screenQuota:
		scroll[theme.RegionContent] = m.scrollQuota
	case screenLog:
		scroll[theme.RegionContent] = m.scrollLog
	case screenBoard:
		scroll[theme.RegionContent] = m.move
	}
	theme.Mouse{Scroll: scroll}.Route(hit, msg)
	return m, cmd
}

// clickRegion acts on a click at (x, y), which the frame's Hit put in hit.
func (m *Model) clickRegion(hit theme.Hit, x, y int) (tea.Model, tea.Cmd) {
	switch {
	case hit.Region == theme.RegionTabs && hit.Index >= 0 && hit.Index < len(tabs):
		return m, m.switchTo(tabs[hit.Index].screen)
	case hit.Region == theme.RegionIndicators:
		m.pressPacing(x)
	case hit.Region == theme.RegionTitleBadge:
		m.pressWorker(x)
	case m.screen == screenTasks && hit.Region == theme.RegionControls:
		m.pressControl(x)
	case m.screen == screenTasks && hit.Region == theme.RegionContent && m.scheduleView:
		m.clickSchedule(x, y)
	case m.screen == screenTasks && hit.Region == theme.RegionContent:
		m.clickTask(x, y)
	case m.screen == screenTasks && hit.Region == theme.RegionQuickview && y == m.geometry().quick.Min.Y:
		m.pressPreview(x - m.geometry().quick.Min.X)
	case m.screen == screenCockpit && hit.Region == theme.RegionContent:
		return m, m.clickLocalWork(x, y)
	case m.screen == screenSessions && hit.Region == theme.RegionContent && y == m.geometry().content.Min.Y:
		return m, m.pressOpenBadge(x)
	case m.screen == screenSessions && hit.Region == theme.RegionContent:
		return m, m.clickSession(x, y)
	case m.screen != screenBoard:
	case hit.Region == theme.RegionQuickview && y == m.badgeLineY():
		return m.clickBadge(x)
	case hit.Region == theme.RegionControls:
		for _, c := range m.chips(m.controlCol(), m.width) {
			if x < c.col || x >= c.col+c.width {
				continue
			}
			filter := filterForBand(c.band)
			if m.view.filter == filter {
				filter = defaultFilter
			}
			m.view.filter = filter
			m.rebuild()
			break
		}
	}
	return m, nil
}

// clickBadge acts on the pane badge under column x: a pull request opens as o
// opens it, a session is opened as e opens it, a directory gets a shell as
// enter gives one, and, with no focus port wired, a command ends the board on
// that line.
func (m *Model) clickBadge(x int) (tea.Model, tea.Cmd) {
	for _, b := range m.badges() {
		if x < b.col || x >= b.col+b.width {
			continue
		}
		if b.url != "" {
			if err := m.open(b.url); err != nil {
				m.err = err
			}
			return m, nil
		}
		if b.open {
			return m, m.openSession()
		}
		if b.dir != "" && m.opener != nil {
			return m, m.openDirAt(b.dir)
		}
		m.copied = b.line
		return m, tea.Quit
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if next, cmd, ok := m.handleOverlayKey(msg, key); ok {
		return next, cmd
	}
	// Whatever the key turns out to do, the board has stopped describing the
	// last thing it started.
	m.notice = ""
	if next, cmd, ok := m.handleFocusedInputKey(msg, key); ok {
		return next, cmd
	}
	if cmd, ok := m.handleTabKey(key); ok {
		return m, cmd
	}
	if m.handleGlobalKey(key) {
		return m, nil
	}
	if next, cmd, ok := m.handleScreenKey(key); ok {
		return next, cmd
	}
	return m.handleBoardKey(key)
}

// handleOverlayKey routes a key to whichever overlay is open. While a
// question, a form or a find is open nothing switches tab, because y would
// answer about a row nobody can see.
func (m *Model) handleOverlayKey(msg tea.KeyPressMsg, key string) (tea.Model, tea.Cmd, bool) {
	var next tea.Model
	var cmd tea.Cmd
	switch {
	case m.filtering:
		next, cmd = m.handleFilterKey(msg, key)
	case m.confirming.open():
		next, cmd = m.handleConfirmKey(key)
	case m.form.open:
		next, cmd = m.handleFormKey(msg, key)
	case m.scheduling.open:
		next, cmd = m.handleScheduleKey(msg, key)
	case m.hotkeys.open:
		next, cmd = m.handleHotkeyKey(msg, key)
	case m.answering.open:
		next, cmd = m.handleAnswerKey(msg, key)
	default:
		return m, nil, false
	}
	return next, cmd, true
}

// handleFocusedInputKey gives a key to a tab's text input that has focus.
//
// Every shortcut on every tab is lowercase save the tasks tab's S, schedule
// moved off s when s became start, and no letter changes screen:
// tab, shift+tab and the digits do, answered before any tab's own
// keymap can shadow them. That is how w stays cutting a worktree while the
// wave, which W used to open, is the sessions tab. Review is v and the desk
// key form is b, for bind, because r was already refresh. See tabs.go.
// The one exception is the tasks tab's find field, which takes the digits
// as text while it has focus and leaves tab and shift+tab alone; the sessions
// tab's filter line takes every key but tab and shift+tab while it has focus,
// for the find field's reason.
func (m *Model) handleFocusedInputKey(msg tea.KeyPressMsg, key string) (tea.Model, tea.Cmd, bool) {
	if key == "tab" || key == "shift+tab" {
		return m, nil, false
	}
	if m.screen == screenTasks && !m.taskListFocus {
		next, cmd := m.handleTaskFindKey(msg, key)
		return next, cmd, true
	}
	if m.screen == screenSessions && m.runFilter.focused {
		next, cmd := m.handleRunFilterKey(msg, key)
		return next, cmd, true
	}
	return m, nil, false
}

// handleGlobalKey answers the keys every tab shares, for the reason the tab
// keys are: a text input or a modal has already taken them above.
func (m *Model) handleGlobalKey(key string) bool {
	switch key {
	case "/":
		// / is find on every tab, and a tab with none says so rather than
		// swallowing the key: the repos, tasks and sessions tabs answer it
		// themselves.
		if m.screen == screenBoard || m.screen == screenTasks || m.screen == screenSessions {
			return false
		}
		m.notice = "the " + m.tabName() + " tab has no find"
	case "n":
		// n writes a task down, or a schedule on the tasks tab's schedules.
		if m.screen == screenTasks && m.scheduleView {
			m.openNewSchedule()
		} else {
			m.openTaskForm()
		}
	case "m":
		// m is n's scratch pad, many tasks at once.
		m.openScratchPad()
	case "u":
		// u is the header's pacing button.
		m.askToPace()
	case "W":
		// W is the header's worker button.
		m.askToSwitchWorker()
	default:
		return false
	}
	return true
}

// handleScreenKey hands a key to every tab's own keymap but the repos tab's.
func (m *Model) handleScreenKey(key string) (tea.Model, tea.Cmd, bool) {
	var next tea.Model
	var cmd tea.Cmd
	switch m.screen {
	case screenCockpit:
		next, cmd = m.handleCockpitKey(key)
	case screenSessions:
		next, cmd = m.handleSessionsKey(key)
	case screenTasks:
		if m.scheduleView {
			next, cmd = m.handleScheduleViewKey(key)
		} else {
			next, cmd = m.handleLibraryKey(key)
		}
	case screenPlan:
		next, cmd = m.handlePlanTabKey(key)
	case screenLog:
		next, cmd = m.handleLogKey(key)
	case screenQuota:
		next, cmd = m.handleQuotaKey(key)
	default:
		return m, nil, false
	}
	return next, cmd, true
}

// handleBoardKey is the repos tab's keymap.
func (m *Model) handleBoardKey(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "q":
		return m, tea.Quit
	case "?":
		m.helping = !m.helping
	case "esc":
		// One escape backs out of whichever narrowing is in force, innermost
		// first, so the operator never has to remember which one they set.
		switch {
		case m.helping:
			m.helping = false
		case m.view.query != "":
			m.view.query = ""
			m.rebuild()
		case m.view.filter != defaultFilter:
			m.view.filter = defaultFilter
			m.rebuild()
		}
	case "down":
		m.move(1)
	case "up":
		m.move(-1)
	case "pgdown", "ctrl+f":
		m.move(m.listHeight())
	case "pgup", "ctrl+b":
		m.move(-m.listHeight())
	case "g", "home":
		m.cursor = 0
		m.clampCursor()
	case "end":
		m.cursor = len(m.rows) - 1
		m.clampCursor()
	case "/":
		m.filtering = true
	case "f":
		m.view.filter = m.view.filter.next()
		m.rebuild()
	case "s":
		m.view.sort = m.view.sort.next()
		m.rebuild()
	case "a":
		// Everything, or back to what needs you: the one filter somebody
		// reaches for often enough to earn a key of its own rather than a
		// stop on f's cycle.
		if m.view.filter == showAll {
			m.view.filter = defaultFilter
		} else {
			m.view.filter = showAll
		}
		m.rebuild()
	case "r":
		return m, m.collect()
	case "o":
		m.openSelected()
	case "w":
		return m.createWorktree()
	case "x":
		m.askToRemove()
	case "p":
		m.askToPrune()
	case "v":
		m.askToReview()
	case "t":
		m.askToStopPoller()
	case "b":
		m.openHotkeyForm()
	case "e":
		return m, m.openSession()
	case "enter":
		return m, m.openDir()
	}

	return m, nil
}

// createWorktree cuts a worktree for a branch that exists here only as a ref,
// and then ends the board on it — the path is the command's result, and a
// shell function cds into it. A branch already checked out somewhere is
// enter's case, not this one, and a board
// wired without a creator has nothing to offer at all.
//
// A failure is surfaced rather than fatal. It lands in m.err, which the footer
// already draws, so a branch git refuses to check out twice, or a .worktrees
// directory that cannot be written, leaves the board standing and the operator
// able to press w again once the cause is gone.
//
// The creation runs on the update loop rather than as a command, and that is
// the deliberate half: a checkout the board kept refreshing underneath would
// finish against a row that had moved, and the very next thing this does on
// success is quit.
func (m *Model) createWorktree() (tea.Model, tea.Cmd) {
	row, ok := m.selected()
	if !ok || !m.cutsWorktree(row) {
		return m, nil
	}

	path, err := m.creator.Create(context.Background(), row.repo.Path, row.branch.Name)
	if err != nil {
		m.err = err
		return m, nil
	}
	m.chosen = path
	return m, tea.Quit
}

// questionKind is which of the board's two asking keys is waiting for an
// answer. Both ask before they act, and neither may act while the other is
// asking.
type questionKind int

const (
	noQuestion questionKind = iota
	removeWorktree
	reviewPullRequest
	bindHotkey
	pruneWorktrees
	stopPoller
	scheduleTask
	unscheduleTask
	deleteTask
	startTask
	getOverview
	dismissQuestion
	changePacing
	switchWorker
)

// question is what the board is asking, held as the thing being asked about
// rather than as a flag: the whole of a confirmation is that the operator
// reads what is named in it before answering, and the answer is checked back
// against the row so a board that moved underneath the question acts on
// nothing.
type question struct {
	kind questionKind
	// path is the worktree removeWorktree would remove.
	path string
	// number is the pull request reviewPullRequest would review, or the
	// pid stopPoller would stop.
	number int
	// changePacing's offer is number, as a pacingOffer, and the length of
	// hold typed into an open loop's question is chord.
	// target and chord are what bindHotkey would store; an empty chord clears.
	// scheduleTask stores chord as target's when, and unscheduleTask removes
	// target's, and deleteTask forgets the saved task target, startTask
	// launches it. dismissQuestion
	// dismisses the question target, whose words are chord. pruneWorktrees
	// names its repository as target, switchWorker the worker it sends to.
	target, chord string
	// prune is every tree pruneWorktrees would remove, named in full.
	prune []pruneTarget
}

func (q question) open() bool { return q.kind != noQuestion }

// ask is the modal's wording: the question, and how it is answered. Every
// question is answered the same way and says so, because a board that asked
// one question one way and the other another is a board where a habit gets
// something deleted.
func (q question) ask() (question, answer string) {
	const cancels = " · any other key cancels"
	switch {
	case q.kind == reviewPullRequest:
		return fmt.Sprintf("review #%d?", q.number), "y starts an agent on it" + cancels
	case q.kind == getOverview:
		return "get an overview?", "y starts claude on the work" + cancels
	case q.kind == bindHotkey && q.chord == "":
		return "clear " + q.target + "'s key?", "y clears it" + cancels
	case q.kind == bindHotkey:
		return "bind " + q.target + " to " + q.chord + "?", "y stores it" + cancels
	case q.kind == stopPoller:
		return fmt.Sprintf("stop pid %d, polling chat?", q.number), "y stops it" + cancels
	case q.kind == scheduleTask:
		return fmt.Sprintf("schedule %s on %q?", q.target, q.chord), "y stores it" + cancels
	case q.kind == unscheduleTask:
		return "unschedule " + q.target + "?", "y removes it" + cancels
	case q.kind == deleteTask:
		return "delete " + q.target + "?", "y forgets it" + cancels
	case q.kind == startTask:
		return "start " + q.target + " now?", "y launches it on the worker, outside the loop" + cancels
	case q.kind == pruneWorktrees:
		return fmt.Sprintf("prune these %d in %s?", len(q.prune), q.target), "y removes them" + cancels
	case q.kind == dismissQuestion:
		return fmt.Sprintf("dismiss %q?", q.chord), "y dismisses it, resuming nothing" + cancels
	case q.kind == changePacing && pacingOffer(q.number) == offerStopBoost:
		return "stop the loop's boost?", "y ends it in the pacing files" + cancels
	case q.kind == changePacing && pacingOffer(q.number) == offerLiftHold && q.target != "":
		return fmt.Sprintf("lift the loop's hold (%s)?", q.target), "y clears it in the pacing files" + cancels
	case q.kind == changePacing && pacingOffer(q.number) == offerLiftHold:
		return "lift the loop's hold?", "y clears it in the pacing files" + cancels
	case q.kind == changePacing && q.chord != "":
		return "hold the loop for " + q.chord + "?", "y writes the hold in the pacing files" + cancels
	case q.kind == changePacing:
		return "start a boost?", "y opens the loop's boost window in the pacing files · or type minutes (or 2h) to hold" + cancels
	case q.kind == switchWorker:
		return "send to " + q.target + "?", "y moves where this desk sends — no worker stops, no work moves" + cancels
	}
	return "remove " + q.path + "?", "y removes it" + cancels
}

// askToRemove opens the confirmation for the selected row's worktree, and is
// the whole of what the first keystroke does — nothing is deleted here.
//
// A row the rule refuses is not silence: the refusal names the branch and the
// reason, in the footer m.err already draws, because a key that does nothing on
// a row the operator thought it applied to teaches them the key is broken.
func (m *Model) askToRemove() {
	row, ok := m.selected()
	if !ok || m.remover == nil || row.repo == nil || row.branch == nil {
		return
	}
	if err := domain.RemovableWorktree(*row.repo, *row.branch, row.band); err != nil {
		m.err = err
		return
	}
	m.err = nil
	m.confirming = question{kind: removeWorktree, path: row.branch.Worktree.Path}
}

// askToReview opens the confirmation for the selected row's pull request, and
// is the whole of what the first keystroke does — nothing is launched here.
//
// It applies wherever a row carries a pull request, which is o's rule and not
// a narrower one: a review waiting on the operator is the same work whether
// the branch happens to be checked out on this machine or not, and a key that
// meant something only on the rows with no local branch would be a key that
// does nothing on the operator's own. Declining is the same exit 3 as x's.
func (m *Model) askToReview() {
	row, ok := m.selected()
	if !ok || m.reviewer == nil || row.repo == nil {
		return
	}
	pr := rowPullRequestOf(row)
	if pr == nil {
		return
	}
	m.err = nil
	m.confirming = question{kind: reviewPullRequest, number: pr.Number}
}

// rowPullRequestOf is the pull request a row is about, from either of the two
// places one can sit: the row's own, or the row's branch's.
func rowPullRequestOf(r row) *domain.PullRequest {
	switch {
	case r.pr != nil:
		return r.pr
	case r.branch != nil:
		return r.branch.PR
	default:
		return nil
	}
}

// handleConfirmKey is the second act of whichever question is open. y goes
// ahead; every other key declines, because the safe answer is the one a
// mistyped keystroke gives.
//
// Both acts run on the update loop rather than as a command, for the reason
// the creation does: a board refreshing underneath would finish against a row
// that had moved. A failure lands in the footer and the board stands — a
// dashboard that crashes out on a failed removal loses the rows that explain
// why it failed.
func (m *Model) handleConfirmKey(key string) (tea.Model, tea.Cmd) {
	asked := m.confirming
	m.confirming = question{}
	if m.typeHold(asked, key) {
		return m, nil
	}

	if key != "y" {
		m.declined = true
		m.scheduling = scheduleForm{}
		if asked.kind == getOverview {
			m.notice = "overview declined — nothing was started"
		}
		if asked.kind == changePacing {
			m.notice = "declined — the pacing files are untouched"
		}
		if asked.kind == switchWorker {
			m.notice = "declined — the desk still sends to " + m.worker.Active
		}
		return m, nil
	}

	switch asked.kind {
	case reviewPullRequest:
		return m.review(asked.number)
	case getOverview:
		return m.startOverview()
	case bindHotkey:
		return m.bind(asked.target, asked.chord)
	case pruneWorktrees:
		return m.prune(asked.prune)
	case scheduleTask, unscheduleTask:
		return m.storeSchedule(asked)
	case deleteTask:
		return m.actOnSelected(asked.target, "deleted", m.taskDeleter.DeleteTask)
	case startTask:
		return m.actOnSelected(asked.target, "started", m.taskStarter.StartTask)
	case dismissQuestion:
		return m.dismiss(asked.target)
	case changePacing:
		return m.changePace(pacingOffer(asked.number), asked.chord)
	case switchWorker:
		return m.switchWorkerTo(asked.target)
	case stopPoller:
		model, err := m.stopPollerAnswered(asked.number)
		m.err = err
		return model, nil
	}
	return m.remove(asked.path)
}

func (m *Model) remove(path string) (tea.Model, tea.Cmd) {
	row, ok := m.selected()
	if !ok || row.repo == nil || row.branch == nil || row.branch.Worktree == nil ||
		row.branch.Worktree.Path != path {
		// The row moved out from under the question between the two acts, so
		// the path the operator read is not the one that would be removed.
		m.err = fmt.Errorf("tui: %s is no longer the selected worktree; nothing was removed", path)
		return m, nil
	}

	if err := m.remover.Remove(context.Background(), row.repo.Path, path); err != nil {
		m.err = err
		return m, nil
	}
	m.declined = false
	m.err = nil
	return m, m.collect()
}

// review starts the agent and leaves the board standing, which is the whole
// difference between this key and w: a review is work somebody else's process
// does over minutes, so there is nothing to hand the shell and no reason to
// stop drawing the rest of the workspace while it runs.
//
// The board never says the review finished. It cannot — it does not hold the
// process — and the run log is where a launch nobody watched is read from.
func (m *Model) review(number int) (tea.Model, tea.Cmd) {
	row, ok := m.selected()
	pr := rowPullRequestOf(row)
	if !ok || row.repo == nil || pr == nil || pr.Number != number {
		// The row moved out from under the question, so the pull request the
		// operator read is not the one that would be reviewed.
		m.err = fmt.Errorf("tui: #%d is no longer the selected pull request; nothing was started", number)
		return m, nil
	}

	if err := m.reviewer.Review(row.repo.Path, *pr); err != nil {
		m.err = err
		return m, nil
	}
	m.declined = false
	m.err = nil
	m.notice = fmt.Sprintf("reviewing #%d — the launch is in the run log", pr.Number)
	return m, nil
}

func (m *Model) handleFilterKey(msg tea.KeyPressMsg, key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc":
		m.filtering = false
		m.view.query = ""
		m.rebuild()
	case "enter":
		m.filtering = false
	case "backspace":
		if q := []rune(m.view.query); len(q) > 0 {
			m.view.query = string(q[:len(q)-1])
			m.rebuild()
		}
	case "ctrl+u":
		m.view.query = ""
		m.rebuild()
	default:
		// Text is non-empty only for keys that produced printable characters,
		// which is exactly the set that belongs in a query.
		if text := msg.Key().Text; text != "" {
			m.view.query += text
			m.rebuild()
		}
	}
	return m, nil
}

// openSelected opens the selected row's pull request. A row without one is
// not an error worth interrupting the board for; there is simply nothing to
// open.
func (m *Model) openSelected() {
	row, ok := m.selected()
	if !ok {
		return
	}
	target := newPRTarget(row)
	if target == "" {
		return
	}
	if err := m.open(target); err != nil {
		m.err = err
	}
}

// newPRTarget is GitHub's page for opening a pull request from the row's
// branch, and o's whole rule: a branch with no pull request, pushed to an
// upstream that is still there, in a repository on GitHub. A row that already
// has a pull request is the pane's badge's, so o is offered nowhere it would
// open a second page for the same work. Empty where o does nothing.
func newPRTarget(row row) string {
	b, repo := row.branch, row.repo
	if row.kind != rowBranch || b == nil || repo == nil || b.PR != nil || b.IsDefault || b.Merged ||
		b.Upstream == nil || b.Upstream.Gone || repo.Remote == nil || repo.Remote.Owner == "" || repo.Remote.Name == "" {
		return ""
	}
	// The upstream's ref is remote/branch; the head GitHub compares is the
	// branch as the remote names it, which need not be the local name.
	_, head, ok := strings.Cut(b.Upstream.Ref, "/")
	if !ok || head == "" {
		return ""
	}
	segments := strings.Split(head, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return "https://github.com/" + repo.Remote.Owner + "/" + repo.Remote.Name + "/compare/" + strings.Join(segments, "/") + "?expand=1"
}

// cutsWorktree says w would act on the row: a branch with no worktree, on a
// board wired to cut one.
func (m *Model) cutsWorktree(row row) bool {
	return m.creator != nil && row.repo != nil && row.branch != nil && row.branch.Worktree == nil
}

// selectedPR is the pull request a row is about: its own, or its branch's.
// It is the pane's badge's rule.
func selectedPR(row row) *domain.PullRequest {
	switch {
	case row.pr != nil:
		return row.pr
	case row.branch != nil:
		return row.branch.PR
	}
	return nil
}

// rebuild recomputes the row list and keeps the cursor on something real.
func (m *Model) rebuild() {
	previous, hadSelection := m.selected()

	m.rows = grouped(build(&m.board, m.view, m.now(), m.policy), m.view)

	// The cursor follows the row it was on across a refresh or a re-sort. A
	// board that reorders under a fixed cursor index is a board that opens the
	// wrong pull request.
	if hadSelection {
		for i, r := range m.rows {
			if sameRow(previous, r) {
				m.cursor = i
				m.clampCursor()
				return
			}
		}
	}
	m.clampCursor()
}

func sameRow(a, b row) bool {
	if a.kind != b.kind || a.repo == nil || b.repo == nil || a.repo.Slug() != b.repo.Slug() {
		return false
	}
	if a.pr != nil || b.pr != nil {
		return a.pr != nil && b.pr != nil && a.pr.Number == b.pr.Number
	}
	if a.branch == nil || b.branch == nil {
		return a.branch == nil && b.branch == nil
	}
	return a.branch.Name == b.branch.Name
}

func (m *Model) move(delta int) {
	if len(m.rows) == 0 {
		return
	}

	m.cursor = max(0, min(m.cursor+delta, len(m.rows)-1))
	// Upwards onto a heading is the row above it, the last of the group before.
	if delta < 0 && m.cursor > 0 && m.rows[m.cursor].kind == rowHeading {
		m.cursor--
	}
	m.clampCursor()
}

// clampCursor keeps the cursor on the rows, and off a heading onto the first
// row under it; theme's list pages around it. A group is never empty, so the
// row after a heading is always one the cursor may hold.
func (m *Model) clampCursor() {
	m.cursor = max(0, min(m.cursor, len(m.rows)-1))
	if m.cursor < len(m.rows)-1 && m.rows[m.cursor].kind == rowHeading {
		m.cursor++
	}
}

func (m *Model) selected() (row, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rows) || m.rows[m.cursor].kind == rowHeading {
		return row{}, false
	}
	return m.rows[m.cursor], true
}
