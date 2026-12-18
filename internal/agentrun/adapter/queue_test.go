package adapter_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
)

// fakeOutcomes stands in for the run log the composition root binds. It
// answers from a set of (tool, location, hash) triples, which is exactly what
// runlog's Finder scans its store for.
type fakeOutcomes struct {
	recorded map[string]bool
	asked    int
	err      error
}

func (f *fakeOutcomes) ConsumedBy(_ context.Context, tool, location, hash string) (bool, error) {
	f.asked++
	if f.err != nil {
		return false, f.err
	}
	return f.recorded[tool+"\x00"+location+"\x00"+hash], nil
}

// recordLaunch marks the claim at path as one an agent launch already finished,
// hashing the file the way a launch hashes the prompt it was handed.
func (f *fakeOutcomes) recordLaunch(t *testing.T, path string) {
	t.Helper()
	hash, err := contenthash.File(path)
	if err != nil {
		t.Fatalf("hash %s: %v", path, err)
	}
	if f.recorded == nil {
		f.recorded = map[string]bool{}
	}
	f.recorded[agentrun.ToolAgentLaunch+"\x00"+path+"\x00"+hash] = true
}

// noOutcomes is a run log that has recorded nothing, which is every test here
// whose claim has not finished.
func noOutcomes() *fakeOutcomes { return &fakeOutcomes{} }

// claim places a task in started/ directly, the state the retired picker's
// rename left behind and the only one Recover and ListRunning read.
func claim(t *testing.T, q adapter.Queue, task domain.Task) string {
	t.Helper()
	if err := q.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	path := filepath.Join(q.Dir, "started", task.Date.Format("2006-01-02")+" "+task.ID+".md")
	if err := os.WriteFile(path, []byte(task.Prompt), 0o644); err != nil {
		t.Fatalf("place claim %s: %v", task.ID, err)
	}
	return path
}

func TestListRunningReportsAnUnfinishedClaim(t *testing.T) {
	q := adapter.Queue{Dir: t.TempDir(), Outcomes: noOutcomes()}
	claim(t, q, domain.Task{ID: "running-one", Date: time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC), Prompt: "x"})
	running, err := q.ListRunning(context.Background())
	if err != nil {
		t.Fatalf("ListRunning: %v", err)
	}
	if len(running) != 1 || running[0].ID != "running-one" {
		t.Fatalf("running = %+v", running)
	}
}

// TestRecoverDrainsAClaimWhoseLaunchWasRecorded is the defect this package
// carried: nothing ever moved a file out of started/, so a claim stayed there
// after its agent had finished and every reader of the directory read it as
// work in flight. The outcome lives in the run log, so reconciling against it
// is the only thing that can tell the two apart.
func TestRecoverDrainsAClaimWhoseLaunchWasRecorded(t *testing.T) {
	dir := t.TempDir()
	outcomes := noOutcomes()
	q := adapter.Queue{Dir: dir, Outcomes: outcomes}
	date := time.Date(2026, 8, 21, 0, 0, 0, 0, time.UTC)
	path := claim(t, q, domain.Task{ID: "tg-18", Date: date, Prompt: "vault do a filing run over the inbox"})

	// Before the launch records anything, the claim is genuinely in flight.
	inFlight, err := q.Recover(context.Background())
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(inFlight) != 1 || inFlight[0].Status != domain.StatusStarted {
		t.Fatalf("recovered = %+v, want one StatusStarted claim", inFlight)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("an unfinished claim must stay on disk: %v", err)
	}

	outcomes.recordLaunch(t, path)

	drained, err := q.Recover(context.Background())
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(drained) != 1 || drained[0].ID != "tg-18" {
		t.Fatalf("recovered = %+v, want the finished claim reported once", drained)
	}
	if drained[0].Status != domain.StatusDone {
		t.Errorf("status = %v, want StatusDone", drained[0].Status)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("finished claim still in started/: err = %v, want not-exist", err)
	}

	// And it is gone for good, rather than reported done on every later call.
	after, err := q.Recover(context.Background())
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(after) != 0 {
		t.Errorf("recovered = %+v after draining, want nothing left", after)
	}
}

// TestListRunningExcludesFinishedWork is the same defect seen from the surface
// that showed it: /cancel and the running-work view listed every task ever
// claimed, forever, because ListRunning reported the directory rather than the
// state.
func TestListRunningExcludesFinishedWork(t *testing.T) {
	dir := t.TempDir()
	outcomes := noOutcomes()
	q := adapter.Queue{Dir: dir, Outcomes: outcomes}
	date := time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC)
	outcomes.recordLaunch(t, claim(t, q, domain.Task{ID: "finished", Date: date, Prompt: "work for finished"}))
	claim(t, q, domain.Task{ID: "still-going", Date: date, Prompt: "work for still-going"})

	running, err := q.ListRunning(context.Background())
	if err != nil {
		t.Fatalf("ListRunning: %v", err)
	}
	if len(running) != 1 || running[0].ID != "still-going" {
		t.Fatalf("running = %+v, want only the task whose agent has not finished", running)
	}
}

// TestRecoverKeepsAClaimWhoseBytesDoNotMatchTheRecord pins the direction the
// reconciliation is allowed to be wrong in. A run recorded against different
// bytes — a prompt edited on disk after the claim, a record written under
// another data root — must leave the claim visible rather than drain it: a task
// wrongly reported as running is a nuisance, and a claim silently deleted is
// work nobody can find again.
func TestRecoverKeepsAClaimWhoseBytesDoNotMatchTheRecord(t *testing.T) {
	dir := t.TempDir()
	outcomes := noOutcomes()
	q := adapter.Queue{Dir: dir, Outcomes: outcomes}
	date := time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC)
	path := claim(t, q, domain.Task{ID: "edited", Date: date, Prompt: "as submitted"})
	outcomes.recordLaunch(t, path)
	if err := os.WriteFile(path, []byte("edited afterwards"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	recovered, err := q.Recover(context.Background())
	if err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if len(recovered) != 1 || recovered[0].Status != domain.StatusStarted {
		t.Fatalf("recovered = %+v, want the claim still reported as started", recovered)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("claim was drained on a hash mismatch: %v", err)
	}
}

// TestRecoverWithoutARunLogRefuses: a queue that cannot ask about outcomes
// cannot answer what is running, and answering optimistically is the bug. It
// says so rather than reporting every claim as in flight.
func TestRecoverWithoutARunLogRefuses(t *testing.T) {
	q := adapter.Queue{Dir: t.TempDir()}
	if _, err := q.Recover(context.Background()); err == nil {
		t.Fatal("Recover() error = nil for a queue with no run log, want a refusal")
	}
	if _, err := q.ListRunning(context.Background()); err == nil {
		t.Fatal("ListRunning() error = nil for a queue with no run log, want a refusal")
	}
}

// TestRecoverReportsARunLogFailureRatherThanGuessing: an unreadable run log is
// not an empty one. Draining on that answer would delete a claim because the
// store was briefly unreadable.
func TestRecoverReportsARunLogFailureRatherThanGuessing(t *testing.T) {
	dir := t.TempDir()
	q := adapter.Queue{Dir: dir, Outcomes: &fakeOutcomes{err: errors.New("store unreadable")}}
	date := time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC)
	path := claim(t, q, domain.Task{ID: "a", Date: date, Prompt: "x"})
	if _, err := q.Recover(context.Background()); err == nil {
		t.Fatal("Recover() error = nil when the run log failed, want the failure reported")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("claim removed despite an unreadable run log: %v", err)
	}
}
