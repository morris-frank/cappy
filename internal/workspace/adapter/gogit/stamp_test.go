package gogit_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workspace/adapter/gogit"
	"github.com/morris-frank/cappy/internal/workspace/app"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// settle moves every path under root an hour back, as a repository nobody
// has written lately is. A path git's background maintenance removes mid-walk,
// such as objects/maintenance.lock, is skipped.
func settle(t *testing.T, root string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	if err := filepath.Walk(root, func(path string, _ os.FileInfo, err error) error {
		if err == nil {
			err = os.Chtimes(path, old, old)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}); err != nil {
		t.Fatalf("settle: %v", err)
	}
}

func stamp(t *testing.T, dir string) (string, bool) {
	t.Helper()
	s, settled, err := gogit.NewReader().Stamp(t.Context(), dir)
	if err != nil {
		t.Fatalf("Stamp: %v", err)
	}
	return s, settled
}

// Every write Read would see moves the stamp, and a working-tree edit, which
// Read does not read, leaves it.
func TestStamp_MovesOnEveryWriteReadReads(t *testing.T) {
	requireGit(t)
	for name, write := range map[string]func(t *testing.T, repo string){
		"commit":      func(t *testing.T, repo string) { commit(t, repo, "a.txt", "a\n", "a") },
		"branch":      func(t *testing.T, repo string) { gitCmd(t, repo, "branch", "topic") },
		"ref move":    func(t *testing.T, repo string) { gitCmd(t, repo, "update-ref", "refs/remotes/origin/main", "HEAD~1") },
		"packed refs": func(t *testing.T, repo string) { gitCmd(t, repo, "pack-refs", "--all") },
		"switch":      func(t *testing.T, repo string) { gitCmd(t, repo, "switch", "-q", "-c", "other") },
		"worktree add": func(t *testing.T, repo string) {
			gitCmd(t, repo, "worktree", "add", "-q", filepath.Join(t.TempDir(), "wt"))
		},
		"upstream set": func(t *testing.T, repo string) {
			gitCmd(t, repo, "config", "branch.main.merge", "refs/heads/elsewhere")
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo, _ := clonedRepo(t)
			commit(t, repo, "b.txt", "b\n", "b")
			settle(t, repo)
			before, settled := stamp(t, repo)
			if !settled {
				t.Fatal("a repository untouched for an hour is not settled")
			}
			if again, _ := stamp(t, repo); again != before {
				t.Fatal("two stamps of an unwritten repository differ")
			}
			write(t, repo)
			if after, _ := stamp(t, repo); after == before {
				t.Error("the stamp did not move")
			}
		})
	}

	t.Run("working-tree edit", func(t *testing.T) {
		repo, _ := clonedRepo(t)
		settle(t, repo)
		before, _ := stamp(t, repo)
		writeFile(t, filepath.Join(repo, "README.md"), "edited\n")
		if after, _ := stamp(t, repo); after != before {
			t.Error("an edit Read never reads moved the stamp")
		}
	})
}

// counted is a RepoReader counting its reads.
type counted struct {
	gogit.Reader
	mu    sync.Mutex
	reads int
}

func (c *counted) Read(ctx context.Context, path string) (domain.Repo, error) {
	c.mu.Lock()
	c.reads++
	c.mu.Unlock()
	return c.Reader.Read(ctx, path)
}

// A board's second read of an unchanged repository reads nothing through
// go-git, and a commit between two reads is seen by the second.
func TestKeptRead_ReadsOnlyARepositoryThatChanged(t *testing.T) {
	requireGit(t)
	repo, _ := clonedRepo(t)
	settle(t, repo)
	reader := &counted{}
	kept := app.KeepRepos(reader, reader.Reader)

	for range 2 {
		if _, err := kept.Read(context.Background(), repo); err != nil {
			t.Fatalf("Read: %v", err)
		}
	}
	if reader.reads != 1 {
		t.Fatalf("read %d times, want an unchanged repository read once", reader.reads)
	}

	commit(t, repo, "c.txt", "c\n", "seen")
	got, err := kept.Read(context.Background(), repo)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if head := branchNamed(t, got, "main").Head.Subject; head != "seen" {
		t.Errorf("main's head = %q after a commit, want %q", head, "seen")
	}
}
