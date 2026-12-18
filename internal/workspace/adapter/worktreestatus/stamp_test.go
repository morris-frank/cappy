package worktreestatus_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workspace/adapter/worktreestatus"
	"github.com/morris-frank/cappy/internal/workspace/app"
)

// settle moves every path under root an hour back, as a working tree nobody
// has written lately is.
func settle(t *testing.T, root string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	if err := filepath.Walk(root, func(path string, _ os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(path, old, old)
	}); err != nil {
		t.Fatalf("settle: %v", err)
	}
}

func stamp(t *testing.T, dir string) (string, bool) {
	t.Helper()
	s, settled, err := worktreestatus.New().Stamp(t.Context(), dir)
	if err != nil {
		t.Fatalf("Stamp: %v", err)
	}
	return s, settled
}

// Every write that can change a count moves the stamp: an edit, a new file,
// a staged change, a commit, an exclude rule. A linked worktree's own index
// is its own, so it is stamped from there.
func TestStamp_MovesOnEveryWriteACountReads(t *testing.T) {
	requireGit(t)
	for name, change := range map[string]func(t *testing.T, dir string){
		"edit":      func(t *testing.T, dir string) { write(t, filepath.Join(dir, "README.md"), "edited\n") },
		"untracked": func(t *testing.T, dir string) { write(t, filepath.Join(dir, "deep", "new.txt"), "n\n") },
		"staged": func(t *testing.T, dir string) {
			git(t, dir, "rm", "-q", "--cached", "README.md")
		},
		"commit":  func(t *testing.T, dir string) { git(t, dir, "commit", "-q", "--allow-empty", "-m", "empty") },
		"exclude": func(t *testing.T, dir string) { write(t, filepath.Join(dir, ".git", "info", "exclude"), "*.md\n") },
	} {
		t.Run(name, func(t *testing.T) {
			dir := newRepo(t)
			settle(t, dir)
			before, settled := stamp(t, dir)
			if !settled {
				t.Fatal("a tree untouched for an hour is not settled")
			}
			if again, _ := stamp(t, dir); again != before {
				t.Fatal("two stamps of an unwritten tree differ")
			}
			change(t, dir)
			if after, _ := stamp(t, dir); after == before {
				t.Error("the stamp did not move")
			}
		})
	}

	t.Run("linked worktree's index", func(t *testing.T) {
		dir := newRepo(t)
		linked := filepath.Join(t.TempDir(), "linked")
		git(t, dir, "worktree", "add", "-q", "-b", "side", linked)
		settle(t, dir)
		settle(t, linked)
		before, _ := stamp(t, linked)
		git(t, linked, "rm", "-q", "--cached", "README.md")
		if after, _ := stamp(t, linked); after == before {
			t.Error("the linked worktree's staged change did not move its stamp")
		}
	})
}

// A kept count is the count held while the tree is unwritten, and a file
// written between two counts is counted by the second.
func TestKeptCount_SeesAWriteBetweenTwoCounts(t *testing.T) {
	requireGit(t)
	dir := newRepo(t)
	settle(t, dir)
	counter := worktreestatus.New()
	kept := app.KeepTrees(counter, counter)

	for range 2 {
		if n, err := kept.Count(t.Context(), dir); err != nil || n != 0 {
			t.Fatalf("Count = %d, %v, want a clean tree", n, err)
		}
	}
	write(t, filepath.Join(dir, "new.txt"), "n\n")
	if n, err := kept.Count(t.Context(), dir); err != nil || n != 1 {
		t.Errorf("Count = %d, %v after a file was written, want 1", n, err)
	}
}
