package main

import (
	"context"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
	workloopadapter "github.com/morris-frank/cappy/internal/workloop/adapter"
	workloopapp "github.com/morris-frank/cappy/internal/workloop/app"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// The board's wave screen, bound to the two things it reads: the run log, and
// the same cap and burn readings `cappy-worker account show` draws and `cappy-worker loop start batch`
// decides on.
//
// Both are bound here rather than inside the dashboard for the reason every
// other source is: a UI declares what it needs and a composition root decides
// where that comes from. It is also what keeps the cap on this screen and the
// cap a wave actually runs to one fact — wavePace goes through the same
// domain.CapOf over the same two readings, so the number an operator reads
// while deciding whether to start a wave is the number the wave would use.

// waveLaunchLimit is how much of the run log the screen shows. The log is
// append-only and never pruned, and the question this screen answers is "what
// is this machine doing", not "what has it ever done" — `cappy-worker account runs` is the
// reader for that.
const waveLaunchLimit = 20

// waveLaunches is tui.Launches over the run log's agent launches.
type waveLaunches struct{ reader runlogapp.Reader }

func newWaveLaunches() (waveLaunches, error) {
	store, err := dataStore()
	if err != nil {
		return waveLaunches{}, err
	}
	return waveLaunches{reader: runstore.New(store)}, nil
}

// AgentLaunches narrows the log to launches and hands back the newest first.
//
// It narrows by agentrun's own tool constant rather than by a string here: the
// archive is indexed by that name, and a second spelling would answer for half
// of them.
func (w waveLaunches) AgentLaunches(ctx context.Context) ([]tui.Launch, error) {
	runs, err := w.reader.ListRuns(ctx)
	if err != nil {
		return nil, err
	}

	launches := make([]tui.Launch, 0, waveLaunchLimit)
	// ListRuns is chronological — a RunID is a UUIDv7 — so the newest are at
	// the end and the screen reads backwards from there.
	for i := len(runs) - 1; i >= 0 && len(launches) < waveLaunchLimit; i-- {
		run := runs[i]
		if run.Tool != agentrun.ToolAgentLaunch {
			continue
		}
		launches = append(launches, launchOf(run))
	}
	return launches, nil
}

// launchOf maps one run onto the row the screen draws.
//
// The branch and the pull request come off the first git ref rather than being
// searched for across all of them: a launch contributes the one working tree
// it ran in, and a run that ever carries more than one would be a capability
// this screen has not met yet.
func launchOf(run runlogdomain.Run) tui.Launch {
	launch := tui.Launch{
		Summary:    run.Invocation.Summary,
		StartedAt:  run.StartedAt,
		FinishedAt: run.FinishedAt,
		Failed:     run.Status == runlogdomain.RunStatusFailed,
		LoopPass:   loopPassOf(run.Launch),
		Session:    run.Session,
		Owner:      run.Member,
	}
	// A launch recorded before its facts were fields draws its summary whole,
	// whom it skipped unknown rather than parsed out of the prose.
	if run.Launch != nil {
		launch.Summary = launchLine(*run.Launch, false)
		launch.Skipped = run.Launch.Skipped
		// A lane has no member, only the task owner it was billed to.
		if launch.Owner == "" {
			launch.Owner = run.Launch.Owner
		}
	}
	if len(run.GitRefs) > 0 {
		launch.Branch = run.GitRefs[0].Branch
		launch.PullRequest = run.GitRefs[0].PullRequest
		launch.RepoPath = run.GitRefs[0].RepoPath
	}
	return launch
}

// wavePace is tui.Pace over the readings the wave itself is capped by.
//
// It reuses `cappy-worker loop start batch`'s own two ports rather than reading the
// subscriptions and the transcripts again, so the board cannot show one cap
// while a wave runs to another. burn and rotation are those ports, the
// rotation's zero value reading afresh.
type wavePace struct {
	burn     workloopapp.Pace
	rotation storedSubscriptions
}

func (w wavePace) Pacing(ctx context.Context) (tui.Pacing, error) {
	subs, err := w.rotation.Subscriptions(ctx)
	if err != nil {
		return tui.Pacing{}, err
	}
	burn, err := w.burn.Burn(ctx)
	if err != nil {
		return tui.Pacing{}, err
	}
	capacity := workloopdomain.CapOf(subs, burn)
	pacing := tui.Pacing{
		Agents:    capacity.Agents,
		Reason:    capacity.Reason,
		BurnKnown: burn.Known,
		BurnRatio: burn.Ratio,
	}
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		// The wave refuses to run on a config.toml it cannot read; the tab
		// draws the floor unread rather than guessing the default.
		return pacing, nil
	}
	floor := cfg.Loop.QuotaFloor
	if floor <= 0 {
		floor = workloopdomain.DefaultFloor
	}
	floored := workloopdomain.Floored(capacity, subs, floor)
	switch {
	case floored.Agents == 0:
		// CapOf never answers below one, so a zero is the floor's.
		pacing.Agents = 0
		pacing.Floor = tui.Floor{Read: true, Held: true, Share: floor}
		pacing.Floor.Left, pacing.Floor.Resets = floorWindow(ctx, subs)
	case floored.Reason == capacity.Reason:
		// Floored hands a met floor's capacity back untouched, and says
		// so in the reason where the floor could not be read.
		pacing.Floor = tui.Floor{Read: true, Share: floor}
	}
	return pacing, nil
}

