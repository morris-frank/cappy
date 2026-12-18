package adapter

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"

	"github.com/morris-frank/cappy/internal/platform/fence"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// Worktrees cuts one checkout per repository in a lane's set, all inside one
// fence under the workspace root, on a new branch started from each
// repository's own default branch on origin.
//
// It is neither of the two worktree creators already here and shares code with
// neither, for the reason those two share none with each other: an agent run's
// tree is named from a task id, the board's is named for a branch and cut
// inside the repository it belongs to, and this one is named for a lane
// branch, cut inside the workspace fence and started from what the remote
// calls the default branch rather than from whatever HEAD happens to be — a
// lane cut from the branch the last task left checked out is a lane rebasing
// against a tree nobody meant it to see. A helper spanning three would have to
// be told which of the three it was on every call.
//
// The fence is where a lane's trees go because the workspace walk skips
// exactly that directory, so a lane over three repositories does not reach the
// board as three more projects, and because a lane is no longer inside any one
// repository whose dot directory could hold it.
//
// This is cappy's fifth shell-out, and AGENTS.md requires it to name its gap
// here. The gap is the same one WorktreeCreator measured against the pinned
// go-git (v6.0.0-alpha.5): linked-worktree support exists only under
// x/plumbing/worktree — experimental, on an alpha module, over billy
// filesystems. The *reads* below are not part of that gap and are go-git's,
// because whether a branch exists and what origin/HEAD names are exactly the
// kind of fact go-git answers reliably, and doing it in process is what keeps
// "the plan is behind the tree" a value rather than a string matched out of
// git's stderr.
type Worktrees struct {
	// Root is the workspace root whose fence the trees are cut inside.
	Root string
	// From, when set, is the ref every repository's lane branch starts at
	// instead of its default branch. Empty is the default branch.
	From string
}

// Exists reports whether branch is already a local branch of repo.
func (w Worktrees) Exists(ctx context.Context, repo domain.Repository, branch string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	r, err := git.PlainOpen(repo.Checkout)
	if err != nil {
		return false, fmt.Errorf("workloop: open %s: %w", repo.Checkout, err)
	}
	_, err = r.Reference(plumbing.NewBranchReferenceName(branch), false)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, plumbing.ErrReferenceNotFound):
		return false, nil
	default:
		return false, fmt.Errorf("workloop: look for branch %s in %s: %w", branch, repo.Name, err)
	}
}

// Create cuts one tree per repository under the fence named for the branch,
// and answers where the agent starts: the tree itself for one repository, the
// fence holding them for several. It cuts every tree or none — a tree cut
// before a later one failed is removed again, with its branch, because a lane
// half cut is a branch the next wave reads as "the plan is behind the tree"
// and never retries. That rollback also shells out, running `git worktree
// remove` and `git branch -D` on the branch it just made.
func (w Worktrees) Create(ctx context.Context, branch string, repos []domain.Repository) (string, []domain.Tree, error) {
	if w.Root == "" {
		return "", nil, errors.New("workloop: refusing to cut a worktree with no workspace root to fence it in")
	}
	f, err := fence.New(w.Root, domain.Item{Branch: branch}.Slug())
	if err != nil {
		return "", nil, fmt.Errorf("workloop: %w", err)
	}
	var cut []domain.Tree
	for _, repo := range repos {
		tree, err := w.cut(ctx, f.Path(), repo, branch)
		if err != nil {
			for _, done := range cut {
				// The branch was made by the add above and holds nothing but
				// its start point, so deleting it loses no work.
				_ = exec.CommandContext(context.WithoutCancel(ctx), "git", "-C", done.Repo.Checkout, "worktree", "remove", done.Dir).Run()
				_ = exec.CommandContext(context.WithoutCancel(ctx), "git", "-C", done.Repo.Checkout, "branch", "-D", branch).Run()
			}
			return "", nil, err
		}
		cut = append(cut, tree)
	}
	if len(cut) == 1 {
		return cut[0].Dir, cut, nil
	}
	return f.Path(), cut, nil
}

