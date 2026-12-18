package handover_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/selfupdate/handover"
)

func TestWritePIDRecordsThisProcessAndCleansUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run", "serve.pid")

	remove, err := handover.WritePID(path)
	if err != nil {
		t.Fatalf("WritePID: %v", err)
	}
	if got := read(t, path); got == "" {
		t.Error("pid file is empty")
	}
	remove()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("pid file outlived the process that wrote it")
	}
}

func TestSignalSaysSoWhenThereIsNoDaemon(t *testing.T) {
	if _, err := handover.Signal(filepath.Join(t.TempDir(), "absent.pid")); !errors.Is(err, handover.ErrNoDaemon) {
		t.Fatalf("Signal error = %v, want ErrNoDaemon", err)
	}

	stale := filepath.Join(t.TempDir(), "stale.pid")
	// Pid 0 is not a process anything can signal, and a pid file that
	// outlives a SIGKILLed daemon is ordinary rather than exceptional.
	write(t, stale, "0\n")
	if _, err := handover.Signal(stale); !errors.Is(err, handover.ErrNoDaemon) {
		t.Fatalf("Signal error = %v, want ErrNoDaemon", err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // a path this test just wrote
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
