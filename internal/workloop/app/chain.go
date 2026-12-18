package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// PacingStore is the loop's pacing state. adapter.PacingFiles is the one there
// is; Update writes back only the files a change touched.
type PacingStore interface {
	Read(ctx context.Context) (domain.Pacing, error)
	Update(ctx context.Context, change func(domain.Pacing) domain.Pacing) (domain.Pacing, error)
}

// Waves is the one backgrounded supervisor's bookkeeping: whether it is
// running, and the log it writes into.
type Waves interface {
	// Live reports whether a supervisor is running. One whose record outlived
	// its process was killed before its own last line, and Live clears the
	// record and reports when it started; otherwise killedAt is zero.
	Live(ctx context.Context) (live bool, killedAt time.Time, err error)
	// Claim records the process a detached supervisor is running as.
	Claim(ctx context.Context, pid int) error
	// Release clears it, which a supervisor does on its own way out.
	Release(ctx context.Context) error
	// Log appends one timestamped line to the supervisor's own log. It exists
	// for the lines it cannot write itself: the promise before it starts, and
	// the note that it was killed.
	Log(ctx context.Context, line string) error
}

// Steps performs a hand-off. Run starts a step and waits for it; Detach starts
// one and returns its process id without waiting.
//
// A port and not a call back into Chain, because what performs a step is a
// deployment fact: a chained step goes through the same door a scheduled one
// does, so a merge the last step made is rebuilt into the binary the next step
// runs as. See adapter.LoopSteps.
type Steps interface {
	Run(ctx context.Context, step domain.Step) error
	Detach(ctx context.Context, step domain.Step) (int, error)
}

// ChainStates is where the chain records the phase it is in, at every
// transition. The store stamps the writing process's pid, because only the
// adapter knows what a process is. A record that fails is said and costs the
// step nothing: the state is an observation of the work and not the work.
type ChainStates interface {
	Record(ctx context.Context, state domain.ChainState) error
}

// ChainStateReader is the recorded phase and a way to ask whether its writer
// is still running.
type ChainStateReader interface {
	Read(ctx context.Context) (domain.ChainState, error)
	Running(pid int) bool
}

// ChainStep is what the chain is doing, as far as anybody can know it. A state
// nothing wrote, one that could not be read, and one whose process is gone
// are all the zero ChainState — unknown, never idle. It is the reader the
// board can call.
func ChainStep(ctx context.Context, r ChainStateReader) domain.ChainState {
	state, err := r.Read(ctx)
	if err != nil {
		return domain.ChainState{}
	}
	return state.Seen(state.PID > 0 && r.Running(state.PID))
}

// Origin is the remote the loop plans against.
type Origin interface {
	Fetch(ctx context.Context) error
	OpenPullRequests(ctx context.Context) (int, error)
}

// Checkout holds the files the loop's agents write for the machine: the plan
// the orchestrator leaves, and the integrator's WAVE and NOTIFY.
type Checkout interface {
	Planned(ctx context.Context) (bool, error)
	// ClearDecision removes WAVE and NOTIFY before the integrator runs, so a
	// pass that dies mid-thought is not read as the last pass's decision.
	ClearDecision(ctx context.Context) error
	// Decision is WAVE's first line and NOTIFY's text, each empty when absent.
	Decision(ctx context.Context) (wave, notify string, err error)
}

// PlanSnapshots keeps a copy of PLAN after each orchestrator pass, so plans
// can be compared over time. A failed copy is said and costs the step nothing:
// a snapshot is a record of the work and not the work.
type PlanSnapshots interface {
	Snapshot(ctx context.Context, at time.Time) error
}

// Notifier sends the integrator's NOTIFY to the operator. A failure is a log
// line and never a failed step: a status message is not the work.
type Notifier interface {
	Notify(ctx context.Context, message string) error
}