func (w Worktrees) cut(ctx context.Context, fenceDir string, repo domain.Repository, branch string) (domain.Tree, error) {
	from := w.From
	if from == "" {
		var err error
		if from, err = defaultBranch(repo.Checkout); err != nil {
			return domain.Tree{}, fmt.Errorf("workloop: %s: %w", repo.Name, err)
		}
	}
	tree := filepath.Join(fenceDir, filepath.FromSlash(repo.Name))
	// git worktree add refuses a destination whose parent is missing, and a
	// repository's name is `owner/name`, so the parent is legitimately absent
	// until this lane's first tree under that owner is cut.
	if err := os.MkdirAll(filepath.Dir(tree), 0o755); err != nil {
		return domain.Tree{}, fmt.Errorf("workloop: create worktree directory: %w", err)
	}
	unlock, err := lockCheckout(repo.Checkout)
	if err != nil {
		return domain.Tree{}, fmt.Errorf("workloop: %s: %w", repo.Name, err)
	}
	// --no-track: an upstream is a .git/config write, and a wave's lanes cut
	// in parallel processes from one checkout, so all but one lost its lock.
	cmd := exec.CommandContext(ctx, "git",
		"-C", repo.Checkout, "worktree", "add", "-q", "--no-track", "-b", branch, tree, from)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	unlock()
	if err != nil {
		return domain.Tree{}, fmt.Errorf("workloop: git worktree add %q: %w: %s", tree, err, stderr.String())
	}
	return domain.Tree{Repo: repo, Dir: tree, From: from}, nil
}

// lockCheckout holds an exclusive flock keyed by checkout until unlock is
// called. Two `git worktree add`s in one checkout race on its
// .git/worktrees/<name> admin directories ("failed to read
// .git/worktrees/mario1/commondir"), whether the lanes are goroutines or
// processes; a flock serialises both, and lanes on other checkouts still cut
// in parallel. The lock file is in the temporary directory rather than the
// checkout's .git, which is a file and not a directory in a linked worktree.
func lockCheckout(checkout string) (unlock func(), err error) {
	abs, err := filepath.Abs(checkout)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", checkout, err)
	}
	sum := sha256.Sum256([]byte(abs))
	path := filepath.Join(os.TempDir(), "mario-worktree-"+hex.EncodeToString(sum[:8])+".lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", checkout, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", checkout, err)
	}
	// Closing the file releases the flock.
	return func() { _ = f.Close() }, nil
}

// Fenced answers the trees an earlier wave cut for branch under the fence
// named for it — one per repository whose tree is there and checked out on
// the branch — and where an agent resuming them starts, by Create's rule. A
// directory on another branch, or one that is not a checkout, is not this
// lane's tree and is left out rather than refused: domain.Resumable says why.
// Each tree's From is the ref a rebase goes onto, by the same rule a cut
// starts from.
func (w Worktrees) Fenced(ctx context.Context, branch string, repos []domain.Repository) (string, []domain.Tree, error) {
	if w.Root == "" {
		return "", nil, errors.New("workloop: refusing to read a fence with no workspace root to find it under")
	}
	f, err := fence.New(w.Root, domain.Item{Branch: branch}.Slug())
	if err != nil {
		return "", nil, fmt.Errorf("workloop: %w", err)
	}
	var found []domain.Tree
	for _, repo := range repos {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		dir := filepath.Join(f.Path(), filepath.FromSlash(repo.Name))
		r, err := git.PlainOpen(dir)
		if err != nil {
			continue
		}
		head, err := r.Head()
		if err != nil || head.Name() != plumbing.NewBranchReferenceName(branch) {
			continue
		}
		from := w.From
		if from == "" {
			if from, err = defaultBranch(repo.Checkout); err != nil {
				return "", nil, fmt.Errorf("workloop: %s: %w", repo.Name, err)
			}
		}
		found = append(found, domain.Tree{Repo: repo, Dir: dir, From: from})
	}
	if len(repos) == 1 && len(found) == 1 {
		return found[0].Dir, found, nil
	}
	return f.Path(), found, nil
}

// DefaultBranch is the Branches port over defaultBranch, so the orchestrator
// is told the ref a lane would be cut from by the code that cuts it.
func (Worktrees) DefaultBranch(_ context.Context, repo domain.Repository) (string, error) {
	return defaultBranch(repo.Checkout)
}

// defaultBranch is what the remote says the default branch is: origin/HEAD's
// target, then origin/main and origin/master for a clone that never recorded
// one. A repository with none of the three is refused rather than cut from
// its local HEAD, which is whatever the last task left checked out.
func defaultBranch(checkout string) (string, error) {
	r, err := git.PlainOpen(checkout)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", checkout, err)
	}
	if ref, err := r.Reference(plumbing.NewRemoteHEADReferenceName(git.DefaultRemoteName), false); err == nil && ref.Type() == plumbing.SymbolicReference {
		return ref.Target().Short(), nil
	}
	for _, name := range []string{"main", "master"} {
		if _, err := r.Reference(plumbing.NewRemoteReferenceName(git.DefaultRemoteName, name), false); err == nil {
			return git.DefaultRemoteName + "/" + name, nil
		}
	}
	return "", errors.New("no default branch on origin: origin/HEAD is unset and neither origin/main nor origin/master exists (git remote set-head origin --auto)")
}
