package domain

import (
	"strings"
	"time"
)

// The loop's chain: plan chains work, work backgrounds the supervisor, which
// refills slots and integrates exits until it drains, and the integrator's one
// word decides whether the next plan starts now. It was four branches of
// `.claude/work-loop.sh` handing control to each other by exec and nohup, with
// every rule in between asserted by nothing. The rules are the functions
// below, one per transition; what performs a transition is app's Chain.

// Step is one link of the chain.
type Step string

const (
	// StepPlan gates, fetches, runs the orchestrator and chains work.
	StepPlan Step = "plan"
	// StepWork decides whether a wave starts and backgrounds it.
	StepWork Step = "work"
	// StepSupervise is the backgrounded supervisor (rolling.go).
	StepSupervise Step = "supervise"
	// StepIntegrate runs the integrator and acts on its word.
	StepIntegrate Step = "integrate"
)

// ChainGap is the floor between an integrator saying `continue` and the plan
// it chains. A floor and not a policy: it is what stops a planning pass that
// fails in ten seconds from becoming a loop that fails two hundred times an
// hour.
const ChainGap = 5 * time.Minute

// FetchAttempts and FetchBackoff are how long the plan step waits for origin.
// A minute the workstation slept through fires on wake, and launchd is quicker
// off the mark than Wi-Fi is: the 08:41 pass on 2026-09-16 failed on "could
// not resolve hostname github.com" and then waited four hours for the next
// slot, with the machine online for all but its first minute.
const (
	FetchAttempts = 6
	FetchBackoff  = 30 * time.Second
)

// UnreachableRetry is how long a plan that gave up on origin waits before
// trying again. Not the schedule's next slot: that is hours away, and a
// three-minute power cut at 20:29 on 2026-10-03 outlasted the fetch window.
const UnreachableRetry = 15 * time.Minute

// AfterUnreachable is the plan step's hand-off when origin never answered:
// another plan, detached so a long outage is a line of retries and not a
// stack of processes each waiting on the next.
func AfterUnreachable() Next {
	return Next{Step: StepPlan, After: UnreachableRetry, Detached: true}
}

// Next is what a step hands the chain to. The zero value is nothing: the
// schedule has it from here.
type Next struct {
	Step Step
	// After is how long to wait before handing over.
	After time.Duration
	// Detached is a step the caller starts and does not wait for, because it
	// outlives the launchd job whose fifteen minutes it would otherwise hold.
	Detached bool
}

// None reports whether the chain ends here.
func (n Next) None() bool { return n.Step == "" }

// PlanAt is whether a planning pass plans now: the pacing gate first, then a
// supervisor already running.
//
// A live supervisor has somewhere to put a plan — a slot it refills — but
// plans only after an exit, so a task saved beside it sat unplanned with
// slots free. The pass is owed to the supervisor instead: it runs one
// orchestrator at a time, so two cannot race over PLAN, and no second
// supervisor is chained.
func (p Pacing) PlanAt(now time.Time, supervising bool) Gate {
	gate := p.GateAt(now)
	if !gate.Open() || !supervising {
		return gate
	}
	return Gate{Busy: true, Owed: true, Reason: "the supervisor is running; it plans this one"}
}

// AfterPlan is the plan step's hand-off. A planning pass that failed planned
// nothing, so there is nothing for work to act on; deciding and doing are two
// acts but not two schedules, so a pass that planned is followed by work at
// once.
func AfterPlan(passErr error) Next {
	if passErr != nil {
		return Next{}
	}
	return Next{Step: StepWork}
}

// WorkFacts is what the work step decides from.
type WorkFacts struct {
	// Planned is whether the orchestrator left a plan to launch from.
	Planned bool
	// Supervising is whether a supervisor is already running.
	Supervising bool
	// Would is how many agents a dry run of the wave would start.
	Would int
	// Left is what the dry run left and why; WouldUnread a dry run that
	// failed, which is not one that found nothing.
	Left        Refilled
	WouldUnread bool
	// OpenPullRequests is how many pull requests are open on origin.
	OpenPullRequests int
}

// Count is what a work step records against the pacing state.
type Count string

const (
	// CountNothing leaves the state alone.
	CountNothing Count = ""
	// CountStarted is a pass that started the supervisor.
	CountStarted Count = "started"
	// CountEmpty is a pass that planned and started nothing.
	CountEmpty Count = "empty"
)

// Apply is the state after the count.
func (c Count) Apply(p Pacing, now time.Time) Pacing {
	switch c {
	case CountStarted:
		return p.Started(now)
	case CountEmpty:
		return p.Empty()
	default:
		return p
	}
}

// WorkStep is what one work step came to.
type WorkStep struct {
	Next   Next
	Count  Count
	Reason string
}

