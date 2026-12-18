package domain_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// One lane ending is seen while the others still run, which is the whole of
// what makes a refill possible before the slowest lane is done.
func TestOneExitIsSeenWhileTheOthersRun(t *testing.T) {
	flights := []domain.Flight{
		{Branch: "a", At: noon, Live: true},
		{Branch: "b", At: noon, Live: true},
		{Branch: "c", At: noon},
	}
	ends := []domain.End{
		{Branch: "a", StartedAt: noon.Add(time.Second), FinishedAt: noon.Add(20 * time.Minute)},
		// An earlier launch of b ended before this one started: not its run.
		{Branch: "b", StartedAt: noon.Add(-time.Hour), FinishedAt: noon.Add(-time.Minute)},
	}
	running, ended, vanished := domain.Fly(flights, ends)
	if len(running) != 1 || running[0].Branch != "b" {
		t.Errorf("running = %+v, want b", running)
	}
	if len(ended) != 1 || ended[0].Branch != "a" {
		t.Errorf("ended = %+v, want a", ended)
	}
	if len(vanished) != 1 || vanished[0].Branch != "c" {
		t.Errorf("vanished = %+v, want c: no run and no process", vanished)
	}
}

func TestExitsWithinTheDebounceSettleTogether(t *testing.T) {
	pending := []domain.Exit{{At: noon}, {At: noon.Add(4 * time.Minute)}}
	if domain.Settle(pending, 1, noon.Add(9*time.Minute)) {
		t.Error("settled before the first exit waited the debounce")
	}
	if !domain.Settle(pending, 1, noon.Add(domain.Debounce)) {
		t.Error("the first exit waited the debounce and did not settle")
	}
	if !domain.Settle(pending[1:], 0, noon.Add(4*time.Minute)) {
		t.Error("nothing left running is nothing to wait for")
	}
	if domain.Settle(nil, 0, noon) {
		t.Error("no exit settled")
	}
}

// An exit seen while an integrator ran has already waited for one: the next
// integration takes it at once, with no fresh debounce.
func TestAnExitQueuedBehindAnIntegrationSettlesAtOnce(t *testing.T) {
	queued := []domain.Exit{{At: noon, Queued: true}}
	if !domain.Settle(queued, 3, noon) {
		t.Error("an exit queued behind an integration waited a second debounce")
	}
}

func TestTheLaunchCeilingTripsOnlyOnAFault(t *testing.T) {
	var normal []domain.Flight
	for i := range domain.MaxCap * 2 {
		normal = append(normal, domain.Flight{Branch: string(rune('a' + i)), At: noon.Add(time.Duration(i) * time.Minute)})
	}
	if tripped, why := domain.Tripped(normal, noon.Add(time.Hour)); tripped {
		t.Errorf("two full waves in an hour tripped: %s", why)
	}
	again := []domain.Flight{
		{Branch: "x", At: noon}, {Branch: "x", At: noon.Add(20 * time.Minute)}, {Branch: "x", At: noon.Add(40 * time.Minute)},
	}
	if tripped, why := domain.Tripped(again, noon.Add(50*time.Minute)); !tripped || why != "x started 3 times in an hour" {
		t.Errorf("one item relaunched: tripped %v, %q", tripped, why)
	}
	if tripped, _ := domain.Tripped(again, noon.Add(2*time.Hour)); tripped {
		t.Error("launches over an hour old still count")
	}
}

// The ledger keeps what the ceiling counts and what still runs, and sheds a
// dead flight the ceiling no longer reads, so one wave's lines are not the next's.
func TestTheLedgerShedsADeadFlightTheCeilingNoLongerReads(t *testing.T) {
	now := noon.Add(5 * time.Hour)
	flights := []domain.Flight{
		{Branch: "old-dead", At: noon},
		{Branch: "old-live", At: noon, Live: true},
		{Branch: "recent-dead", At: now.Add(-domain.CeilingWindow)},
	}
	var kept []string
	for _, f := range domain.Shed(flights, now) {
		kept = append(kept, f.Branch)
	}
	if strings.Join(kept, " ") != "old-live recent-dead" {
		t.Errorf("kept %v, want old-live and recent-dead", kept)
	}
}

func TestTheSupervisorReexecsOntoAChangedBuildOwingNothing(t *testing.T) {
	if !domain.Reexec(0, false, "old", "new") {
		t.Error("a changed build owing nothing did not re-exec")
	}
	if domain.Reexec(1, false, "old", "new") {
		t.Error("re-exec'd with an exit waiting for its integration")
	}
	if domain.Reexec(0, true, "old", "new") {
		t.Error("re-exec'd owing a plan or a drain")
	}
	if domain.Reexec(0, false, "old", "old") || domain.Reexec(0, false, "old", "") {
		t.Error("re-exec'd onto the same build, or one it could not read")
	}
}

func TestASupervisorThatFailedHandsItsExitsToTheIntegrator(t *testing.T) {
	if !domain.AfterSupervisor(nil).None() {
		t.Error("a drained supervisor chained a step")
	}
	if got := domain.AfterSupervisor(context.Canceled); got.Step != domain.StepIntegrate {
		t.Errorf("a failed supervisor chained %+v, want the integrator", got)
	}
}