// Awake holds off idle sleep until release is called. The first audit took
// 2h16m of which 2h02m was the laptop asleep, and a chain that dozes between
// two waves does not fail — it stalls until the next wake. Every step holds
// it (`caffeinate -i -w`) for its own lifetime, which covers the pass, the
// supervisor and the wait before a chained plan at once.
type Awake interface {
	Hold(ctx context.Context) (release func())
}

// WaveRunner is a dry run of the wave the supervisor's first refill would
// start. The barrier wave that also ran it is gone (domain's rolling.go).
type WaveRunner interface {
	// Would is the decision a wave started now would make: how many it
	// would start, and what it would leave and why.
	Would(ctx context.Context) (domain.Refilled, error)
}

// PassRunner runs one of the loop's single-agent passes and returns its exit.
type PassRunner interface {
	RunPass(ctx context.Context, agent string) error
}

// Build is the binary the loop runs and the ref it is built from. The loop
// runs the installed cappy-worker, and nothing rebuilds it but `cappy-worker upgrade`,
// so the step after a merge is where the loop moves onto a new one.
type Build interface {
	// Tip is the commit origin's default branch is at, as last fetched.
	Tip(ctx context.Context) (string, error)
	// Changed is every path that differs between two commits.
	Changed(ctx context.Context, from, to string) ([]string, error)
	// Upgrade is `cappy-worker upgrade`: a staged candidate, or a build of the
	// ref, installed over the binary every later step runs.
	Upgrade(ctx context.Context) error
}

// ErrUnreachable is a plan step that could not fetch what it plans. A plan
// built on a stale origin schedules a rebase onto a main that moved an hour
// ago. It wraps the last fetch's own error, which names the repository.
var ErrUnreachable = errors.New("workloop: could not fetch origin; skipping this pass")

// Chain performs the loop's steps. Each method is one step: it acts, asks
// domain what comes next, and hands off exactly once. Every field is
// required; Sleep and Now default to the real clock.
type Chain struct {
	Pacing   PacingStore
	State    ChainStates
	Waves    Waves
	Steps    Steps
	Origin   Origin
	Checkout Checkout
	Plans    PlanSnapshots
	Notifier Notifier
	Awake    Awake
	Wave     WaveRunner
	Passes   PassRunner
	Build    Build
	// Roll is the supervisor's ports.
	Roll Roll
	// FixMain is read before the orchestrator's pass; unbound is said as unread.
	FixMain FixMain
	// Out is where each step says what it did: a launchd job's log, and the
	// file the next planning agent reads.
	Out   io.Writer
	Sleep func(ctx context.Context, d time.Duration) error
	Now   func() time.Time

	// beside is a plan or work step that found the supervisor live: the
	// record is the supervisor's while it runs, so this step writes none.
	beside bool
}

// Run performs one step.
func (c Chain) Run(ctx context.Context, step domain.Step) error {
	defer c.Awake.Hold(ctx)()
	live := false
	if step == domain.StepPlan || step == domain.StepWork {
		var err error
		if live, err = c.live(ctx, step); err != nil {
			return err
		}
		c.beside = live
	}
	if phase := domain.PhaseOf(step); phase != domain.PhaseUnknown {
		c.record(ctx, domain.ChainState{Phase: phase})
	}
	switch step {
	case domain.StepPlan:
		return c.plan(ctx, live)
	case domain.StepWork:
		return c.work(ctx, live)
	case domain.StepSupervise:
		return c.supervise(ctx)
	case domain.StepIntegrate:
		return c.integrate(ctx)
	default:
		return fmt.Errorf("workloop: %q is not a step of the chain", step)
	}
}

