package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/oldnames"
)

// The desk rollover's acceptance example: a Mac on the last mario-named
// release, its cappy.env holding MARIO_WORKER_URL and `watch` running under
// mario.cappy, ends on the new layout at its first start of this release with
// nobody touching it: the config read from ~/.config/cappy/cappy.env, which
// holds CAPPY_WORKER_URL, and `watch` under com.maurice-frank.cappy, the former
// label booted out last.
func TestADeskOnTheOldLayoutEndsOnTheNewOne(t *testing.T) {
	s, fake := testDeskService(t, "/Applications/Cappy.app/Contents/MacOS/cappy")
	home := s.home
	t.Setenv("HOME", home)
	old := filepath.Join(home, ".config", "mario")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "cappy.env"), []byte("# the desk's worker\nMARIO_WORKER_URL=https://worker.example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	agents := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agents, "mario.cappy.plist"), []byte("<plist/>"), 0o644); err != nil {
		t.Fatal(err)
	}

	// What `watch` does first.
	if err := oldnames.MoveDesk(home); err != nil {
		t.Fatalf("MoveDesk: %v", err)
	}
	env := map[string]string{}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	set := func(k, v string) error { env[k] = v; return nil }
	if err := loadEnvFile(home, lookup, set); err != nil {
		t.Fatalf("loadEnvFile: %v", err)
	}
	moved, err := adopt(context.Background(), func(k string) string {
		if k == "XPC_SERVICE_NAME" {
			return "mario.cappy"
		}
		return ""
	}, s)
	if err != nil || !moved {
		t.Fatalf("adopt = %t, %v; want the desk moved", moved, err)
	}

	if env["CAPPY_WORKER_URL"] != "https://worker.example" {
		t.Errorf("CAPPY_WORKER_URL = %q, want the old file's worker", env["CAPPY_WORKER_URL"])
	}
	body, err := os.ReadFile(filepath.Join(home, ".config", "cappy", "cappy.env"))
	if err != nil || !bytes.Contains(body, []byte("CAPPY_WORKER_URL=https://worker.example\n")) || bytes.Contains(body, []byte("MARIO_")) {
		t.Errorf("~/.config/cappy/cappy.env = %q (%v), want its key written CAPPY_", body, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("~/.config/mario is still there (%v)", err)
	}
	plist, err := os.ReadFile(filepath.Join(agents, "com.maurice-frank.cappy.plist"))
	if err != nil || !strings.Contains(string(plist), "<string>com.maurice-frank.cappy</string>") {
		t.Errorf("new plist = %q (%v), want the com.maurice-frank.cappy label", plist, err)
	}
	if _, err := os.Stat(filepath.Join(agents, "mario.cappy.plist")); !os.IsNotExist(err) {
		t.Errorf("the former plist is still there (%v)", err)
	}
	calls := strings.Join(fake.calls, "\n")
	boot, out := strings.Index(calls, "bootstrap gui/501 "), strings.LastIndex(calls, "bootout gui/501/mario.cappy")
	if boot < 0 || out < boot || !strings.HasSuffix(calls, "bootout gui/501/mario.cappy") {
		t.Errorf("launchctl calls %q; want the new label bootstrapped, the former booted out last", fake.calls)
	}

	// A second start finds nothing left to move.
	fake.calls = nil
	if err := oldnames.MoveDesk(home); err != nil {
		t.Fatal(err)
	}
	if moved, _ := adopt(context.Background(), func(string) string { return "com.maurice-frank.cappy" }, s); moved || len(fake.calls) != 0 {
		t.Errorf("a desk already moved was moved again: %q", fake.calls)
	}
}
