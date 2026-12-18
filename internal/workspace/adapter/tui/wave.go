package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// The wave: what `cappy launch`'s sessions tab knows about agents running
// now, and the pacing in its header. The list it feeds is runs.go's.
//
// It answers one question the board cannot, because the board is organised by
// repository and a wave is not: what is this machine spending its agents on
// right now, and — when it is spending none — why. The two halves of that
// answer come from two different kinds of evidence, and the screen keeps them
// apart rather than merging them into one list of "launches", because they are
// not equally knowable:
//
//   - A launch that has ENDED is a run record. One launch writes exactly one
//     run, at the moment it ends, so the run log is the complete and exact
//     account of every launch that is over: how long it took, what branch it
//     was on, whether it ended badly, and what it opened where the launcher
//     recorded one.
//   - A launch that is STILL GOING has no run record at all, and cannot have
//     one — that is the same rule read from the other side. So a running
//     launch is reported from what the board already measures: a live agent
//     session, pid-checked, on a branch. That is evidence of an agent working,
//     not of the launch's own clock, so this half says when the session last
//     wrote and never how long it has been running. Inventing a start time for
//     it would be the one thing the run log exists to prevent.
//
// Over both, in the header, sits the pacing: the cap the next wave may run to
// and the burn it was narrowed by. It is on this tab because a machine running no agents is the state
// an operator most wants explained, and "0 running" on its own explains
// nothing — the cap's reason is the explanation.

// Launch is one agent launch the run log recorded. It is this package's own
// value rather than the run log's: a driving adapter declares the shape it
// needs and the composition root converts, so nothing here imports another
// context.
//
// Summary is the invocation line as the log holds it, which is also where a
// launch says what it was for: the work loop's three scheduled passes name
// their own agent definition in it, so an audit and an integration are
// distinguishable here. No launch carries a lane; see the note at the
// catalogue's wave row for why that is a decision rather than an omission this
// screen could fix.
type Launch struct {
	Summary     string
	Branch      string
	PullRequest string
	StartedAt   time.Time
	FinishedAt  time.Time
	// Failed is a launch whose run is a failed one — an agent that exited
	// badly, or one that never started. Both are outcomes and both are here.
	Failed bool

	// RepoPath is the working tree the launch ran in, off the same git ref
	// Branch comes from. It is what the agent-runs screen's transcript join is
	// made on, and it is empty for a launch whose working directory was not a
	// repository at all.
	RepoPath string
	// Session is the agent session the launch's run recorded, which joins it
	// to its transcript exactly where RepoPath and the window only infer.
	// Zero on a run that recorded none.
	Session agentlog.Identity

	// LoopPass is the work loop pass this launch was — the agent definition
	// `cappy-worker loop step` names in its About — and empty for every other launch.
	//
	// Empty is NOT "not the work loop". A wave's lanes carry no About at all,
	// deliberately, so a lane, a chat dispatch and a board review are one
	// silence between them. See the note at runsLine.
	LoopPass string

	// Skipped is whom the rotation passed over for this launch for a reason a
	// person must fix — "frank spend-capped" — and empty otherwise.
	Skipped string

	// Owner is the roster member the run was for: the run log's Member, else
	// the owner its launch was billed to, and empty for a run nobody was
	// named on.
	Owner string
}

// Ran is how long the launch took. Zero where the record cannot say, which a
// reader must draw as an absence rather than as an instant launch.
func (l Launch) Ran() time.Duration {
	if l.StartedAt.IsZero() || l.FinishedAt.Before(l.StartedAt) {
		return 0
	}
	return l.FinishedAt.Sub(l.StartedAt)
}

// Launches reads the agent launches the run log holds, newest first. Declared
// here beside its consumer; the store, the tool name it narrows by and how far
// back it reaches are the composition root's.
type Launches interface {
	AgentLaunches(ctx context.Context) ([]Launch, error)
}

