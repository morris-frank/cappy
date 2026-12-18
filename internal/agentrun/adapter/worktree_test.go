package adapter_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/platform/fence"
)

// initRepo makes t.TempDir() a real git repository with one commit on
// "main", so WorktreeCreator has a real HEAD to branch from — no network,
// no dependency on the machine's global git config.
func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-m", "initial")
	return dir
}

func TestWorktreeCreatorCreatesARealWorktree(t *testing.T) {
	root := initRepo(t)
	workspace := t.TempDir()
	dir, err := adapter.WorktreeCreator{WorkspaceRoot: workspace}.Create(context.Background(), root, "", "host-kestra")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if filepath.Base(dir) != "tasks-host-kestra" {
		t.Fatalf("dir = %q, want basename tasks-host-kestra", dir)
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Fatalf("worktree missing checked-out content: %v", err)
	}
}

// The fence is the whole reason this adapter takes a workspace root. Cutting
// the worktree beside the project put scratch space and projects in one
// namespace, and the workspace walk then reported the worktree as a project —
// `tasks-tg-18` beside fourteen of them.
func TestWorktreeCreatorCutsTheWorktreeInsideTheWorkspaceFence(t *testing.T) {
	root := initRepo(t)
	workspace := t.TempDir()

	dir, err := adapter.WorktreeCreator{WorkspaceRoot: workspace}.Create(context.Background(), root, "", "tg-18")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if want := filepath.Join(fence.Root(workspace), "tasks-tg-18"); dir != want {
		t.Errorf("Create() = %q, want %q", dir, want)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "tasks-tg-18")); !os.IsNotExist(err) {
		t.Errorf("a worktree still appeared beside the project: Stat = %v", err)
	}
}

func TestWorktreeCreatorFromNamedPrimaryBranch(t *testing.T) {
	root := initRepo(t)
	dir, err := adapter.WorktreeCreator{WorkspaceRoot: t.TempDir()}.Create(context.Background(), root, "main", "another-task")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("worktree dir missing: %v", err)
	}
}

func TestWorktreeCreatorFailsOutsideAGitRepo(t *testing.T) {
	root := t.TempDir() // not a git repo
	creator := adapter.WorktreeCreator{WorkspaceRoot: t.TempDir()}
	if _, err := creator.Create(context.Background(), root, "", "x"); err == nil {
		t.Fatal("expected an error when rootFolder is not a git working tree")
	}
}

// A creator with no workspace root has nowhere to resolve a fence against, and
// the answer is a refusal rather than the sibling directory it used to derive:
// falling back would reintroduce the shape silently, on exactly the hosts where
// nobody configured the workspace.
func TestWorktreeCreatorRefusesWithoutAWorkspaceRoot(t *testing.T) {
	root := initRepo(t)
	if _, err := (adapter.WorktreeCreator{}).Create(context.Background(), root, "", "host-kestra"); err == nil {
		t.Fatal("expected a refusal when no workspace root is configured")
	}
}
