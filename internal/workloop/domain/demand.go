package domain

import "time"

// Low demand keeps no clock window: an idle afternoon is the same state as an
// idle night, with the same name and effects (the operator's 2026-10-19
// decision, after idle afternoons and mornings outside the old 22:00–07:00
// window). A window would come back only as a config key somebody asks for.
const (
	// RecentTask is how long a newly saved task keeps demand from being low.
	RecentTask = 2 * time.Hour
	// AskLowEvery is how long the supervisor waits before asking the
	// orchestrator for low-demand work again (Pacing.AskLow).
	AskLowEvery = time.Hour
)

// Demand is whether nobody is asking the loop for anything.
// The zero value is not low, as Idle's is unknown.
type Demand struct {
	Low bool
	// Free is the slots free under the cap; zero when not low.
	Free int
	// Unread is why a fact LowDemandAt needs could not be read, set by the
	// caller instead of asking it: a pass's prompt says that as unknown.
	Unread string
}

// DemandFacts is what a caller read; a fact unread makes demand not low.
type DemandFacts struct {
	// Created is when each saved task not yet done was created.
	Created   []time.Time
	TasksRead bool
	// Refill is the last refill's decision, nil unread.
	Refill *Refilled
	// Gate is the pacing gate, nil unread.
	Gate *Gate
	// Tripped is the ceiling's reason, empty while it holds.
	Tripped     string
	CeilingRead bool
	Running     int
	RunningRead bool
	// Cap is the wave's cap; zero or less is unread.
	Cap int
}

// LowDemandAt answers low only with no task saved
// recently, nothing the last refill left but for capacity, the gate open, the
// ceiling holding and a slot free.
func LowDemandAt(f DemandFacts, now time.Time) Demand {
	if !f.TasksRead || f.Refill == nil || f.Gate == nil || !f.CeilingRead || !f.RunningRead || f.Cap <= 0 {
		return Demand{}
	}
	for _, at := range f.Created {
		if now.Sub(at) < RecentTask {
			return Demand{}
		}
	}
	for left, n := range f.Refill.Left {
		// A running item is not one left unstarted (LeftOrder's doc), and a
		// refactor item left for demand is what low demand would start.
		if n > 0 && left != LeftCapacity && left != LeftRunning && left != LeftLowDemand {
			return Demand{}
		}
	}
	if !f.Gate.Open() || f.Tripped != "" || f.Running >= f.Cap {
		return Demand{}
	}
	return Demand{Low: true, Free: f.Cap - f.Running}
}