// Pacing is what the next wave may run to, and what narrowed it. Both numbers
// are the ones `cappy-worker account show` draws, resolved by the composition root from
// the same readings, so the board and the quota screen cannot disagree.
//
// BurnKnown is false where nothing could be read, which is not an idle desk
// and must not be drawn as one.
type Pacing struct {
	Agents    int
	Reason    string
	BurnKnown bool
	BurnRatio float64
	Floor     Floor
}

// Floor is the 5-hour quota floor as workloop's Floored judged it: Share is
// the floor, Left the best 5-hour share the rotation has, Resets when that
// window refills, zero where no reading stated it. The zero value is a floor
// nothing could read, which is not an open one.
type Floor struct {
	Read, Held  bool
	Share, Left float64
	Resets      time.Time
}

// Pace reports that. Separate from Launches because the two fail apart: a run
// log that will not open costs the history and not the cap.
type Pace interface {
	Pacing(ctx context.Context) (Pacing, error)
}

// LoopPacing is the loop's pacing window as the composition root read it:
// workloop's Pacing, whose precedence already decided which window governs —
// a boost outranks a hold, a hold outranks the clock. Both zero is open.
type LoopPacing struct {
	Held time.Duration
	// HoldReason is why the governing hold was written, empty with none.
	HoldReason  string
	Boosted     time.Duration
	BoostAgents int
}

// ChainPhase is what the loop's chain is doing, in this package's own words.
// The zero value is unknown and never idle: a phase nothing wrote, one nobody
// could read and one whose process is gone say nothing about the loop.
type ChainPhase string

const (
	PhaseUnknown     ChainPhase = ""
	PhasePlanning    ChainPhase = "planning"
	PhaseWorking     ChainPhase = "working"
	PhaseSupervising ChainPhase = "supervising"
	PhaseIntegrating ChainPhase = "integrating"
	PhaseSleeping    ChainPhase = "sleeping"
	PhaseIdle        ChainPhase = "idle"
)

// LoopStep is the chain's phase and, for a sleep, when it ends; while it
// supervises, why its free slots are empty.
type LoopStep struct {
	Phase ChainPhase
	Until time.Time
	Slots LoopSlots
}

// SlotIdle is workloop's one leading reason a free slot is empty, in this
// package's own words. The zero value is unknown and draws nothing.
type SlotIdle string

const (
	SlotsUnknown     SlotIdle = ""
	SlotsIntegrating SlotIdle = "integrating"
	SlotsPlanning    SlotIdle = "planning"
	SlotsHeld        SlotIdle = "held"
	SlotsTripped     SlotIdle = "tripped"
	SlotsPlan        SlotIdle = "plan"
)

// LoopSlots is the supervisor's reading of its slots, and with SlotsPlan the
// last refill's counts of what it left, by reason, in the order they are said.
type LoopSlots struct {
	Idle    SlotIdle
	Running int
	// Cap is the last refill's; zero where none was read.
	Cap   int
	Exits int
	// Waiting is how many plan items wait on those exits' repositories.
	Waiting int
	Until   time.Time
	Detail  string
	Left    []LeftCount
	Closed  int
}

// LeftCount is how many plan items a refill left for one reason.
type LeftCount struct {
	Why string
	N   int
}

// Loop reports both. The phase has no error because an unreadable phase is
// already the unknown one; a pacing read that failed must be said, since drawn
// as open it would read as a loop free to plan.
type Loop interface {
	LoopPacing(ctx context.Context) (LoopPacing, error)
	LoopStep(ctx context.Context) LoopStep
}

// WithLoop wires the loop's pacing and phase into the sessions tab's header.
func WithLoop(loop Loop) Option {
	return func(m *Model) { m.chainSource = loop }
}

// WithLaunches and WithPace are what make the wave screen more than a screen
// saying nothing was wired. A board built without either — --frame, and every
// test that only renders the repository board — still has the screen, and it
// says which half is missing rather than drawing an empty list that looks like
// a quiet week.
func WithLaunches(launches Launches) Option {
	return func(m *Model) { m.launchSource = launches }
}

func WithPace(pace Pace) Option {
	return func(m *Model) { m.paceSource = pace }
}

// screen is which of the board's tabs is showing: see tabs.go.
type screen int

