package domain

import (
	"fmt"
	"slices"
	"time"
)

// The supervisor: how the loop runs, refilling a slot as a lane ends instead
// of waiting for the slowest one. It decides nothing; the rules it follows are
// these, and what performs them is app's Chain.
//
// It replaced the barrier wave, which ran every lane to its end before one
// integrator looked. `loop.rolling = false` chose that until the supervisor's
// stop became a hold; config.toml ignores the key now, as it does any key it
// does not know.

const (
	// Debounce is how long an exit waits for others to integrate with it, so a
	// wave whose lanes end minutes apart pays for one integrator and not four.
	Debounce = 10 * time.Minute
	// RollTick is how often the supervisor reads the ledger against the run log.
	RollTick = time.Minute
	// RefillRetry is how often a refill is retried with no exit to prompt it:
	// what a quota floor or a hold that has since lifted is noticed by.
	RefillRetry = 10 * time.Minute
	// LaunchesPerHour and RelaunchesPerHour are the fault ceiling. Neither is
	// pacing — the cap is — and both sit well above what a working loop does:
	// one lane rarely ends inside twenty minutes, so the same branch started a
	// third time in an hour is a lane failing on start, not work. Three
	// waves an hour tripped a healthy loop once plans stopped starving it
	// (2026-10-19), so five.
	LaunchesPerHour   = 5 * MaxCap
	RelaunchesPerHour = 3
	// CeilingWindow is how far back Tripped counts, and so how long the
	// ledger keeps a flight whose process is gone (Shed).
	CeilingWindow = time.Hour
)

// Flight is one lane a refill started: its branch, the process holding its
// agent, and when. The ledger keeps them; the run log says when one ended.
type Flight struct {
	Branch string
	Lane   string
	PID    int
	At     time.Time
	// Live is whether PID was running when the ledger was read.
	Live bool
}

// End is one agent run the run log holds for a branch.
type End struct {
	Branch     string
	StartedAt  time.Time
	FinishedAt time.Time
}

// Fly sorts flights by the run log. A flight has ended when a run for its
// branch started no earlier than it did — one launch, one run — and has
// vanished when there is no such run and its process is gone: killed, or a
// one-lane wave that started nothing. A vanished flight frees its slot and
// prompts no integration, because nothing finished; Resumable decides what
// its branch is at the next refill.
func Fly(flights []Flight, ends []End) (running, ended, vanished []Flight) {
	for _, f := range flights {
		switch {
		case endedBy(f, ends):
			ended = append(ended, f)
		case f.Live:
			running = append(running, f)
		default:
			vanished = append(vanished, f)
		}
	}
	return running, ended, vanished
}

func endedBy(f Flight, ends []End) bool {
	for _, e := range ends {
		if e.Branch == f.Branch && !e.StartedAt.Before(f.At) {
			return true
		}
	}
	return false
}

// Exit is a lane the supervisor saw end with a run, waiting for an
// integration to merge it: until then its repositories are held (Waiting).
type Exit struct {
	Branch, Lane string
	At           time.Time
	// Queued is an exit seen while an integrator ran. That integrator may
	// already have merged it — it works its ready pull requests as a queue
	// until none is left — and the next one takes it with no fresh debounce.
	Queued bool
}

// Settle is whether the exits seen at pending integrate now: once the oldest
// has waited Debounce, at once when nothing is left running to wait for, and
// at once for an exit queued behind an integration, which has waited for one.
func Settle(pending []Exit, running int, now time.Time) bool {
	if len(pending) == 0 {
		return false
	}
	if running == 0 || slices.ContainsFunc(pending, func(e Exit) bool { return e.Queued }) {
		return true
	}
	return now.Sub(oldest(pending)) >= Debounce
}

func oldest(exits []Exit) time.Time {
	first := exits[0].At
	for _, e := range exits[1:] {
		if e.At.Before(first) {
			first = e.At
		}
	}
	return first
}

// Tripped is the fault ceiling over the last hour of flights. Tripping stops
// refilling for good — running agents finish, and the operator is told —
// because a loop relaunching one item is a loop spending tokens on a failure.
func Tripped(flights []Flight, now time.Time) (bool, string) {
	total, per := 0, map[string]int{}
	for _, f := range flights {
		if now.Sub(f.At) > CeilingWindow {
			continue
		}
		total++
		per[f.Branch]++
		if per[f.Branch] >= RelaunchesPerHour {
			return true, fmt.Sprintf("%s started %d times in an hour", f.Branch, per[f.Branch])
		}
	}
	if total > LaunchesPerHour {
		return true, fmt.Sprintf("%d lanes started in an hour, over the ceiling of %d", total, LaunchesPerHour)
	}
	return false, ""
}

// Shed is the ledger a refill writes back: a live flight however old, because
// it is what a restarted supervisor recovers, and a dead one only while the
// fault ceiling still counts it.
func Shed(flights []Flight, now time.Time) []Flight {
	kept := make([]Flight, 0, len(flights))
	for _, f := range flights {
		if f.Live || now.Sub(f.At) <= CeilingWindow {
			kept = append(kept, f)
		}
	}
	return kept
}

// Reexec is whether the supervisor replaces itself: the binary at its path is
// not the one it started as, by digest, and nothing it owes lives only in its
// memory — no exit waiting for its integration, no plan owed, no drain.
// Running lanes do not wait for it: each is a process of its own, which the
// image it becomes recovers from the ledger and the run log. It was "nothing
// running and a build newer than origin/main", and on 2026-10-04 a supervisor
// whose lanes never all ended at once ran a replaced build for eleven hours.
// The digest is also what stops it exec'ing into itself forever.
func Reexec(exits int, owed bool, image, onDisk string) bool {
	return exits == 0 && !owed && onDisk != "" && onDisk != image
}

// AfterSupervisor is the supervisor's hand-off. One that drained or ran out
// of work integrated every exit it saw, so the schedule has it; one that
// failed may have seen an exit it never integrated, so the integrator looks.
func AfterSupervisor(err error) Next {
	if err != nil {
		return Next{Step: StepIntegrate}
	}
	return Next{}
}
