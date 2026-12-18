package adapter_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/morris-frank/cappy/internal/workloop/adapter"
)

// The schedule is installed while the host enables any mario-loop-* timer or
// path unit, inactive while it enables none, and unknown, never inactive,
// where there is no host directory to read.
func TestTheScheduleIsTheHostsEnabledLoopUnits(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	enable := func(wants, unit string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, wants), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, wants, unit), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if installed, err := (adapter.HostUnits{Dir: dir}).Installed(ctx); installed || err != nil {
		t.Errorf("no wants directories: %v, %v; want not installed", installed, err)
	}
	enable("timers.target.wants", "apt-daily.timer")
	if installed, err := (adapter.HostUnits{Dir: dir}).Installed(ctx); installed || err != nil {
		t.Errorf("only another timer: %v, %v; want not installed", installed, err)
	}
	enable("paths.target.wants", "mario-loop-plan-on-task.path")
	if installed, err := (adapter.HostUnits{Dir: dir}).Installed(ctx); !installed || err != nil {
		t.Errorf("a loop path unit enabled: %v, %v; want installed", installed, err)
	}

	if _, err := (adapter.HostUnits{}).Installed(ctx); err == nil {
		t.Error("no host directory read as an answer")
	}
	if _, err := (adapter.HostUnits{Dir: filepath.Join(dir, "absent")}).Installed(ctx); err == nil {
		t.Error("a host directory that is not there read as an answer")
	}
}