func (c Chain) plan(ctx context.Context, live bool) error {
	state, err := c.Pacing.Read(ctx)
	if err != nil {
		return err
	}
	if gate := state.PlanAt(c.now(), live); !gate.Open() {
		if gate.Owed {
			if _, err := c.Pacing.Update(ctx, func(p domain.Pacing) domain.Pacing { return p.OwePlan(c.now()) }); err != nil {
				return err
			}
		}
		if gate.Held > 0 {
			c.say("plan: held for %dm more: %s", minutesUp(gate.Held), gate.Reason)
		} else {
			c.say("plan: %s", gate.Reason)
		}
		return c.handOff(ctx, domain.Next{})
	}
	if err := c.fetch(ctx); err != nil {
		if errors.Is(err, ErrUnreachable) {
			c.say("plan: %v; retrying in %dm", err, minutesUp(domain.UnreachableRetry))
			if hErr := c.handOff(ctx, domain.AfterUnreachable()); hErr != nil {
				return errors.Join(err, hErr)
			}
		}
		return err
	}
	// A dirty main is the operator working, and blocks nothing: the plan is
	// built from origin/main and every lane is cut from it, so what is
	// uncommitted here reaches no branch this loop creates.
	c.fixMain(ctx)
	passErr := c.Passes.RunPass(ctx, domain.PassOrchestrator)
	if passErr == nil {
		if err := c.Plans.Snapshot(ctx, c.now()); err != nil {
			c.say("plan: the plan was not snapshotted: %v", err)
		}
	}
	if !state.PlanOwed.IsZero() {
		if _, err := c.Pacing.Update(ctx, domain.Pacing.PlanPaid); err != nil {
			c.say("plan: the owed plan could not be cleared: %v", err)
		}
	}
	next := domain.AfterPlan(passErr)
	if next.None() {
		_ = c.handOff(ctx, next)
		return passErr
	}
	return c.handOff(ctx, next)
}

// fixMain saves a red head's fix-main task for the orchestrator to plan, and
// is a line either way: what main's runs say gates nothing in the plan.
func (c Chain) fixMain(ctx context.Context) {
	sha, err := c.Build.Tip(ctx)
	if err != nil {
		c.say("plan: main's head is unread (%v); its health is unknown, not green", err)
		return
	}
	c.say("plan: %s", c.FixMain.Ensure(ctx, sha))
}

func (c Chain) fetch(ctx context.Context) error {
	for attempt := 1; ; attempt++ {
		err := c.Origin.Fetch(ctx)
		if err == nil {
			return nil
		}
		if attempt == domain.FetchAttempts {
			return fmt.Errorf("%w: %w", ErrUnreachable, err)
		}
		if err := c.sleep(ctx, domain.FetchBackoff); err != nil {
			return err
		}
	}
}

func (c Chain) work(ctx context.Context, live bool) error {
	planned, err := c.Checkout.Planned(ctx)
	if err != nil {
		return err
	}
	// Asked before detaching, because this step has to tell a supervisor
	// with work from one without: a detached process cannot report either
	// back to a caller that has already exited. A dry run that could not
	// answer starts nothing and is said, never counted empty; a pull request
	// count that could not be read is none.
	facts := domain.WorkFacts{Planned: planned, Supervising: live}
	if planned && !live {
		dry, err := c.Wave.Would(ctx)
		if err != nil {
			c.say("work: the dry run failed: %v", err)
			// Drawn as nothing, not as the last dry run's reasons.
			dry = domain.Refilled{}
		}
		dry.At, dry.DryRun = c.now(), err == nil
		facts.Would, facts.Left, facts.WouldUnread = dry.Started, dry, err != nil
		// No supervisor runs, so the refill record is this step's to write.
		if err := c.Roll.Flights.Refilled(ctx, dry); err != nil {
			c.say("work: what the dry run left could not be recorded: %v", err)
		}
		// Agents a killed supervisor left running are work to recover: the
		// dry run skips their trees, and would otherwise say there is none.
		if running, err := c.fly(ctx, map[domain.Flight]bool{}, nil, false); err == nil {
			facts.Would += len(running)
		}
		if facts.Would == 0 {
			facts.OpenPullRequests, _ = c.Origin.OpenPullRequests(ctx)
		}
	}
	decided := domain.Work(facts)
	if decided.Count != domain.CountNothing {
		now := c.now()
		if _, err := c.Pacing.Update(ctx, func(p domain.Pacing) domain.Pacing {
			return decided.Count.Apply(p, now)
		}); err != nil {
			c.say("work: the %s pass could not be counted: %v", decided.Count, err)
		}
	}
	if decided.Next.Step == domain.StepSupervise {
		// The promise goes into the supervisor's log before it exists, so the
		// log has a first line whatever happens to the process after it.
		_ = c.Waves.Log(ctx, fmt.Sprintf("supervisor starting: %d agent(s) promised by the dry run", facts.Would))
		c.say("work: %d agent(s) in flight; %s", facts.Would, decided.Reason)
	} else {
		c.say("work: %s", decided.Reason)
	}
	return c.handOff(ctx, decided.Next)
}

