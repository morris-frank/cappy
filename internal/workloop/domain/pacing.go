package domain

import (
	"strconv"
	"strings"
	"time"
)

// Pacing is the loop's state between passes: how many waves ran today, how
// many passes in a row started nothing, and the two windows — a hold and a
// boost — that decide whether a scheduled pass plans at all.
//
// It was five files the shell read with cat and wrote with echo, and the
// precedence between them was four `if`s in two branches of one script that
// nothing could fail on. The files are the same files — the adapter keeps
// their formats, so they can still be read by hand and by the shell's
// `budget` — and the rules about them are here.
//
// Every expiry is an absolute time and never a flag, so nothing has to
// remember to clear one: a hold written by a pass that then died still ends on
// its own, and so does a boost written before a crash.
type Pacing struct {
	// Day is the local date Waves counts, as YYYY-MM-DD. A count from another
	// day is zero today, so a stale file from last week reads as a quiet
	// morning rather than a busy one.
	Day   string
	Waves int
	// EmptyWaves is how many passes in a row planned and started nothing. The
	// integrator reads it and stops chaining; the schedule still fires.
	EmptyWaves int
	HoldUntil  time.Time
	// HoldReason is why the hold was written, by the integrator or the
	// operator, on one line; it means nothing once the hold has ended.
	HoldReason string
	// HeldByOperator marks a hold the operator wrote. While it is live the
	// integrator's word neither lifts nor shortens it: a continue answers the
	// integrator's own "not yet", not the operator's.
	HeldByOperator bool
	BoostUntil     time.Time
	// BoostCap is the number of agents a boost runs, whatever the burn says
	// (see Boosted). It is meaningful only while the boost is live. Until
	// 2026-09-23 it was only a ceiling, on the argument that an operator's
	// enthusiasm is not evidence about an account; the operator overruled it,
	// and a spent rotation is the evidence a boost still defers to.
	BoostCap int
	// PlanOwed is when a planning pass found the supervisor live and left its
	// plan to it (see PlanAt); zero is nothing owed.
	PlanOwed time.Time
	// AskedLow is when the supervisor may next ask the orchestrator for
	// low-demand work (see AskLow); zero is now.
	AskedLow time.Time
}

const (
	// MaxHold bounds what an integrator or the operator may hold for. Eight hours is a night;
	// longer is a change of policy that belongs in the pacing argument, not in
	// one agent's word.
	MaxHold = 8 * time.Hour
	// DefaultHold is what a hold that named no number means.
	DefaultHold = time.Hour
	// MaxBoost is a long weekend and is the most a boost is for. A window with
	// no end is a change of policy, not a timestamp nobody remembers writing.
	MaxBoost = 72 * time.Hour
	// DefaultBoostCap is the agents a boost runs when it names none: as wide as a
	// wave goes, since the quota and memory floors still bound it.
	DefaultBoostCap = MaxCap
)

// day is the local date a counter is kept against.
func day(now time.Time) string { return now.Format(time.DateOnly) }

// WavesToday is the day's count, and zero for a count kept on another day.
func (p Pacing) WavesToday(now time.Time) int {
	if p.Day != day(now) {
		return 0
	}
	return p.Waves
}

// Boosted reports whether a boost is live.
func (p Pacing) Boosted(now time.Time) bool { return now.Before(p.BoostUntil) }

// BoostEnded reports a boost whose window has passed and is still written
// down: the supervisor's cue to run the compactor once, and clear it.
func (p Pacing) BoostEnded(now time.Time) bool { return !p.BoostUntil.IsZero() && !p.Boosted(now) }

// BoostLeft is how long the live boost has to run, and zero with none.
func (p Pacing) BoostLeft(now time.Time) time.Duration {
	if !p.Boosted(now) {
		return 0
	}
	return p.BoostUntil.Sub(now)
}

// BoostAgents is the number a live boost runs a wave at, and zero — the
// readings decide — when there is none.
func (p Pacing) BoostAgents(now time.Time) int {
	if !p.Boosted(now) {
		return 0
	}
	return p.BoostCap
}

// Gate is whether a scheduled planning pass may plan now, and why.
type Gate struct {
	// Held is how much longer the pass is held. Zero is open.
	Held time.Duration
	// Busy is a pass refused because a wave is in flight, which has no end
	// anybody wrote down: it ends when the wave's last agent does.
	Busy bool
	// Owed is a busy pass whose plan the live wave's supervisor runs instead.
	Owed   bool
	Reason string
}

