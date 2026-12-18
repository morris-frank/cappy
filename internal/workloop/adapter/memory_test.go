package adapter_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/morris-frank/cappy/internal/workloop/adapter"
)

// MemAvailable is the kernel's own estimate of what a new process can take
// without swapping, which MemFree is not: page cache counts as free here.
func TestFreeMemoryIsMemAvailableAndUnreadWithoutMeminfo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "meminfo")
	meminfo := "MemTotal:        4018572 kB\nMemFree:          166380 kB\nMemAvailable:    3471248 kB\n"
	if err := os.WriteFile(path, []byte(meminfo), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, known := (adapter.MemInfo{Path: path}).Available(context.Background()); !known || got != 3471248*1024 {
		t.Fatalf("Available = %d, %v; want MemAvailable in bytes", got, known)
	}
	if _, known := (adapter.MemInfo{Path: filepath.Join(t.TempDir(), "absent")}).Available(context.Background()); known {
		t.Fatal("an absent meminfo read as known")
	}
}