// Work decides the work step, and the order is the rule.
//
// No plan and a supervisor already running both count nothing: neither is a
// pass that tried and found no work. A dry run that would start anything
// starts the supervisor detached and is counted. Anything else is an empty pass, save
// one whose dry run failed, which is unknown and never zero — two in a
// row is the loop spending tokens to rediscover it has no work, which the
// integrator reads — and it still owes a look at what the last supervisor
// left open. The integrator was once reachable only when a wave had run, so a pull
// request that turned green while nothing was live waited seven and a half
// hours for the next scheduled pass; an open pull request is the work, and
// with no supervisor live this pass is the end of one rather than the middle.
func Work(f WorkFacts) WorkStep {
	switch {
	case !f.Planned:
		return WorkStep{Reason: "nothing to launch"}
	case f.Supervising:
		return WorkStep{Reason: "the supervisor is already running; this pass has nothing to add"}
	case f.Would > 0:
		return WorkStep{
			Next:   Next{Step: StepSupervise, Detached: true},
			Count:  CountStarted,
			Reason: "the supervisor integrates as they exit",
		}
	// The dry run reads no demand, so it leaves every refactor item; only a
	// supervisor's refill can start one, and without this none ever ran.
	case f.Left.Left[LeftLowDemand] > 0:
		return WorkStep{
			Next:   Next{Step: StepSupervise, Detached: true},
			Count:  CountStarted,
			Reason: "a refactor waits for low demand; the supervisor's refill decides",
		}
	case f.OpenPullRequests > 0:
		return WorkStep{
			Next:   Next{Step: StepIntegrate, Detached: true},
			Count:  f.empty(),
			Reason: f.nothingStarted() + "; a pull request is open, so integrating",
		}
	default:
		return WorkStep{Count: f.empty(), Reason: f.nothingStarted()}
	}
}

// empty counts a pass that started nothing, unless the dry run could not say.
func (f WorkFacts) empty() Count {
	if f.WouldUnread {
		return CountNothing
	}
	return CountEmpty
}

// nothingStarted says why, from the dry run's closed set of reasons.
func (f WorkFacts) nothingStarted() string {
	if f.WouldUnread {
		return "nothing started, because the dry run failed; the pass is not counted empty"
	}
	if said := f.Left.Said(); said != "" {
		return "nothing started: " + said
	}
	return "nothing started"
}

// AfterIntegrate is what the integrator's decision chains. A continue plans
// again after ChainGap; a hold plans again when the hold it wrote ends, and
// the pass that wakes removes nothing, since the hold has ended on its own by
// then and a removal would take a later integrator's hold with it; a stop
// hands the next pass to the schedule.
func AfterIntegrate(d Decision) Next {
	switch d.Action {
	case Continue:
		return Next{Step: StepPlan, After: ChainGap}
	case Hold:
		return Next{Step: StepPlan, After: d.For}
	default:
		return Next{}
	}
}

// ChainStateFile is the one file the chain records what it is doing in, under
// the loop's log directory beside the pacing files: one line, a phase, the pid
// that wrote it, when, and for a sleep the moment the sleep ends — epoch
// seconds, so it still reads with cat.
const ChainStateFile = "chain-state"

// Phase is what the chain is doing. The zero value is unknown, and it is
// deliberately not idle: a file nothing wrote, a file nothing could read and a
// phase whose process is gone all say nothing about the loop, and drawing any
// of them as idle is a stalled chain that looks like a quiet one.
type Phase string

const (
	PhaseUnknown     Phase = ""
	PhasePlanning    Phase = "planning"
	PhaseWorking     Phase = "working"
	PhaseSupervising Phase = "supervising"
	PhaseIntegrating Phase = "integrating"
	// PhaseSleeping is a wait before a chained step: a hold, or ChainGap.
	PhaseSleeping Phase = "sleeping"
	// PhaseIdle is a chain that handed the next pass to the schedule. It is
	// the one phase whose writer is meant to be gone.
	PhaseIdle Phase = "idle"
)

// PhaseOf is the phase a step is in while it runs.
func PhaseOf(step Step) Phase {
	switch step {
	case StepPlan:
		return PhasePlanning
	case StepWork:
		return PhaseWorking
	case StepSupervise:
		return PhaseSupervising
	case StepIntegrate:
		return PhaseIntegrating
	default:
		return PhaseUnknown
	}
}

// Known reports whether p is a phase the chain writes.
func (p Phase) Known() bool {
	switch p {
	case PhasePlanning, PhaseWorking, PhaseSupervising, PhaseIntegrating, PhaseSleeping, PhaseIdle:
		return true
	default:
		return false
	}
}

// ChainState is one recorded phase.
type ChainState struct {
	Phase Phase
	// PID is the process that wrote it and is doing it.
	PID int
	At  time.Time
	// Until is when a sleep ends; zero for every other phase.
	Until time.Time
}

// Seen is the state as a reader may believe it, given whether its writer is
// still running. Only idle outlives its process; any other phase whose
// process is gone was killed mid-step, and is unknown.
func (s ChainState) Seen(running bool) ChainState {
	if !s.Phase.Known() || (s.Phase != PhaseIdle && !running) {
		return ChainState{}
	}
	return s
}

// TouchesWorker is whether a merge that changed paths changed what cappy-worker
// is built from, which is when the loop moves onto a new build: the module
// graph, the agent definitions agents.go embeds, and whatever is not a test or
// a fixture under internal/, cmd/cappy-worker/, schemas/ or the module root's Go.
// It errs towards yes — every package under internal/ counts, linked by
// cappy-worker or not, and so does a file a package embeds — because an upgrade
// that installs the same bytes costs a build, and one skipped costs a loop
// running a verb that no longer exists.
func TouchesWorker(paths []string) bool {
	for _, path := range paths {
		switch {
		case path == "go.mod", path == "go.sum", strings.HasPrefix(path, ".claude/agents/"):
			return true
		case strings.HasSuffix(path, "_test.go"), strings.Contains(path, "testdata/"):
			continue
		case strings.HasPrefix(path, "internal/"), strings.HasPrefix(path, "cmd/cappy-worker/"),
			strings.HasPrefix(path, "schemas/"):
			return true
		case !strings.Contains(path, "/") && strings.HasSuffix(path, ".go"):
			return true
		}
	}
	return false
}