// Open reports whether the pass may plan.
func (g Gate) Open() bool { return g.Held <= 0 && !g.Busy }

// GateAt decides whether a scheduled pass plans, and the order is the rule.
//
// A hold outranks the clock. The schedule is the floor that recovers a broken
// chain, not a second opinion about pacing: the first night this ran, the
// integrator held for 45 minutes because the operator was at the machine, and
// a scheduled pass fired five minutes later and planned anyway. A ceiling the
// floor walks through is not one.
//
// A boost outranks a hold for the same reason: it is the more specific
// instruction, and it came from further up. A hold is one agent's read of a
// ratio; a boost is the operator with the budget in front of them.
//
// And only a hold mutes. The integrate step's `stop` means "the schedule has it
// from here" and writes no hold, so it cannot silence the thing it is handing
// to; the supervisor's is a hold it keeps running through (Stopped).
func (p Pacing) GateAt(now time.Time) Gate {
	switch {
	case p.Boosted(now):
		return Gate{Reason: "boosted; the clock and the chain both plan"}
	case now.Before(p.HoldUntil):
		reason := p.HoldReason
		if reason == "" {
			reason = "held; the chain owns this one"
		}
		return Gate{Held: p.HoldUntil.Sub(now), Reason: reason}
	default:
		return Gate{Reason: "the clock's"}
	}
}

// Started is the state after a pass that started a wave: one more today, and
// the run of empty passes broken.
func (p Pacing) Started(now time.Time) Pacing {
	p.Waves = p.WavesToday(now) + 1
	p.Day = day(now)
	p.EmptyWaves = 0
	return p
}

// Empty is the state after a pass that started nothing.
func (p Pacing) Empty() Pacing {
	p.EmptyWaves++
	return p
}

// Boost opens a window of hours at a ceiling, each clamped to what a boost is
// for. It clears any live hold rather than merely outranking it, so nothing
// reports a hold that no longer governs anything.
func (p Pacing) Boost(now time.Time, hours, ceiling int) Pacing {
	window := min(max(time.Duration(hours)*time.Hour, time.Hour), MaxBoost)
	if ceiling <= 0 {
		ceiling = DefaultBoostCap
	}
	p.BoostUntil = now.Add(window)
	p.BoostCap = min(ceiling, MaxCap)
	return p.Lift()
}

// HoldFor is a hold of d, DefaultHold when d names none, bounded by MaxHold
// and a minute. It is the integrator's hold whoever writes it: it drains and
// never kills, ends on its own, and a live boost still outranks it — so it
// leaves a boost alone rather than clearing it, as a boost clears a hold.
func (p Pacing) HoldFor(now time.Time, d time.Duration, reason string) Pacing {
	if d <= 0 {
		d = DefaultHold
	}
	p.HoldUntil = now.Add(min(max(d, time.Minute), MaxHold))
	p.HoldReason = strings.Join(strings.Fields(reason), " ")
	return p
}

// OperatorHold is HoldFor written by the operator, which only Lift, a boost or
// its own end clears (see HeldByOperator).
func (p Pacing) OperatorHold(now time.Time, d time.Duration, reason string) Pacing {
	p = p.HoldFor(now, d, reason)
	p.HeldByOperator = true
	return p
}

// operatorHeld reports a live hold the operator wrote.
func (p Pacing) operatorHeld(now time.Time) bool {
	return p.HeldByOperator && now.Before(p.HoldUntil)
}

// Lift ends a written hold now, and forgets why and by whom it was written.
func (p Pacing) Lift() Pacing {
	p.HoldUntil, p.HoldReason, p.HeldByOperator = time.Time{}, "", false
	return p
}

// HoldChange is what moved in the operator's hold between before and p: one
// set or replaced, with what is left of it and why, or one lifted while still
// live, at no length. ok is false for anything else, an integrator's hold and
// one that simply ran out among them.
func (p Pacing) HoldChange(before Pacing, now time.Time) (held time.Duration, why string, ok bool) {
	if p.operatorHeld(now) && !p.HoldUntil.Equal(before.HoldUntil) {
		return p.HoldUntil.Sub(now), p.HoldReason, true
	}
	return 0, "", before.operatorHeld(now) && p.HoldUntil.IsZero()
}