// supervise is the detached supervisor. A failed one is not a failed chain —
// every launch it started has a run saying how it went — so the integrator
// looks at whatever it came to.
func (c Chain) supervise(ctx context.Context) error {
	err := c.roll(ctx)
	if err != nil {
		c.say("supervisor: %v", err)
	}
	_ = c.Waves.Log(ctx, "supervisor ended")
	if err := c.Waves.Release(ctx); err != nil {
		c.say("supervisor: %v", err)
	}
	return c.handOff(ctx, domain.AfterSupervisor(err))
}

func (c Chain) integrate(ctx context.Context) error {
	decision, err := c.judge(ctx, c.Passes.RunPass)
	if err != nil {
		return err
	}
	next := domain.AfterIntegrate(decision)
	switch decision.Action {
	case domain.Continue:
		c.say("integrate: chaining a planning pass in %dm", minutesUp(next.After))
	case domain.Hold:
		c.say("integrate: holding %dm", minutesUp(next.After))
	default:
		c.say("integrate: the schedule has it from here")
	}
	return c.handOff(ctx, next)
}

// upgrade moves the loop onto a new build when what the integrator merged
// since before changed cappy-worker's sources. Every failure is a line and not a
// failed step: the next step runs the build that is here, which is what it
// did before the merge. A refusal — an agent still running, a build that did
// not compile — waits for the next merge into cappy-worker to be retried.
func (c Chain) upgrade(ctx context.Context, before string) {
	if err := c.Origin.Fetch(ctx); err != nil {
		c.say("integrate: fetch failed, so this build stays: %v", err)
		return
	}
	after, err := c.Build.Tip(ctx)
	if err != nil || after == before {
		return
	}
	changed, err := c.Build.Changed(ctx, before, after)
	if err != nil {
		c.say("integrate: what %s..%s changed could not be read, so this build stays: %v", before, after, err)
		return
	}
	if !domain.TouchesWorker(changed) {
		return
	}
	c.say("integrate: %s..%s changed cappy-worker; upgrading", before, after)
	if err := c.Build.Upgrade(ctx); err != nil {
		c.say("integrate: the upgrade was refused, so this build stays: %v", err)
	}
}

// judge runs the integrator through pass and acts on its word: NOTIFY sent,
// the decision recorded against the pacing state and said. The integrate step
// runs it whole; the supervisor runs its halves around an integrator it does
// not wait for.
func (c Chain) judge(ctx context.Context, pass func(context.Context, string) error) (domain.Decision, error) {
	before, err := c.beforeJudging(ctx)
	if err != nil {
		return domain.Decision{}, err
	}
	return c.judged(ctx, before, pass(ctx, domain.PassIntegrator))
}

// beforeJudging readies the integrator's pass: origin fetched, the last WAVE
// cleared, and origin/main's tip, empty where it could not be read, for the
// upgrade after it.
func (c Chain) beforeJudging(ctx context.Context) (string, error) {
	if err := c.Origin.Fetch(ctx); err != nil {
		c.say("integrate: fetch failed; integrating against what is here: %v", err)
	}
	if err := c.Checkout.ClearDecision(ctx); err != nil {
		return "", err
	}
	before, _ := c.Build.Tip(ctx)
	return before, nil
}

