package domain

import (
	"errors"
	"fmt"
	"path/filepath"
)

// WorktreeDir is the directory, relative to a repository, that the operator's
// own worktrees are cut inside — and the only place one may be removed from.
//
// Deliberately not internal/platform/fence, and deliberately dotted. A fence is
// where an agent run's worktrees go, and the workspace walk skips it whole so a
// run is never counted as a project; this one is the operator's, it belongs to
// the repository it came from rather than to the workspace, and the walk skips
// every dot directory already — so a new tree reaches the board as what it is,
// a branch of its repository, rather than as a fifteenth project.
//
// It lives here rather than in the adapter that runs `git worktree add` because
// the board's removal rule is about it: a tree somewhere else is one cappy did
// not cut, and cutting is the only claim cappy has to removing anything.
const WorktreeDir = ".worktrees"

// ErrNotRemovable is what every refusal below wraps, so a caller can tell
// "mario will not do this" from "mario tried and git said no".
var ErrNotRemovable = errors.New("worktree not removable")

// RemovableWorktree reports whether branch's worktree may be removed on a
// keystroke, returning nil when it may and a refusal naming the reason when it
// may not.
//
// It bounds the board's destructive acts, x and p, so the rule is a fail-closed
// enumeration of what makes a tree *disposable* rather than a list of what
// makes one precious: the band has to say the branch is finished with, the tree
// has to be one cappy cut, and everything in it has to exist somewhere else.
// A tree cappy could not measure is refused with the dirty ones — an unmeasured
// tree is not a clean one, which is the rule Worktree.DirtyKnown exists for, and
// the direction to be wrong in is the one that keeps the work.
//
// band is passed rather than derived because it is the row's own classification
// and the key is an affordance on a tidy row; deriving it here would give the
// same branch two bands the moment Signals and this disagreed.
//
// Enforced by this package's tests, one case per reason, and by the board's
// and gitworktree's beside it in internal/workspace/adapter; the same packages'
// tests bound p and DeletableBranch.
func RemovableWorktree(repo Repo, branch Branch, band Band) error {
	refuse := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s: %s", ErrNotRemovable, branch.Name, fmt.Sprintf(format, args...))
	}

	if band != BandTidy {
		return refuse("it is %s work, not tidying", band.Label())
	}

	wt := branch.Worktree
	switch {
	case wt == nil:
		return refuse("nothing is checked out")
	case wt.Main:
		return refuse("it is the repository's own working tree")
	case wt.Locked:
		return refuse("the worktree is locked")
	case filepath.Dir(filepath.Clean(wt.Path)) != filepath.Join(repo.Path, WorktreeDir):
		return refuse("%s is not under %s", wt.Path, filepath.Join(repo.Path, WorktreeDir))
	case !wt.DirtyKnown:
		return refuse("%s could not be measured", wt.Path)
	case wt.Dirty > 0:
		return refuse("%d uncommitted or untracked paths in %s", wt.Dirty, wt.Path)
	}

	switch up := branch.Upstream; {
	case up == nil:
		return refuse("the branch has never been pushed")
	case up.Gone && !branch.Merged:
		// The remote ref is gone and nothing says the work landed, so this
		// checkout may be the only copy of it left.
		return refuse("its upstream is gone and the work is not merged")
	case !up.Gone && up.Ahead > 0:
		return refuse("%d commits are not pushed", up.Ahead)
	}

	return nil
}

// DeletableBranch reports whether branch's ref may be deleted once its tree is
// pruned, returning nil when it may and a refusal naming the reason when not.
//
// It is narrower than RemovableWorktree on purpose: a removed tree is a
// checkout, and a deleted ref is the branch itself, so the ref goes only where
// its work provably lives somewhere else — merged, or an upstream that is gone
// because it was merged. A gone upstream with nothing saying the work landed is
// refused, because with the remote ref gone nothing can count what is unpushed,
// and a branch with commits the remote has never seen is never deleted.
func DeletableBranch(branch Branch) error {
	refuse := func(reason string) error {
		return fmt.Errorf("%w: %s: %s", ErrNotRemovable, branch.Name, reason)
	}

	up := branch.Upstream
	switch {
	case branch.IsDefault:
		return refuse("it is the default branch")
	case up != nil && !up.Gone && up.Ahead > 0:
		return refuse(fmt.Sprintf("%d commits are not pushed", up.Ahead))
	case !branch.Merged && up != nil && up.Gone:
		return refuse("its upstream is gone and the work is not merged")
	case !branch.Merged:
		return refuse("it is not merged")
	}
	return nil
}
