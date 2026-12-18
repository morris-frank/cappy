package progress_test

import (
	"testing"

	"github.com/morris-frank/cappy/internal/platform/progress"
)

// oneReporter is what the composition root actually is: a single set of
// counters that a stage-shaped operation and two account sweeps all report to.
type oneReporter struct {
	stages   []progress.Stage
	total    int
	accounts []progress.Account
}

func (r *oneReporter) Stage(stage progress.Stage)     { r.stages = append(r.stages, stage) }
func (r *oneReporter) Accounts(total int)             { r.total += total }
func (r *oneReporter) AccountRead(a progress.Account) { r.accounts = append(r.accounts, a) }

// TestOneReporterServesBothPorts is the reason this package exists. Two sweeps
// over the same accounts used to report through two ports whose methods differed
// only in which package their parameter types came from, so the second one
// reached the shared counters through a wrapper — one method name cannot carry
// two signatures. With one vocabulary, the same value is handed to both
// directly, and a third caller of a different shape reports to it too.
func TestOneReporterServesBothPorts(t *testing.T) {
	reporter := &oneReporter{}

	var first progress.Sweep = reporter
	var second progress.Sweep = reporter
	var stages progress.Stages = reporter

	first.Accounts(2)
	first.AccountRead(progress.Account{UPN: "a@example.com", Status: progress.StatusOK, Found: 3})
	second.Accounts(2)
	second.AccountRead(progress.Account{UPN: "a@example.com", Status: progress.StatusSkipped, Reason: "no folder"})
	stages.Stage(progress.StageUploading)

	if reporter.total != 4 {
		t.Errorf("total = %d, want 4 — both sweeps add to one count", reporter.total)
	}
	if len(reporter.accounts) != 2 {
		t.Fatalf("accounts = %d, want 2", len(reporter.accounts))
	}
	if reporter.accounts[1].Reason != "no folder" {
		t.Errorf("Reason = %q, want the second sweep's own reason", reporter.accounts[1].Reason)
	}
	if len(reporter.stages) != 1 || reporter.stages[0] != progress.StageUploading {
		t.Errorf("stages = %v, want [uploading]", reporter.stages)
	}
}

// TestNopSatisfiesEveryPort keeps the promise every caller relies on: it
// substitutes Nop rather than nil-checking, and one Nop covers both shapes.
func TestNopSatisfiesEveryPort(t *testing.T) {
	var sweep progress.Sweep = progress.Nop{}
	var stages progress.Stages = progress.Nop{}

	// Must not panic, and must ask nothing of its caller.
	sweep.Accounts(1)
	sweep.AccountRead(progress.Account{})
	stages.Stage(progress.StageQueued)
}
