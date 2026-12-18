package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/claudeproj"
	workspaceapp "github.com/morris-frank/cappy/internal/workspace/app"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// A launch under a rotation member keeps its transcript and its registry entry
// in that member's CLAUDE_CONFIG_DIR, not ~/.claude. The board and chat's
// /tasks must both see it running, by burnRoots' rule.
func TestARotationMembersRunningSessionReachesTheBoardAndTheTasksCount(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "mario")
	initRepo(t, repo)

	ambient, member := t.TempDir(), t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv(workspaceapp.EnvRoot, root)
	t.Setenv(envStatusSources, "agents")
	t.Setenv(agentrun.EnvClaudeCredentials, ambient+string(filepath.ListSeparator)+member)

	projects := filepath.Join(member, "projects", claudeproj.Dir(repo))
	if err := os.MkdirAll(projects, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projects, "rotated.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	registry := filepath.Join(member, "sessions")
	if err := os.MkdirAll(registry, 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"pid":%d,"sessionId":"rotated","cwd":%q}`, os.Getpid(), repo)
	if err := os.WriteFile(filepath.Join(registry, strconv.Itoa(os.Getpid())+".json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	board, err := newBoardSource(boardKept{}).Collect(context.Background())
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	running := 0
	for _, r := range board.Repos {
		for _, branch := range r.Branches {
			for _, agent := range branch.Agents {
				if agent.Live == workspacedomain.LivenessRunning {
					running++
				}
			}
		}
	}
	if running != 1 {
		t.Errorf("board running = %d, want the rotation member's one session", running)
	}
}