const (
	screenBoard screen = iota
	screenSessions
	screenTasks
	screenLog
	screenCockpit
	screenQuota
	screenPlan
)

// waveMsg carries one refresh of both halves. One message rather than two
// because they are drawn as one screen and a half-refreshed screen is a screen
// describing two moments.
type waveMsg struct {
	launches     []Launch
	launchesRead bool
	pacing       Pacing
	paced        bool
	err          error

	// chain is the pacing window and the chain's phase, where WithLoop is wired.
	chain     chainReading
	chainRead bool
}

// chainReading is one read of the loop: the pacing, or why it could not be
// read, and the phase.
type chainReading struct {
	pacing  LoopPacing
	pacedOK bool
	step    LoopStep
}

// refreshWave reads both sources off the renderer's goroutine. A source that
// is not wired contributes nothing and no error: its absence is drawn.
func (m *Model) refreshWave() tea.Cmd {
	return m.readWave(m.launchSource, m.paceSource, m.chainSource)
}

// readWave is that read over whichever of the sources are passed; the cockpit
// passes the loop alone.
func (m *Model) readWave(launches Launches, pace Pace, loop Loop) tea.Cmd {
	if launches == nil && pace == nil && loop == nil {
		return nil
	}
	return func() tea.Msg {
		msg := waveMsg{}
		if launches != nil {
			rows, err := launches.AgentLaunches(context.Background())
			msg.launches, msg.err, msg.launchesRead = rows, err, true
		}
		if loop != nil {
			pacing, err := loop.LoopPacing(context.Background())
			msg.chain = chainReading{pacing: pacing, pacedOK: err == nil, step: loop.LoopStep(context.Background())}
			msg.chainRead = true
		}
		if pace != nil {
			pacing, err := pace.Pacing(context.Background())
			if err != nil && msg.err == nil {
				msg.err = err
			}
			if err == nil {
				msg.pacing, msg.paced = pacing, true
			}
		}
		return msg
	}
}

// running is every live agent session the board is holding, as one row per
// session. It reads the board rather than a source of its own: the sessions
// are already collected, already pid-checked and already matched to a branch,
// and a second reader would be a second answer to "is this agent alive".
//
// A session cappy could not measure is deliberately not here. LivenessUnknown
// is "nothing could be read", and counting it as a running launch would be the
// board's oldest defect — a source that was not consulted reported as one that
// found something. The sessions tab lists it apart (sessions), and never
// counts it.
func (m *Model) running() []runningAgent {
	var live []runningAgent
	for _, agent := range m.sessions() {
		if agent.live == domain.LivenessRunning {
			live = append(live, agent)
		}
	}
	return live
}

// sessions is every board session that can be entered: those measured
// running, then those nothing could measure. A session measured as ended is
// the run log's to list, as a launch, and not here.
func (m *Model) sessions() []runningAgent {
	var live, unknown []runningAgent
	for i := range m.board.Repos {
		repo := &m.board.Repos[i]
		for j := range repo.Branches {
			branch := &repo.Branches[j]
			for _, agent := range branch.Agents {
				if agent.Live != domain.LivenessRunning && agent.Live != domain.LivenessUnknown {
					continue
				}
				row := runningAgent{
					repo:      repo,
					branch:    branch.Name,
					kind:      agent.Agent(),
					lastWrite: agent.LastWrite,
					live:      agent.Live,
					id:        agent.SessionID,
					dir:       agent.Dir,
					agent:     agent,
				}
				if row.dir == "" {
					row.dir = agent.Path
				}
				if branch.PR != nil {
					row.pullRequest = fmt.Sprintf("#%d", branch.PR.Number)
				}
				if agent.Live == domain.LivenessRunning {
					live = append(live, row)
				} else {
					unknown = append(unknown, row)
				}
			}
		}
	}
	return append(live, unknown...)
}

