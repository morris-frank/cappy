// Package gitworktree takes a worktree the operator cut back off disk when
// its branch is finished with: one `git worktree remove` under the
// repository's own .worktrees directory, and the branch's ref after it.
//
// It is the board's destructive act, x for one tree and p for all of them,
// and it is deliberately the narrowest one available: the
// board refuses everything but a tidy-band branch whose tree cappy cut, is
// clean, and is pushed (domain.RemovableWorktree), and this package then runs
// `git worktree remove` *without* --force, so git's own refusal of a dirty or
// untracked tree stands behind that rule rather than being talked past.
//
// The operator's own worktrees are not fenced, which is internal/platform/fence's
// rule read the other way: one cut in the repository's own .worktrees must
// reach the board as that branch, which the workspace walk's skip of every dot
// directory already buys. A failed worktree is reported on the board,
// because a dashboard that crashes on a failed checkout loses the rows
// explaining why. Enforced by this package's tests and by
// internal/workspace/adapter/tui's test that a failed worktree is reported.
package gitworktree

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// Dir is the directory, relative to the repository, that operator worktrees are
// cut inside. The constant is the domain's: the board's removal rule refuses a
// tree anywhere else, so where cappy cuts and where cappy will remove have to
// be one fact rather than two that agree today.
const Dir = domain.WorktreeDir

// Worktrees removes worktrees and their branches for the board, by shelling
// out to git: the pinned go-git (v6.0.0-alpha.5) has linked-worktree support
// only under x/plumbing/worktree — an experimental path, on an alpha module,
// over billy filesystems rather than over the repository the way every other
// go-git call here works. What would bring go-git here: that API leaving x/.
type Worktrees struct{}

// New builds a Worktrees.
func New() Worktrees { return Worktrees{} }

// Remove takes a worktree back off disk: `git worktree remove`, which deletes
// the directory and the administrative entry that points at it, and leaves the
// branch itself alone. Nothing here deletes a ref — a removed worktree is a
// checkout the operator no longer needs, never a decision that the branch is
// over.
//
// Deliberately no --force. Every caller is meant to have asked
// domain.RemovableWorktree first, and git's own refusal of a tree with
// modifications or untracked files in it is the second gate behind that one:
// the two would have to be wrong in the same direction at the same moment for
// work to be lost, and a --force here would make cappy's rule the only thing
// standing between a keystroke and somebody's afternoon.
func (Worktrees) Remove(ctx context.Context, repoPath, worktreePath string) error {
	if repoPath == "" || worktreePath == "" {
		return fmt.Errorf("gitworktree: need a repository and a worktree, got %q and %q", repoPath, worktreePath)
	}

	cmd := exec.CommandContext(ctx, "git", "-C", repoPath, "worktree", "remove", worktreePath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gitworktree: git worktree remove %q: %w: %s",
			worktreePath, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// DeleteBranch deletes a branch's ref, for the board's prune once its tree is
// gone: `git branch -D`, and never for a branch still checked out anywhere,
// which git refuses whatever the flag.
//
// -D rather than -d, and that is the one force in this package: -d asks
// whether the tip is contained in HEAD or the upstream, which a squash merge
// never is, so it would refuse exactly the leftovers prune exists for. The gate
// is domain.DeletableBranch — merged, and nothing unpushed — asked before this
// is called.
func (Worktrees) DeleteBranch(ctx context.Context, repoPath, branch string) error {
	if repoPath == "" || branch == "" {
		return fmt.Errorf("gitworktree: need a repository and a branch, got %q and %q", repoPath, branch)
	}

	cmd := exec.CommandContext(ctx, "git", "-C", repoPath, "branch", "-D", branch)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("gitworktree: git branch -D %s: %w: %s", branch, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