// HoldWords reads what follows `hold`: whole minutes, at least one, then why;
// or only why, and a zero length, which HoldFor reads as DefaultHold. One
// grammar for the integrator's WAVE line and the operator's change.
func HoldWords(words []string) (time.Duration, string) {
	if len(words) > 0 {
		if minutes, err := strconv.Atoi(words[0]); err == nil && minutes >= 0 {
			return time.Duration(max(minutes, 1)) * time.Minute, strings.Join(words[1:], " ")
		}
	}
	return 0, strings.Join(words, " ")
}

// Unboost closes the window early; pacing is the integrator's again.
func (p Pacing) Unboost() Pacing {
	p.BoostUntil = time.Time{}
	p.BoostCap = 0
	return p
}

// Stopped is the supervisor's stop: a hold of DefaultHold, so refills
// wait and the supervisor keeps running, and the next continue lifts it. The
// stop used to drain and end the supervisor, and nothing a later integrator
// said could undo it: on 2026-10-04 three continues were ignored and the loop
// sat idle four hours with lanes queued until the operator planned by hand.
func (p Pacing) Stopped(now time.Time) Pacing {
	if p.operatorHeld(now) {
		return p
	}
	p.HoldUntil, p.HeldByOperator = now.Add(DefaultHold), false
	return p
}

// OwePlan is the state after a pass left its plan to the supervisor.
func (p Pacing) OwePlan(now time.Time) Pacing {
	p.PlanOwed = now
	return p
}

// PlanPaid is the state after an orchestrator pass ran, which is what was owed.
func (p Pacing) PlanPaid() Pacing {
	p.PlanOwed = time.Time{}
	return p
}

// AskLow is the state after the supervisor asked the orchestrator for work
// while demand d is low at now, and ok is false where it asked within
// AskLowEvery: one pass an hour, however often the supervisor restarts.
func (p Pacing) AskLow(d Demand, now time.Time) (Pacing, bool) {
	if !d.Low || now.Before(p.AskedLow) {
		return p, false
	}
	p.AskedLow = now.Add(AskLowEvery)
	return p, true
}

// Action is what the loop does after an integrating pass.
type Action string

const (
	// Continue chains a planning pass now.
	Continue Action = "continue"
	// Hold writes a hold and plans when it ends.
	Hold Action = "hold"
	// Stop leaves the next pass to the schedule, and writes nothing; under the
	// supervisor it is a hold instead (see Stopped).
	Stop Action = "stop"
)

// Decision is what the integrator's word came to once the state had its say.
type Decision struct {
	Action Action
	// For is how long a Hold holds, and zero for anything else.
	For time.Duration
	// Boosted is whether a live boost turned a hold into a Continue, so the
	// caller can say so: what the loop does and what it says it decided must
	// not differ.
	Boosted bool
}

// Decide reads the first line the integrator wrote to WAVE — `continue`,
// `hold <minutes> <why>`, or anything else, which is a stop — and returns the
// decision and the state it leaves.
//
// Judgement stays in the agent and mechanism here: the agent writes one word,
// and a live boost turns a hold into a chained pass even when the agent forgot
// it was boosted. A stop is deliberately not overridden. A hold means "not
// yet" and a boost answers that, but a stop means passes planned nothing, and
// chaining into no work spends tokens to rediscover there is none — which no
// amount of budget makes worth doing.
func (p Pacing) Decide(now time.Time, word string) (Decision, Pacing) {
	fields := strings.Fields(word)
	verb := ""
	if len(fields) > 0 {
		verb = fields[0]
	}
	switch {
	case strings.HasPrefix(verb, string(Continue)):
		// The latest word governs: a continue lifts a hold an earlier pass
		// wrote, and never the operator's.
		if !p.operatorHeld(now) {
			p = p.Lift()
		}
		return Decision{Action: Continue}, p
	case strings.HasPrefix(verb, string(Hold)):
		if p.Boosted(now) {
			return Decision{Action: Continue, Boosted: true}, p
		}
		if !p.operatorHeld(now) {
			held, why := HoldWords(fields[1:])
			p = p.HoldFor(now, held, why)
			p.HeldByOperator = false
		}
		return Decision{Action: Hold, For: p.HoldUntil.Sub(now)}, p
	default:
		return Decision{Action: Stop}, p
	}
}
