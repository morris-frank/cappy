package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

func TestAPlanIsHeldByAHoldAndABoostOpensIt(t *testing.T) {
	held := domain.Pacing{HoldUntil: noon.Add(time.Hour)}
	if gate := held.PlanAt(noon, false); gate.Open() || gate.Held != time.Hour {
		t.Errorf("held: gate = %+v, want held for an hour", gate)
	}
	if !held.Boost(noon, 4, 0).PlanAt(noon, false).Open() {
		t.Error("a boost must open a held plan")
	}
	if !(domain.Pacing{}).PlanAt(noon, false).Open() {
		t.Error("nothing held and nothing live is the clock's pass")
	}
}

// The supervisor refills as lanes end, so a plan it finds live is owed to it
// rather than refused: the new task is planned beside the running lanes, and
// no second supervisor is chained. A hold still outranks the debt, and a
// boost does not open the plan itself: the supervisor is the work it asked for.
func TestAPlanOverALiveSupervisorIsOwedToIt(t *testing.T) {
	gate := (domain.Pacing{}).PlanAt(noon, true)
	if gate.Open() || !gate.Owed {
		t.Errorf("live: gate = %+v, want owed and not open — the supervisor plans it", gate)
	}
	held := domain.Pacing{HoldUntil: noon.Add(time.Hour)}
	if gate := held.PlanAt(noon, true); gate.Owed || gate.Held != time.Hour {
		t.Errorf("held: gate = %+v, want held and owed nothing", gate)
	}
	if gate := held.Boost(noon, 4, 0).PlanAt(noon, true); gate.Open() || !gate.Owed {
		t.Errorf("boosted: gate = %+v, want owed and not open", gate)
	}
	owed := (domain.Pacing{}).OwePlan(noon)
	if !owed.PlanOwed.Equal(noon) || !owed.PlanPaid().PlanOwed.IsZero() {
		t.Errorf("owed = %+v, want the moment it was owed, and paid clears it", owed)
	}
}

func TestAPlanThatFailedChainsNothingAndOneThatPlannedChainsWork(t *testing.T) {
	if next := domain.AfterPlan(errors.New("exit 1")); !next.None() {
		t.Errorf("a failed plan chains %+v, want nothing: it planned nothing", next)
	}
	if next := domain.AfterPlan(nil); next != (domain.Next{Step: domain.StepWork}) {
		t.Errorf("a plan chains %+v, want work at once and in the foreground", next)
	}
}

var lowDemandLeft = domain.Refilled{Left: map[domain.Left]int{domain.LeftLowDemand: 1}}

func TestTheWorkStepStartsAWaveIntegratesOrCountsAnEmptyPass(t *testing.T) {
	for name, tc := range map[string]struct {
		facts domain.WorkFacts
		next  domain.Next
		count domain.Count
	}{
		"no plan counts nothing": {
			facts: domain.WorkFacts{Would: 3, OpenPullRequests: 2},
		},
		"a live supervisor counts nothing": {
			facts: domain.WorkFacts{Planned: true, Supervising: true, Would: 3, OpenPullRequests: 2},
		},
		"work that would start detaches the supervisor and is counted": {
			facts: domain.WorkFacts{Planned: true, Would: 2, OpenPullRequests: 4},
			next:  domain.Next{Step: domain.StepSupervise, Detached: true},
			count: domain.CountStarted,
		},
		"an empty pass with a pull request open integrates": {
			facts: domain.WorkFacts{Planned: true, OpenPullRequests: 1},
			next:  domain.Next{Step: domain.StepIntegrate, Detached: true},
			count: domain.CountEmpty,
		},
		"an empty pass with nothing open ends the chain": {
			facts: domain.WorkFacts{Planned: true},
			count: domain.CountEmpty,
		},
		// The dry run is told no demand, so it leaves every refactor item;
		// only the supervisor's refill can start one.
		"a refactor left for demand detaches the supervisor, at any hour": {
			facts: domain.WorkFacts{Planned: true, Left: lowDemandLeft},
			next:  domain.Next{Step: domain.StepSupervise, Detached: true},
			count: domain.CountStarted,
		},
	} {
		got := domain.Work(tc.facts)
		if got.Next != tc.next || got.Count != tc.count {
			t.Errorf("%s: %+v, want next %+v counted %q", name, got, tc.next, tc.count)
		}
		if got.Reason == "" {
			t.Errorf("%s: no reason, and the pass log is what the next planner reads", name)
		}
	}
}