// runningAgent is one board session, which is as much as anything can say
// about a launch that is not over. id is the session's own id — the registry's
// for Claude — and dir where it was started, which is what its transcript is
// found by.
type runningAgent struct {
	repo        *domain.Repo
	branch      string
	kind        string
	lastWrite   time.Time
	pullRequest string
	live        domain.Liveness
	id          string
	dir         string
	// agent is the board's reading whole, which is what e hands the focus
	// port.
	agent domain.AgentSession
}

// waveHeight is how many rows the sessions tab has under the strip:
// everything but the header, the strip, the two rules and the footer.
func (m *Model) waveHeight() int { return m.contentHeight() }

// sessionStats is the sessions tab's controls row, after the phase: what
// the next wave may run to, the loop's pacing window, and the reason for the
// cap, because it is the longest and the first a narrow line cuts; then a
// floor nothing could read. A floor that held is the reason, and leads.
func (m *Model) sessionStats() string {
	if !m.paced {
		return m.parts.Muted(joinStats("no cap reading", m.loopPacing()))
	}
	parts := []string{m.loopPacing(), m.pacing.Reason, m.floorText()}
	if m.pacing.Floor.Held {
		// The floor outranks the burn, so it leads, and the burn's reason
		// would explain a cap nothing is running to.
		parts = []string{m.floorText(), m.loopPacing()}
	}
	return m.parts.Heading(fmt.Sprintf("%d agent(s)", m.pacing.Agents)) +
		m.parts.Muted(" · "+joinStats(parts...))
}

// floorText is the quota floor where it held or could not be read, and
// nothing where it was met: a floor that holds nothing back explains nothing.
func (m *Model) floorText() string {
	f := m.pacing.Floor
	switch {
	case !f.Read:
		return "floor unread"
	case !f.Held:
		return ""
	case f.Resets.IsZero():
		return fmt.Sprintf("5h %.0f%% < %.0f%% floor", f.Left*100, f.Share*100)
	}
	return fmt.Sprintf("5h %.0f%% < %.0f%% floor, resets %s", f.Left*100, f.Share*100,
		f.Resets.In(m.now().Location()).Format("15:04"))
}

// joinStats joins the non-empty parts.
func joinStats(parts ...string) string {
	kept := parts[:0]
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, " · ")
}

// loopPacing is the loop's window where the loop was read, and nothing where
// it was not: phaseText already says which.
func (m *Model) loopPacing() string {
	if m.chainSource == nil || !m.chainRead {
		return ""
	}
	return loopPacingText(m.chain)
}

// phaseText is the chain's phase, or why there is none.
func (m *Model) phaseText() string {
	switch {
	case m.chainSource == nil:
		return "loop not wired"
	case !m.chainRead:
		return "loop not read yet"
	}
	return m.loopPhaseText(m.chain.step)
}

func loopPacingText(r chainReading) string {
	switch {
	case !r.pacedOK:
		return "pacing unreadable"
	case r.pacing.Boosted > 0:
		return fmt.Sprintf("boosted for %s at %d agents", minutes(r.pacing.Boosted), r.pacing.BoostAgents)
	case r.pacing.Held > 0:
		return "held for " + minutes(r.pacing.Held)
	default:
		return "open"
	}
}

// loopPhaseText spells a phase. Anything the chain does not write is unknown,
// so a phase this package has no word for is never drawn as idle.
func (m *Model) loopPhaseText(step LoopStep) string {
	switch step.Phase {
	case PhasePlanning, PhaseIntegrating:
		return string(step.Phase)
	case PhaseIdle:
		return joinStats("idle", m.slotsText(step.Slots))
	case PhaseWorking:
		return "deciding whether there is work"
	case PhaseSupervising:
		return joinStats("supervisor running", m.slotsText(step.Slots))
	case PhaseSleeping:
		if step.Until.IsZero() {
			return "sleeping"
		}
		return "sleeping until " + step.Until.In(m.now().Location()).Format("15:04")
	default:
		return "phase unknown"
	}
}

