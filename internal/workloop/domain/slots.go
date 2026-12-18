package domain

import (
	"fmt"
	"strings"
	"time"
)

// Why the supervisor's free slots are empty. The cap says how many agents may
// run and the run log how many do; the gap between them was drawn as nothing
// but "supervisor running", which covered a pending integration, a hold, a
// tripped ceiling and a plan with nothing left to start alike.
//
// Two files say it, each with one writer: SlotsFile, by the supervisor on every
// tick and before each pass it runs, and RefillFile, by the refill, what the
// plan's items were left unstarted for. A reader believes either only while
// the chain's phase is supervising, which is what checks the writer still runs.
const (
	SlotsFile  = "slots"
	RefillFile = "refill"
)

// Idle is the one reason that leads, from a closed set. The zero value is
// unknown, never "nothing is wrong".
type Idle string

const (
	IdleUnknown Idle = ""
	// IdleIntegrating is plan items held because their lane has a finished
	// item waiting for, or in, integration. Every other lane refills while
	// the integrator runs.
	IdleIntegrating Idle = "integrating"
	// IdlePlanning is the orchestrator planning beside the running lanes.
	IdlePlanning Idle = "planning"
	// IdleHeld is a written hold, the supervisor's own stop among them.
	IdleHeld Idle = "held"
	// IdleTripped is the fault ceiling: refilling has stopped for good.
	IdleTripped Idle = "tripped"
	// IdlePlan is the last refill having started everything the plan allowed;
	// the refill's own record says what the rest were left for.
	IdlePlan Idle = "plan"
)

// Slots is the supervisor's reading of its slots.
type Slots struct {
	Idle    Idle
	Running int
	// Exits is how many ended lanes wait for, or are in, an integration.
	Exits int
	// Waiting is how many plan items the last refill left for them.
	Waiting int
	// Until is when the reason ends, where anything says: the debounce, the
	// hold, the next refill's retry. Zero is not known.
	Until  time.Time
	Detail string
	At     time.Time
}

// SlotFacts is what the supervisor knows at one tick.
type SlotFacts struct {
	Running int
	// Exits is each exit waiting for, or in, an integration.
	Exits []Exit
	// Integrating is an integrator running.
	Integrating bool
	// Waiting is the last refill's LeftWaiting count.
	Waiting int
	// Tripped is the ceiling's reason, empty while it holds.
	Tripped    string
	Gate       Gate
	LastRefill time.Time
}

// SlotsAt is the leading reason, and the order is the rule: a tripped ceiling
// outlasts everything, a closed gate blocks every refill, an exit only the
// items in its repositories, and only then is the plan what is left.
func SlotsAt(f SlotFacts, now time.Time) Slots {
	s := Slots{Running: f.Running, Exits: len(f.Exits), Waiting: f.Waiting, At: now}
	switch {
	case f.Tripped != "":
		s.Idle, s.Detail = IdleTripped, f.Tripped
	case !f.Gate.Open():
		s.Idle, s.Detail = IdleHeld, f.Gate.Reason
		if f.Gate.Held > 0 {
			s.Until = now.Add(f.Gate.Held)
		}
	case len(f.Exits) > 0 && f.Waiting > 0:
		s.Idle = IdleIntegrating
		if !f.Integrating && !Settle(f.Exits, f.Running, now) {
			s.Until = oldest(f.Exits).Add(Debounce)
		}
	default:
		s.Idle = IdlePlan
		if !f.LastRefill.IsZero() {
			s.Until = f.LastRefill.Add(RefillRetry)
		}
	}
	return s
}

// Left is why a refill left a plan item unstarted, from a closed set; Wave's
// Skipped carries the item's own words beside it. Counts, not items: a
// hover-card listing each item with those words is the richer drawing,
// deliberately not built until the counts prove too little.
type Left string

const (
	LeftRunning Left = "running"
	// LeftRefused is a lane PLAN cannot scope: no header, a denied or unknown
	// repository, nothing launchable.
	LeftRefused  Left = "refused"
	LeftCapacity Left = "at capacity"
	// LeftHeld is Resumable's Skip: the branch exists and cannot be resumed —
	// an open pull request, a live session, one nobody could measure.
	LeftHeld     Left = "branch held"
	LeftWorktree Left = "no worktree"
	// LeftMerged is Resumable's Landed: the branch's pull request has merged,
	// and the plan has not caught up.
	LeftMerged Left = "already merged"
	// LeftWaiting is an item whose lane has a finished item waiting for
	// integration (domain.Waiting).
	LeftWaiting Left = "waiting for integration"
	// LeftLowDemand is a refactor item (Item.Refactor), or an idle library
	// task's (savedtask.Task.Idle), while LowDemandAt is
	// not low: it starts only into a slot nobody else is asking for.
	LeftLowDemand Left = "low demand only"
	// LeftOwnerFloored, LeftOwnerSeatless and LeftOwnerUnmeasured are a lane
	// whose saved task has an owner, waiting on that owner's subscription
	// alone (OwnerFloor): below the floor, absent from the rotation, or read
	// by nothing.
	LeftOwnerFloored    Left = "owner's subscription below floor"
	LeftOwnerSeatless   Left = "owner has no subscription"
	LeftOwnerUnmeasured Left = "owner's subscription unmeasured"
)

// LeftOrder is the order the reasons are said in. LeftRunning is not one: a
// running item is the running count's, not a reason a slot is empty.
var LeftOrder = []Left{LeftWaiting, LeftHeld, LeftMerged, LeftRefused, LeftWorktree, LeftCapacity, LeftOwnerFloored, LeftOwnerUnmeasured, LeftOwnerSeatless, LeftLowDemand}

// Refilled is one refill's decision: the cap it ran to, what it started, what
// it left and why, and PLAN's closed lanes, which it never considered.
type Refilled struct {
	At      time.Time
	Cap     int
	Started int
	Left    map[Left]int
	Closed  int
	// DryRun is a work step's dry run, recorded when no supervisor runs to
	// write one: what an empty pass left, which the board draws on an idle
	// chain, until the next refill or dry run replaces it.
	DryRun bool
}

// Said is what was left, by reason in LeftOrder, as counts: "13 owner's
// subscription unmeasured, 2 at capacity". Empty where nothing was left for
// a reason in the closed set.
func (r Refilled) Said() string {
	var said []string
	for _, why := range LeftOrder {
		if n := r.Left[why]; n > 0 {
			said = append(said, fmt.Sprintf("%d %s", n, why))
		}
	}
	return strings.Join(said, ", ")
}