// floorWindow is the best 5-hour share Floored judged and when that
// account's window resets, zero where its reading stated none. The rows are
// read again, and only once the floor holds, because storedSubscriptions
// keeps its own and the reset is only worth saying then.
func floorWindow(ctx context.Context, subs []workloopdomain.Subscription) (float64, time.Time) {
	best, name := 0.0, ""
	for _, s := range subs {
		if !s.Spent && s.SessionKnown && (name == "" || s.SessionLeft > best) {
			best, name = s.SessionLeft, s.Name
		}
	}
	var resets time.Time
	for _, row := range subscriptionQuotaRows(ctx) {
		if row.Name != name || name == "" {
			continue
		}
		for _, w := range row.Quota.Windows {
			if w.Kind == agentrundomain.QuotaSession && !w.ResetsAt.IsZero() && (resets.IsZero() || w.ResetsAt.Before(resets)) {
				resets = w.ResetsAt
			}
		}
	}
	return best, resets
}

// boardBurn is tui.Burn over a burn read as the wave paces by it: the header
// reads the number the cap is narrowed by, and the quota tab the week behind
// it, without the subscriptions wavePace also asks, and the loop's pacing
// through waveLoop, the sessions tab's reading. A pacing that will not read
// is unknown, not a lost burn.
type boardBurn struct {
	read func(context.Context) burnReading
}

func (b boardBurn) Burn(ctx context.Context) (tui.BurnReading, error) {
	reading := b.read(ctx)
	burn, err := heldBurn{reading}.Burn(ctx)
	pacing, perr := newWaveLoop().LoopPacing(ctx)
	out := tui.BurnReading{Known: burn.Known, Ratio: burn.Ratio, PacingKnown: perr == nil, Pacing: pacing}
	if reading.known() {
		out.Hourly, out.At, out.MedianFiveHours = reading.Burn.Hourly, reading.Burn.At, reading.Burn.MedianFiveHours
	}
	return out, err
}

// waveLoop is tui.Loop over the loop's own files: the pacing through
// workloop's Pacing, whose GateAt and Boosted are the precedence the chain
// plans by, and the phase through ChainStep, which already turns every state
// nobody can stand behind into unknown. It reads and never writes.
type waveLoop struct {
	pacing  workloopadapter.PacingFiles
	chain   workloopadapter.ChainStateFiles
	slots   workloopadapter.SlotFile
	flights workloopadapter.FlightFile
}

func newWaveLoop() waveLoop {
	dir := loopLogDir()
	return waveLoop{
		pacing: pacingState(), chain: workloopadapter.ChainStateFiles{Dir: dir},
		slots: workloopadapter.SlotFile{Dir: dir}, flights: workloopadapter.FlightFile{Dir: dir},
	}
}

