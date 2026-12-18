package adapter_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// A launch handed a workspace's members clones each at its path, so the agent
// finds them where a workstation's root holds them; a path leaving the
// directory is refused.
func TestOwnerWorktreeClonesEachHandedMemberAtItsPath(t *testing.T) {
	hub, mario := initRepo(t), initRepo(t)
	h := domain.Handoff{Repositories: []domain.HandedRepository{
		{Path: "acme/hub", Origin: hub},
		{Path: "mario", Origin: mario},
	}}
	// The worker's home is above the owner's, and searchable to it but not
	// readable.
	above := t.TempDir()
	home := filepath.Join(above, "homes", "mario-shared")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(above, 0o311); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(above, 0o700) })
	dir, err := adapter.OwnerWorktree(context.Background(), home, "task-1", h)
	if err != nil {
		t.Fatalf("OwnerWorktree: %v", err)
	}
	for _, path := range []string{"acme/hub", "mario"} {
		if _, err := os.Stat(filepath.Join(dir, path, "README.md")); err != nil {
			t.Errorf("%s not cloned: %v", path, err)
		}
	}

	one, err := adapter.OwnerWorktree(context.Background(), home, "task-3", domain.Handoff{Origin: hub})
	if err != nil {
		t.Fatalf("OwnerWorktree with an origin: %v", err)
	}
	if _, err := os.Stat(filepath.Join(one, "README.md")); err != nil {
		t.Errorf("origin not cloned: %v", err)
	}

	h.Repositories = []domain.HandedRepository{{Path: "../out", Origin: hub}}
	if _, err := adapter.OwnerWorktree(context.Background(), t.TempDir(), "task-2", h); err == nil {
		t.Error("a member path leaving the work directory was cloned")
	}
}

// sudo resets the environment ExecStarter marked, so an owner's launch marks
// its agent again, or its `backlog add` would save as the terminal's.
func TestOwnerEnvMarksTheLaunch(t *testing.T) {
	if !slices.Contains(adapter.OwnerEnv(domain.Handoff{}), domain.LaunchEnv+"=1") {
		t.Fatalf("OwnerEnv carries no %s", domain.LaunchEnv)
	}
}

// A first launch makes its owner's home with Claude's auto mode; a later one
// leaves the settings the home already has.
func TestOwnerHomeIsMadeOnceAndKeepsItsSettings(t *testing.T) {
	home := filepath.Join(t.TempDir(), "homes", "mario-ada")
	if err := adapter.OwnerHome(home); err != nil {
		t.Fatalf("OwnerHome: %v", err)
	}
	settings := filepath.Join(home, ".claude", "settings.json")
	if got, err := os.ReadFile(settings); err != nil || !strings.Contains(string(got), `"defaultMode":"auto"`) {
		t.Fatalf("settings = %q, %v; want auto mode", got, err)
	}
	if info, err := os.Stat(home); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("home mode = %v, %v; want 0700", info, err)
	}
	if err := os.WriteFile(settings, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := adapter.OwnerHome(home); err != nil {
		t.Fatalf("OwnerHome again: %v", err)
	}
	if got, _ := os.ReadFile(settings); string(got) != "{}" {
		t.Errorf("settings = %q after a second launch, want the home's own kept", got)
	}
}
