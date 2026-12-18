package gogit

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/morris-frank/cappy/internal/platform/filestamp"
	"github.com/morris-frank/cappy/internal/platform/gitdir"
)

// Stamp is what Read reads of the repository at path, as it stands now: the
// shared directory's HEAD, config (remotes and upstreams), packed-refs and
// every loose ref, and each linked worktree's HEAD, gitdir and lock. Objects
// are not stamped, since an object is its hash and a ref names it; nor is
// anything of a working tree, which Read never reads.
func (Reader) Stamp(ctx context.Context, path string) (string, bool, error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	common, err := gitdir.CommonDir(path)
	if err != nil {
		return "", false, err
	}
	s := filestamp.New(time.Now())
	files := []string{
		filepath.Join(common, "HEAD"),
		filepath.Join(common, "config"),
		filepath.Join(common, "packed-refs"),
		filepath.Join(common, "worktrees"),
	}
	entries, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil && !os.IsNotExist(err) {
		return "", false, err
	}
	for _, entry := range entries {
		dir := filepath.Join(common, "worktrees", entry.Name())
		files = append(files, filepath.Join(dir, "HEAD"), filepath.Join(dir, "gitdir"), filepath.Join(dir, "locked"))
	}
	for _, file := range files {
		if err := s.File(file); err != nil {
			return "", false, err
		}
	}
	if err := s.Tree(filepath.Join(common, "refs"), nil); err != nil {
		return "", false, err
	}
	sum, settled := s.Sum()
	return sum, settled, nil
}