func (w waveLoop) LoopPacing(ctx context.Context) (tui.LoopPacing, error) {
	p, err := w.pacing.Read(ctx)
	if err != nil {
		return tui.LoopPacing{}, err
	}
	return loopPacingOf(p, time.Now()), nil
}

// loopPacingOf is p's governing window in the board's words.
func loopPacingOf(p workloopdomain.Pacing, now time.Time) tui.LoopPacing {
	if p.Boosted(now) {
		return tui.LoopPacing{Boosted: p.BoostLeft(now), BoostAgents: p.BoostAgents(now)}
	}
	if held := p.GateAt(now).Held; held > 0 {
		return tui.LoopPacing{Held: held, HoldReason: p.HoldReason}
	}
	return tui.LoopPacing{}
}

func (w waveLoop) LoopStep(ctx context.Context) tui.LoopStep {
	state := workloopapp.ChainStep(ctx, w.chain)
	step := tui.LoopStep{Phase: chainPhases[state.Phase], Until: state.Until}
	// The slots are believed only while the chain supervises, which is what
	// says their writer still runs; one that will not read is unknown.
	if state.Phase == workloopdomain.PhaseSupervising {
		if slots, err := w.slots.Slots(ctx); err == nil {
			refill, err := w.flights.LastRefill(ctx)
			step.Slots = loopSlotsOf(slots, refill, err == nil)
		}
	}
	// An idle chain whose last word was a work step's dry run says what it
	// left; any other record, or none, draws nothing.
	if state.Phase == workloopdomain.PhaseIdle {
		if refill, err := w.flights.LastRefill(ctx); err == nil && refill.DryRun {
			step.Slots = loopSlotsOf(workloopdomain.Slots{Idle: workloopdomain.IdlePlan}, refill, true)
		}
	}
	return step
}

// loopSlotsOf is the supervisor's reading in the board's words, the refill's
// counts attached only where the plan is the reason; a refill unread has no cap.
func loopSlotsOf(s workloopdomain.Slots, r workloopdomain.Refilled, read bool) tui.LoopSlots {
	out := tui.LoopSlots{
		Idle: slotIdles[s.Idle], Running: s.Running, Exits: s.Exits, Waiting: s.Waiting, Until: s.Until, Detail: s.Detail,
	}
	if !read {
		return out
	}
	out.Cap = r.Cap
	if s.Idle == workloopdomain.IdlePlan {
		for _, why := range workloopdomain.LeftOrder {
			if n := r.Left[why]; n > 0 {
				out.Left = append(out.Left, tui.LeftCount{Why: string(why), N: n})
			}
		}
		out.Closed = r.Closed
	}
	return out
}

// slotIdles spells workloop's reasons in the tab's words; a missing one is
// unknown and draws nothing.
var slotIdles = map[workloopdomain.Idle]tui.SlotIdle{
	workloopdomain.IdleIntegrating: tui.SlotsIntegrating,
	workloopdomain.IdlePlanning:    tui.SlotsPlanning,
	workloopdomain.IdleHeld:        tui.SlotsHeld,
	workloopdomain.IdleTripped:     tui.SlotsTripped,
	workloopdomain.IdlePlan:        tui.SlotsPlan,
}

// chainPhases spells workloop's phases in the tab's words. A phase missing
// here reads as the zero value, which is unknown and never idle.
var chainPhases = map[workloopdomain.Phase]tui.ChainPhase{
	workloopdomain.PhasePlanning:    tui.PhasePlanning,
	workloopdomain.PhaseWorking:     tui.PhaseWorking,
	workloopdomain.PhaseSupervising: tui.PhaseSupervising,
	workloopdomain.PhaseIntegrating: tui.PhaseIntegrating,
	workloopdomain.PhaseSleeping:    tui.PhaseSleeping,
	workloopdomain.PhaseIdle:        tui.PhaseIdle,
}