// slotsText is how many run of the cap and the one reason the rest do not,
// nothing where the supervisor's reading is unknown.
func (m *Model) slotsText(s LoopSlots) string {
	clock := func(t time.Time) string { return t.In(m.now().Location()).Format("15:04") }
	var why string
	switch s.Idle {
	case SlotsIntegrating:
		why = fmt.Sprintf("%d wait on %d exit(s) integrating", s.Waiting, s.Exits)
		if !s.Until.IsZero() {
			why = fmt.Sprintf("%d wait on %d exit(s), integrating at %s", s.Waiting, s.Exits, clock(s.Until))
		}
	case SlotsPlanning:
		why = "planning"
	case SlotsHeld:
		why = "held"
		if !s.Until.IsZero() {
			why += " until " + clock(s.Until)
		}
		if s.Detail != "" {
			why += ": " + s.Detail
		}
	case SlotsTripped:
		why = "refills stopped: " + s.Detail
	case SlotsPlan:
		left := make([]string, 0, len(s.Left)+1)
		for _, c := range s.Left {
			left = append(left, fmt.Sprintf("%d %s", c.N, c.Why))
		}
		if s.Closed > 0 {
			left = append(left, fmt.Sprintf("%d closed", s.Closed))
		}
		why = "plan has nothing more to start"
		if len(left) > 0 {
			why = "plan left " + strings.Join(left, ", ")
		}
		if !s.Until.IsZero() {
			why += " · next refill " + clock(s.Until)
		}
	default:
		return ""
	}
	running := fmt.Sprintf("%d running", s.Running)
	if s.Cap > 0 {
		running = fmt.Sprintf("%d of %d running", s.Running, s.Cap)
	}
	return running + " · " + why
}

// minutes is a window in whole minutes, rounded up so a window with seconds
// left is never drawn as 0m.
func minutes(d time.Duration) string {
	return fmt.Sprintf("%dm", int((d+time.Minute-1)/time.Minute))
}

func (m *Model) waveNote(text string) string {
	return m.parts.Muted("  " + theme.Truncate(text, m.width-2))
}

// runningLine draws a board session in the repos tab's row shape: running or
// unknown, its repository, its branch and what the session is, and when it
// last wrote as the age. There is no duration, and that is the decision rather
// than a gap — see this file's opening comment. The badge is "running" only
// for a measured process; a session nobody measured is "unknown", never
// running.
func (m *Model) runningLine(agent runningAgent, cols columns) string {
	word, style := "running", m.parts.ToneStyle(theme.StatusInfo).Bold(true)
	if agent.live != domain.LivenessRunning {
		word, style = "unknown", m.parts.FaintStyle()
	}
	extra := agent.kind
	if agent.pullRequest != "" {
		extra += " → " + agent.pullRequest
	}
	return m.gridLine(m.gridCells(gridRow{
		word: word, badgeStyle: style,
		repo:   agent.repo,
		branch: branchName(agent.branch), branchStyle: m.parts.InkStyle(),
		extra: extra, age: agent.lastWrite,
	}, cols))
}

// branchName is the branch column's text. A launch on a detached HEAD has no
// branch, which is ordinary for a worktree an agent was handed, and it says so
// rather than leaving the column blank.
func branchName(branch string) string {
	if branch == "" {
		return "(detached)"
	}
	return branch
}

// prLabel shortens a pull request to its number. The log holds the URL, which
// is the right thing to record and the wrong thing to draw: a row is a line
// wide and a URL is most of one, so the number is what fits beside the branch
// and the invocation. A location that is not a numbered URL is drawn whole —
// it is not this screen's business to decide what else a launcher might open.
func prLabel(url string) string {
	if i := strings.LastIndex(url, "/"); i >= 0 && i+1 < len(url) {
		if tail := url[i+1:]; tail != "" && strings.IndexFunc(tail, func(r rune) bool { return r < '0' || r > '9' }) < 0 {
			return "#" + tail
		}
	}
	return url
}

// launchWhat trims the tool name off the front of the invocation summary. The
// screen is a list of agent launches, so "mario agent" on every row is a
// column of one repeated value in the width the rest of the line needs.
func launchWhat(summary string) string {
	return strings.TrimSpace(strings.TrimPrefix(summary, "mario agent"))
}
