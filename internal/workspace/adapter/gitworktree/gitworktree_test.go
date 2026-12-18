package gitworktree_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/workspace/adapter/gitworktree"
)

// initRepo makes t.TempDir() a real git repository with one commit on "main"
// and one further branch nothing has checked out — which is the board's dead
// end, reproduced. No network, and no dependency on the machine's git config.
func initRepo(t *testing.T, branches ...string) string {
	t.Helper()

	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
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
	for _, branch := range branches {
		run("branch", branch)
	}
	return dir
}

// addWorktree cuts branch's worktree under the repository's own .worktrees,
// where the board's removal rule allows one.
func addWorktree(t *testing.T, repo, branch string) string {
	t.Helper()
	dir := filepath.Join(repo, gitworktree.Dir, branch)
	if out, err := exec.CommandContext(context.Background(),
		"git", "-C", repo, "worktree", "add", dir, branch).CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v: %s", err, out)
	}
	return dir
}

func TestRemoveTakesTheWorktreeBackOffDiskAndLeavesTheBranch(t *testing.T) {
	repo := initRepo(t, "object-store")
	worktrees := gitworktree.New()

	dir := addWorktree(t, repo, "object-store")

	if err := worktrees.Remove(context.Background(), repo, dir); err != nil {
		t.Fatalf("remove: %v", err)
	}

	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the worktree is still on disk: %v", err)
	}

	// A removed worktree is a checkout the operator no longer needs, never a
	// decision that the branch is over.
	out, err := exec.CommandContext(context.Background(),
		"git", "-C", repo, "branch", "--list", "object-store").Output()
	if err != nil {
		t.Fatalf("branch --list: %v", err)
	}
	if !strings.Contains(string(out), "object-store") {
		t.Error("removing the worktree deleted the branch")
	}
}

// The board refuses a dirty tree before it asks, and git refuses one after: no
// --force is what keeps the second gate standing behind the first, so the two
// would both have to be wrong at once for work to be lost.
func TestRemoveRefusesATreeWithUncommittedWork(t *testing.T) {
	repo := initRepo(t, "object-store")
	worktrees := gitworktree.New()

	dir := addWorktree(t, repo, "object-store")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := worktrees.Remove(context.Background(), repo, dir); err == nil {
		t.Fatal("a modified worktree was removed")
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Errorf("the operator's work is gone: %v", err)
	}
}

func TestRemoveNeedsARepositoryAndAWorktree(t *testing.T) {
	if err := gitworktree.New().Remove(context.Background(), "", ""); err == nil {
		t.Fatal("an empty removal was attempted")
	}
}

func TestDeleteBranchDeletesTheRefOnceItsTreeIsGone(t *testing.T) {
	repo := initRepo(t, "object-store")
	worktrees := gitworktree.New()

	dir := addWorktree(t, repo, "object-store")
	if err := worktrees.DeleteBranch(context.Background(), repo, "object-store"); err == nil {
		t.Fatal("a branch checked out in a worktree was deleted")
	}
	if err := worktrees.Remove(context.Background(), repo, dir); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := worktrees.DeleteBranch(context.Background(), repo, "object-store"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	out, err := exec.CommandContext(context.Background(),
		"git", "-C", repo, "branch", "--list", "object-store").Output()
	if err != nil {
		t.Fatalf("branch --list: %v", err)
	}
	if strings.TrimSpace(string(out)) != "" {
		t.Errorf("the branch is still there: %q", out)
	}
}
