package worktreestatus_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/morris-frank/cappy/internal/workspace/adapter/worktreestatus"
)

// git runs a git command in dir, failing the test if it does not succeed.
// Fixtures are built with the real binary so that what Count reads is what
// git wrote.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	// A commit otherwise starts a detached auto-maintenance, whose
	// maintenance.lock comes and goes under settle's walk.
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "maintenance.auto=false"}, args...)...)
	cmd.Env = append(worktreestatus.WithoutGitEnv(os.Environ()),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, filepath.Join(dir, "README.md"), "hello\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "initial")
	return dir
}

func count(t *testing.T, dir string) int {
	t.Helper()
	n, err := worktreestatus.New().Count(context.Background(), dir)
	if err != nil {
		t.Fatalf("Count: %v", err)
	}
	return n
}

func TestCount_CleanTree(t *testing.T) {
	requireGit(t)
	if got := count(t, newRepo(t)); got != 0 {
		t.Errorf("Count() = %d, want 0", got)
	}
}

func TestCount_CountsEveryKindOfChange(t *testing.T) {
	requireGit(t)
	dir := newRepo(t)

	write(t, filepath.Join(dir, "tracked.txt"), "one\n")
	git(t, dir, "add", "tracked.txt")
	git(t, dir, "commit", "-q", "-m", "add tracked")

	write(t, filepath.Join(dir, "tracked.txt"), "two\n") // modified
	write(t, filepath.Join(dir, "staged.txt"), "new\n")
	git(t, dir, "add", "staged.txt") // staged
	write(t, filepath.Join(dir, "loose.txt"), "loose\n")
	if err := os.Remove(filepath.Join(dir, "README.md")); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	if got := count(t, dir); got != 4 {
		t.Errorf("Count() = %d, want 4 (modified, staged, untracked, deleted)", got)
	}
}

// A known gap, pinned so its end is noticed: go-git v6.0.0-alpha.5 never
// consults core.ignorecase, so `Icon?` does not exclude `icons/` as git does
// on a case-insensitive checkout. When this fails, go-git folds case: flip it
// to want 1 and drop the gap from the package doc.
func TestCount_DoesNotFoldCaseInIgnoreRules(t *testing.T) {
	requireGit(t)
	dir := newRepo(t)
	git(t, dir, "config", "core.ignorecase", "true")

	write(t, filepath.Join(dir, ".gitignore"), "Icon?\n")
	git(t, dir, "add", ".gitignore")
	git(t, dir, "commit", "-q", "-m", "ignore rules")

	// "icons" matches "Icon?" only when case is folded.
	for _, name := range []string{"a.svg", "b.svg", "c.svg"} {
		write(t, filepath.Join(dir, "icons", name), "<svg/>")
	}
	write(t, filepath.Join(dir, "real-change.txt"), "this one counts\n")

	if got := count(t, dir); got != 4 {
		t.Errorf("Count() = %d, want 4 while go-git ignores core.ignorecase", got)
	}
}

// extensions.worktreeConfig is what `git worktree` sets, and a linked worktree
// is where agent lanes work, so both shapes must measure like any other tree.
func TestCount_LinkedWorktreeUnderWorktreeConfig(t *testing.T) {
	requireGit(t)
	dir := newRepo(t)
	git(t, dir, "config", "extensions.worktreeConfig", "true")
	linked := filepath.Join(t.TempDir(), "linked")
	git(t, dir, "worktree", "add", "-q", "-b", "side", linked)

	write(t, filepath.Join(linked, "README.md"), "changed\n")
	write(t, filepath.Join(linked, "untracked.txt"), "x")

	if got := count(t, linked); got != 2 {
		t.Errorf("Count(linked) = %d, want 2 (modified, untracked)", got)
	}
	if got := count(t, dir); got != 0 {
		t.Errorf("Count(main) = %d, want 0; the linked worktree's changes leaked", got)
	}
}

// A filename containing a newline would split one record into two under
// line-oriented parsing, and inflate the count.
func TestCount_HandlesAwkwardFilenames(t *testing.T) {
	requireGit(t)
	dir := newRepo(t)

	write(t, filepath.Join(dir, "two\nlines.txt"), "x")
	write(t, filepath.Join(dir, `quo"ted.txt`), "x")

	if got := count(t, dir); got != 2 {
		t.Errorf("Count() = %d, want 2", got)
	}
}

// The point of measuring in process: macOS ships no git until the Command
// Line Tools are installed, and a board must not need them.
func TestCount_NeedsNoGitBinary(t *testing.T) {
	requireGit(t)
	dir := newRepo(t)
	write(t, filepath.Join(dir, "changed.txt"), "x")

	t.Setenv("PATH", "")
	if got := count(t, dir); got != 1 {
		t.Errorf("Count() = %d, want 1 with no git on PATH", got)
	}
}

// Claude Code writes its own rules into .git/info/exclude, on every machine it
// runs on, and go-git's status does not read that file by itself.
func TestCount_HonoursInfoExclude(t *testing.T) {
	requireGit(t)
	dir := newRepo(t)
	write(t, filepath.Join(dir, ".git", "info", "exclude"), "**/.claude/worktrees/\n")
	write(t, filepath.Join(dir, ".claude", "worktrees", "lane", "file.txt"), "x")
	write(t, filepath.Join(dir, "real-change.txt"), "x")

	if got := count(t, dir); got != 1 {
		t.Errorf("Count() = %d, want 1; info/exclude was not honoured", got)
	}
}

func TestCount_NotARepositoryIsAnError(t *testing.T) {
	requireGit(t)
	if _, err := worktreestatus.New().Count(context.Background(), t.TempDir()); err == nil {
		t.Error("Count() = nil error for a directory that is not a repository")
	}
}

// TestCount_IgnoresInheritedGitEnv is the regression for a defect the
// repository's own pre-push hook found: git sets GIT_DIR, GIT_WORK_TREE and
// GIT_INDEX_FILE for the hooks it runs, and those beat -C. A cappy invoked from
// a hook measured the hook's repository, or failed with "must be run in a work
// tree" — and a failed measurement leaves the tree unmeasured, which the board
// draws as "not known" on every row at once.
func TestCount_IgnoresInheritedGitEnv(t *testing.T) {
	requireGit(t)
	dir := newRepo(t)
	write(t, filepath.Join(dir, "changed.txt"), "x")

	elsewhere := newRepo(t)
	t.Setenv("GIT_DIR", filepath.Join(elsewhere, ".git"))
	t.Setenv("GIT_WORK_TREE", elsewhere)

	if got := count(t, dir); got != 1 {
		t.Errorf("Count() = %d, want 1; an inherited GIT_DIR redirected the measurement", got)
	}
}

func TestWithoutGitEnv(t *testing.T) {
	got := worktreestatus.WithoutGitEnv([]string{"PATH=/bin", "GIT_DIR=/tmp/x", "HOME=/home", "GIT_WORK_TREE=/tmp"})
	want := []string{"PATH=/bin", "HOME=/home"}

	if len(got) != len(want) {
		t.Fatalf("WithoutGitEnv() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("WithoutGitEnv()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}
