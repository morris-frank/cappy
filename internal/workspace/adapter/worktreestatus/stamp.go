package worktreestatus

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/morris-frank/cappy/internal/platform/filestamp"
	"github.com/morris-frank/cappy/internal/platform/gitdir"
)

// Stamp is what Count reads of the working tree at path, as it stands now:
// every path under the tree but its .git, the checkout's own HEAD and index,
// the refs HEAD may name, the repository's config and info/exclude, and the
// system and global git config naming the excludes Count applies.
//
// Not stamped: the global excludes file those configs name, which go-git
// finds without saying where. A rule changed there alone is counted when
// anything else in the tree moves.
//
// The walk is every path's stat, ignored or not, and none of its bytes: a
// tree's ignored build output is walked, and a write to it counts again for
// nothing, which costs a count and never a wrong one. It is bounded as Count
// is, for the same stalled volume.
func (c Counter) Stamp(ctx context.Context, path string) (string, bool, error) {
	type result struct {
		sum     string
		settled bool
	}
	r, err := bounded(ctx, c.timeout, "stamp", path, func() (result, error) {
		sum, settled, err := stamp(path)
		return result{sum, settled}, err
	})
	return r.sum, r.settled, err
}

func stamp(path string) (string, bool, error) {
	own, err := gitdir.Dir(path)
	if err != nil {
		return "", false, err
	}
	common, err := gitdir.CommonDir(path)
	if err != nil {
		return "", false, err
	}
	s := filestamp.New(time.Now())
	files := []string{
		filepath.Join(own, "HEAD"),
		filepath.Join(own, "index"),
		filepath.Join(common, "config"),
		filepath.Join(common, "packed-refs"),
		filepath.Join(common, "info", "exclude"),
		"/etc/gitconfig",
	}
	if home, err := os.UserHomeDir(); err == nil {
		files = append(files, filepath.Join(home, ".gitconfig"))
	}
	for _, file := range files {
		if err := s.File(file); err != nil {
			return "", false, err
		}
	}
	if err := s.Tree(filepath.Join(common, "refs"), nil); err != nil {
		return "", false, err
	}
	dotGit := filepath.Join(path, ".git")
	if err := s.Tree(path, func(p string) bool { return p == dotGit }); err != nil {
		return "", false, err
	}
	sum, settled := s.Sum()
	return sum, settled, nil
}