func TestACountIsTheStateAfterThePass(t *testing.T) {
	p := domain.Pacing{EmptyWaves: 1}
	if got := domain.CountEmpty.Apply(p, noon); got.EmptyWaves != 2 {
		t.Errorf("empty: %+v", got)
	}
	if got := domain.CountStarted.Apply(p, noon); got.EmptyWaves != 0 || got.WavesToday(noon) != 1 {
		t.Errorf("started: %+v", got)
	}
	if got := domain.CountNothing.Apply(p, noon); got != p {
		t.Errorf("nothing: %+v, want the state untouched", got)
	}
}

func TestTheIntegratorsWordChainsAPlanNowWhenTheHoldEndsOrNever(t *testing.T) {
	for word, want := range map[string]domain.Next{
		"continue":             {Step: domain.StepPlan, After: domain.ChainGap},
		"hold 45 operator":     {Step: domain.StepPlan, After: 45 * time.Minute},
		"stop two empty waves": {},
		"":                     {},
	} {
		decision, _ := domain.Pacing{}.Decide(noon, word)
		if got := domain.AfterIntegrate(decision); got != want {
			t.Errorf("%q chains %+v, want %+v", word, got, want)
		}
	}
	// A boost turns the hold into the chain's own continue, gap and all.
	decision, _ := domain.Pacing{}.Boost(noon, 2, 0).Decide(noon, "hold 45")
	if got := domain.AfterIntegrate(decision); got != (domain.Next{Step: domain.StepPlan, After: domain.ChainGap}) {
		t.Errorf("a boosted hold chains %+v, want a continue", got)
	}
}

func TestOnlyIdleOutlivesTheProcessThatWroteIt(t *testing.T) {
	for _, phase := range []domain.Phase{domain.PhasePlanning, domain.PhaseWorking, domain.PhaseSupervising, domain.PhaseIntegrating, domain.PhaseSleeping} {
		s := domain.ChainState{Phase: phase, PID: 1}
		if s.Seen(true) != s || s.Seen(false) != (domain.ChainState{}) {
			t.Errorf("%s: seen running %+v, gone %+v", phase, s.Seen(true), s.Seen(false))
		}
	}
	idle := domain.ChainState{Phase: domain.PhaseIdle, PID: 1}
	if idle.Seen(false) != idle {
		t.Error("idle is written on the way out and must survive its writer")
	}
	if (domain.ChainState{}).Seen(true).Phase != domain.PhaseUnknown {
		t.Error("nothing written is unknown")
	}
}

// A merge moves the loop onto a new build only when it changed what cappy-worker
// is built from: a test, a fixture, cappy-corpus or prose leaves the bytes alone,
// and an upgrade for one would be a build spent to install the same binary.
func TestOnlyAMergeThatChangedWorkersSourcesCallsForAnUpgrade(t *testing.T) {
	for _, paths := range [][]string{
		{"internal/workloop/app/chain.go"},
		{"cmd/cappy-worker/wave.go"},
		{"go.mod"},
		{"go.sum"},
		{"agents.go"},
		{".claude/agents/work-integrator.md"},
		{"schemas/run-envelope.schema.json"},
		{"README.md", "internal/platform/theme/scheme.go"},
	} {
		if !domain.TouchesWorker(paths) {
			t.Errorf("TouchesWorker(%v) = false; cappy-worker is built from it", paths)
		}
	}
	for _, paths := range [][]string{
		nil,
		{"AGENTS.md", "README.md", "CHANGELOG.md"},
		{"cmd/cappy-corpus/pull.go"},
		{"internal/workloop/app/chain_test.go"},
		{"internal/meeting/domain/testdata/one.json"},
		{".claude/work-loop.sh", "mise.toml", "deploy/loop/launchd/mario.loop.plist.in"},
	} {
		if domain.TouchesWorker(paths) {
			t.Errorf("TouchesWorker(%v) = true; none of it is in cappy-worker's bytes", paths)
		}
	}
}