// judged acts on the word of an integrator that ended with err.
func (c Chain) judged(ctx context.Context, before string, err error) (domain.Decision, error) {
	if err != nil {
		c.say("integrate: the integrator ended badly: %v", err)
	}
	if before != "" {
		c.upgrade(ctx, before)
	}
	word, notify, err := c.Checkout.Decision(ctx)
	if err != nil {
		c.say("integrate: WAVE could not be read, which is a stop: %v", err)
	}
	if notify != "" {
		if err := c.Notifier.Notify(ctx, notify); err != nil {
			c.say("integrate: notify failed: %v", err)
		}
	}
	if word == "" {
		word = string(domain.Stop)
	}

	// Judgement in the agent, mechanism here: an LLM asked to chain a wave
	// correctly forty times will eventually chain it differently once.
	now := c.now()
	var decision domain.Decision
	if _, err := c.Pacing.Update(ctx, func(p domain.Pacing) domain.Pacing {
		d, after := p.Decide(now, word)
		decision = d
		return after
	}); err != nil {
		// A state nothing could write is a stop: a hold that was not recorded
		// is a hold a scheduled pass would walk through.
		c.say("integrate: the decision could not be recorded, which is a stop: %v", err)
		decision = domain.Decision{Action: domain.Stop}
	}
	if decision.Boosted {
		c.say("integrate: boosted, so the chain takes this one — %s", word)
	}
	// The decision is said here and nowhere else durable. The integrator's
	// run is written the moment its agent ends, before anything has read WAVE,
	// and putting it on the run would mean agentrun carrying a word that means
	// something only to this loop — the same open question the lane is.
	c.say("integrate: decided %s — %s", decision.Action, word)
	return decision, nil
}

// live asks whether a supervisor is running, and is the only place a killed
// one can be said: it never reached its own last line, so it left no run, and
// — because a redirect to a file is block-buffered and a kill discards the
// buffer — not one byte in its own log. Said to this step's output and to the
// supervisor's log, because those are two readers.
func (c Chain) live(ctx context.Context, step domain.Step) (bool, error) {
	live, killedAt, err := c.Waves.Live(ctx)
	if err != nil {
		return false, err
	}
	if !killedAt.IsZero() {
		at := killedAt.Format("2006-01-02T15:04:05")
		c.say("%s: the supervisor started at %s was killed before it finished — it recorded no run; what it started is recovered from the ledger", step, at)
		_ = c.Waves.Log(ctx, "the supervisor started at "+at+" was killed before it finished; this line is written by the next pass, because the supervisor could not write one")
	}
	return live, nil
}

// handOff is the one place a step ends, so it is where idle and sleeping are
// recorded; the step it hands to records its own phase when it starts.
func (c Chain) handOff(ctx context.Context, next domain.Next) error {
	if next.None() {
		c.record(ctx, domain.ChainState{Phase: domain.PhaseIdle})
		return nil
	}
	if next.After > 0 {
		c.record(ctx, domain.ChainState{Phase: domain.PhaseSleeping, Until: c.now().Add(next.After)})
	}
	if err := c.sleep(ctx, next.After); err != nil {
		return err
	}
	if !next.Detached {
		return c.Steps.Run(ctx, next.Step)
	}
	pid, err := c.Steps.Detach(ctx, next.Step)
	if err != nil {
		return err
	}
	if next.Step == domain.StepSupervise {
		return c.Waves.Claim(ctx, pid)
	}
	return nil
}

func (c Chain) record(ctx context.Context, state domain.ChainState) {
	if c.beside {
		return
	}
	state.At = c.now()
	if err := c.State.Record(ctx, state); err != nil {
		c.say("chain: the %s phase could not be recorded: %v", state.Phase, err)
	}
}

func (c Chain) say(format string, args ...any) {
	if c.Out != nil {
		_, _ = fmt.Fprintf(c.Out, format+"\n", args...)
	}
}

func (c Chain) now() time.Time {
	if c.Now == nil {
		return time.Now()
	}
	return c.Now()
}

func (c Chain) sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func minutesUp(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int((d + time.Minute - 1) / time.Minute)
}
