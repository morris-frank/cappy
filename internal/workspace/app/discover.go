package app

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/fence"
)

// MaxDepth bounds how far below the workspace root a repository is looked for.
//
// Membership is a walk rather than a list because a list of places is a second
// thing to keep true, and it goes wrong silently: a repository nobody named is
// a repository the board cannot warn about. The walk is bounded so that
// pointing cappy at a large tree stays a status command rather than a full
// filesystem scan.
//
// Three is the depth the two real layouts need with one level to spare:
// /srv/agent/projects is flat (<root>/<repo>), ~/code is one level of owner
// (<root>/<owner>/<repo>). Anything filed deeper than that is not a workspace
// layout, it is somewhere a workspace happens to contain.
const MaxDepth = 3

// discovered is one repository directory found under the workspace root.
type discovered struct {
	// name is the directory's path relative to the root, slash-separated:
	// "acme/mario" under an owner layout, "tasks-tg-18" under a flat
	// one. It is the repository's identity on the board, and it is derived from
	// where the repository is rather than from what anything declared.
	name string
	path string
}

// discover walks root to MaxDepth and returns every directory that is a git
// repository, sorted by name so callers get a stable order regardless of how
// the filesystem enumerates.
//
// A directory that is a repository is not descended into. What lives inside a
// checkout belongs to that checkout — vendored dependencies, a nested module,
// the repository's own .git — and none of it is a member of the workspace in
// its own right.
//
// The workspace's own fences directory is skipped whole. What an agent run
// checks out there is a worktree of a repository the board already has a row
// for, and counting it again reports one project as two — which is what
// happened while fences were cut as siblings of the projects they came from.
//
// A missing directory contributes no repositories rather than failing: a root
// that is not checked out on this machine, or a directory removed while the
// walk was running, is not an operator error. Any other read failure is
// returned, because a root cappy is not allowed to read is a fact the operator
// needs rather than an empty board.
func discover(root string) ([]discovered, error) {
	var found []discovered
	if err := walk(root, root, 0, &found); err != nil {
		return nil, err
	}

	sort.Slice(found, func(i, j int) bool { return found[i].name < found[j].name })
	return found, nil
}

func walk(root, dir string, depth int, found *[]discovered) error {
	// Exactly one path, not every directory called "fences": under an owner
	// directory that name is somebody's actual project, and skipping it by name
	// would hide a repository the operator filed there.
	if dir == fence.Root(root) {
		return nil
	}

	// A repository has a .git entry: a directory in an ordinary checkout, a
	// file in a linked worktree. Stat accepts both, which is what lets a
	// worktree be discovered as a repository in its own right.
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		*found = append(*found, discovered{name: relSlug(root, dir), path: dir})
		return nil
	}

	if depth >= MaxDepth {
		return nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("workspace: read %s: %w", dir, err)
	}

	for _, entry := range entries {
		// Dot directories are skipped whole: they hold caches, editor state and
		// agent worktrees, none of which the operator filed there as work. A
		// symlink to a directory is walked, so a checkout kept elsewhere (the
		// vault at ~/vault) can be filed here by a link.
		if strings.HasPrefix(entry.Name(), ".") || !isDir(filepath.Join(dir, entry.Name()), entry) {
			continue
		}
		if err := walk(root, filepath.Join(dir, entry.Name()), depth+1, found); err != nil {
			return err
		}
	}
	return nil
}

// isDir is whether entry is a directory, or a symlink resolving to one.
func isDir(path string, entry os.DirEntry) bool {
	if entry.Type()&os.ModeSymlink == 0 {
		return entry.IsDir()
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// relSlug names dir by where it sits under root. The root itself being a
// repository is an ordinary case — cappy pointed straight at one checkout —
// and it is named for its own directory, since "." is not a name.
func relSlug(root, dir string) string {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." {
		return filepath.Base(dir)
	}
	return filepath.ToSlash(rel)
}

// Member is one repository of the workspace: Name is where it sits under the
// root, the board's identity for it, and Path its main checkout.
type Member struct {
	Name string
	Path string
}

// Members is the workspace's repositories as the board reads them — the walk,
// with a checkout and its linked worktrees collapsed into the one main
// checkout — for a caller outside this context that scopes work to them,
// which is the work loop validating a lane's repository set. It is the walk
// and not a second one, so a repository the board shows is one a lane may
// name and nothing else is.
func Members(root string) ([]Member, error) {
	found, err := discover(root)
	if err != nil {
		return nil, err
	}
	found = dedupeWorktrees(found)
	sort.Slice(found, func(i, j int) bool { return found[i].name < found[j].name })
	members := make([]Member, 0, len(found))
	for _, d := range found {
		members = append(members, Member{Name: d.name, Path: d.path})
	}
	return members, nil
}
