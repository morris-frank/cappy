package domain_test

import (
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

var noon = time.Date(2026, 9, 23, 12, 0, 0, 0, time.Local)

func TestAHoldOutranksTheClock(t *testing.T) {
	p := domain.Pacing{HoldUntil: noon.Add(45 * time.Minute)}
	gate := p.GateAt(noon)
	if gate.Open() || gate.Held != 45*time.Minute {
		t.Fatalf("gate = %+v, want held for 45m — a ceiling the floor walks through is not one", gate)
	}
	if !p.GateAt(noon.Add(45 * time.Minute)).Open() {
		t.Fatal("a hold must end on its own at the time it names")
	}
}

func TestABoostOutranksAHold(t *testing.T) {
	p := domain.Pacing{HoldUntil: noon.Add(time.Hour), BoostUntil: noon.Add(2 * time.Hour), BoostCap: 4}
	if gate := p.GateAt(noon); !gate.Open() {
		t.Fatalf("gate = %+v, want open: a boost is the more specific instruction", gate)
	}
	decision, _ := p.Decide(noon, "hold 30 the operator is here")
	if decision.Action != domain.Continue || !decision.Boosted {
		t.Fatalf("decision = %+v, want a boosted continue", decision)
	}
}

func TestAStopDoesNotMute(t *testing.T) {
	for _, boosted := range []bool{false, true} {
		p := domain.Pacing{}
		if boosted {
			p = p.Boost(noon, 4, 0)
		}
		decision, after := p.Decide(noon, "stop two empty passes")
		if decision.Action != domain.Stop {
			t.Fatalf("boosted=%v: decision = %+v, want stop — no budget makes chaining into no work worth it", boosted, decision)
		}
		if after.HoldUntil != (time.Time{}) || !after.GateAt(noon.Add(time.Minute)).Open() {
			t.Fatalf("boosted=%v: a stop wrote %+v and muted the schedule it hands to", boosted, after)
		}
	}
}

// Under the supervisor a stop is a hold of DefaultHold, and the next
// continue lifts it: the integrator's latest word governs refills, so a stop
// at four is not still silencing a continue at half past.
func TestASupervisorsStopIsAHoldTheNextContinueLifts(t *testing.T) {
	held := domain.Pacing{}.Stopped(noon)
	if gate := held.GateAt(noon.Add(time.Minute)); gate.Held != domain.DefaultHold-time.Minute {
		t.Fatalf("gate = %+v, want held for the rest of DefaultHold", gate)
	}
	decision, after := held.Decide(noon.Add(30*time.Minute), "continue")
	if decision.Action != domain.Continue || !after.GateAt(noon.Add(30*time.Minute)).Open() {
		t.Fatalf("decision = %+v, after = %+v: a continue did not lift the hold", decision, after)
	}
}

// A hold written by a pass that then died still ends on its own, because
// what is written is when it ends and not that it is on.
func TestAHoldIsAnAbsoluteTimeAndIsBounded(t *testing.T) {
	for word, want := range map[string]time.Duration{
		"hold 45 busy":   45 * time.Minute,
		"hold":           domain.DefaultHold,
		"hold soon":      domain.DefaultHold,
		"hold 100000 no": domain.MaxHold,
	} {
		decision, after := domain.Pacing{}.Decide(noon, word)
		if decision.Action != domain.Hold || decision.For != want {
			t.Errorf("%q: decision = %+v, want hold %v", word, decision, want)
		}
		if !after.HoldUntil.Equal(noon.Add(want)) {
			t.Errorf("%q: HoldUntil = %v, want %v", word, after.HoldUntil, noon.Add(want))
		}
	}
	if decision, _ := (domain.Pacing{}).Decide(noon, ""); decision.Action != domain.Stop {
		t.Errorf("an empty WAVE is %+v, want stop", decision)
	}
	if decision, _ := (domain.Pacing{}).Decide(noon, "continue"); decision.Action != domain.Continue {
		t.Errorf("continue is %+v", decision)
	}
}

func TestABoostClearsTheHoldAndEndsOnItsOwn(t *testing.T) {
	p := domain.Pacing{HoldUntil: noon.Add(time.Hour)}.Boost(noon, 500, 50)
	if p.HoldUntil != (time.Time{}) {
		t.Error("a boost must clear the hold rather than leave one nothing obeys")
	}
	if p.BoostLeft(noon) != domain.MaxBoost || p.BoostAgents(noon) != domain.MaxCap {
		t.Errorf("boost = %v at %d, want bounded to %v at %d", p.BoostLeft(noon), p.BoostAgents(noon), domain.MaxBoost, domain.MaxCap)
	}
	if p.BoostAgents(noon.Add(domain.MaxBoost)) != 0 {
		t.Error("an expired boost must ask for no ceiling")
	}
	if p.Unboost().Boosted(noon) {
		t.Error("an unboosted state is still boosted")
	}
	if got := (domain.Pacing{}).Boost(noon, 0, 0); got.BoostLeft(noon) != time.Hour || got.BoostCap != domain.MaxCap {
		t.Errorf("a bare boost = %+v, want an hour as wide as a wave goes", got)
	}
}

func TestWavesAreCountedPerDayAndAStartBreaksTheEmptyRun(t *testing.T) {
	p := domain.Pacing{Day: "2026-09-16", Waves: 9, EmptyWaves: 3}
	if p.WavesToday(noon) != 0 {
		t.Fatal("last week's count must read as zero today")
	}
	p = p.Started(noon).Started(noon)
	if p.WavesToday(noon) != 2 || p.EmptyWaves != 0 {
		t.Fatalf("after two starts: %+v", p)
	}
	if p.Empty().Empty().EmptyWaves != 2 {
		t.Fatal("two empty passes in a row count as two")
	}
}

// The operator's hold is the integrator's: an absolute end bounded by
// MaxHold, DefaultHold when no length is named, and a reason kept on one line.
func TestAnOperatorsHoldIsBoundedAndKeepsItsReason(t *testing.T) {
	for d, want := range map[time.Duration]time.Duration{
		90 * time.Minute: 90 * time.Minute,
		0:                domain.DefaultHold,
		-time.Hour:       domain.DefaultHold,
		time.Second:      time.Minute,
		100 * time.Hour:  domain.MaxHold,
	} {
		p := domain.Pacing{}.HoldFor(noon, d, "lunch\nthen a call")
		if gate := p.GateAt(noon); gate.Held != want {
			t.Errorf("a %v hold gates %+v, want held %v", d, gate, want)
		}
		if p.HoldReason != "lunch then a call" || p.GateAt(noon).Reason != "lunch then a call" {
			t.Errorf("a %v hold's reason = %q, gate %q", d, p.HoldReason, p.GateAt(noon).Reason)
		}
	}
	if gate := (domain.Pacing{}).HoldFor(noon, time.Hour, "").GateAt(noon); gate.Reason == "" {
		t.Error("a hold with no reason must still say why the gate is shut")
	}
}

// A boost outranks an operator's hold as it does an integrator's, and the
// hold, unlike a boost's clearing, does not end the boost.
func TestABoostOutranksAnOperatorsHold(t *testing.T) {
	p := domain.Pacing{}.Boost(noon, 2, 0).HoldFor(noon, time.Hour, "lunch")
	if !p.GateAt(noon).Open() || !p.Boosted(noon) {
		t.Fatalf("gate = %+v, want open while the boost is live", p.GateAt(noon))
	}
	if p.Boost(noon, 1, 0).HoldReason != "" {
		t.Error("a boost clears the hold's reason with the hold")
	}
}

func TestLiftingAnOperatorsHoldOpensTheGateAndForgetsWhy(t *testing.T) {
	p := domain.Pacing{}.HoldFor(noon, time.Hour, "lunch").Lift()
	if !p.GateAt(noon).Open() || p.HoldReason != "" || !p.HoldUntil.IsZero() {
		t.Fatalf("lifted = %+v, want no hold and no reason", p)
	}
}

// The integrator's `hold <minutes> <why>` and the operator's are one grammar.
func TestHoldWordsReadMinutesThenWhy(t *testing.T) {
	for words, want := range map[string]struct {
		d   time.Duration
		why string
	}{
		"45 the operator is here": {45 * time.Minute, "the operator is here"},
		"0":                       {time.Minute, ""},
		"lunch":                   {0, "lunch"},
		"":                        {0, ""},
	} {
		d, why := domain.HoldWords(strings.Fields(words))
		if d != want.d || why != want.why {
			t.Errorf("%q = %v %q, want %v %q", words, d, why, want.d, want.why)
		}
	}
	_, after := domain.Pacing{}.Decide(noon, "hold 30 the operator is here")
	if after.HoldReason != "the operator is here" {
		t.Errorf("the integrator's why = %q", after.HoldReason)
	}
}

// An operator's hold is theirs to lift: the integrator's continue, its own
// shorter hold and a supervisor's stop all leave it standing, and only Lift (or a
// boost) ends it early.
func TestOnlyTheOperatorLiftsAnOperatorsHold(t *testing.T) {
	held := domain.Pacing{}.OperatorHold(noon, 2*time.Hour, "demo at three")
	for word, wantAction := range map[string]domain.Action{
		"continue":            domain.Continue,
		"hold 10 not yet":     domain.Hold,
		"stop nothing queued": domain.Stop,
	} {
		decision, after := held.Decide(noon, word)
		if decision.Action != wantAction {
			t.Errorf("%q decided %s, want %s", word, decision.Action, wantAction)
		}
		if after.HoldUntil != held.HoldUntil || after.HoldReason != "demo at three" || !after.HeldByOperator {
			t.Errorf("%q changed the operator's hold: %+v", word, after)
		}
	}
	if after := held.Stopped(noon); after != held {
		t.Errorf("a supervisor's stop changed the operator's hold: %+v", after)
	}
	if lifted := held.Lift(); lifted.HeldByOperator || !lifted.GateAt(noon).Open() {
		t.Errorf("Lift left %+v", lifted)
	}
	// Once it has ended, the integrator's word governs again.
	later := noon.Add(3 * time.Hour)
	if _, after := held.Decide(later, "hold 30 busy"); after.HeldByOperator || after.HoldUntil != later.Add(30*time.Minute) {
		t.Errorf("an ended operator hold still governed: %+v", after)
	}
}
