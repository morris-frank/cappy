package adapter

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/fence"
)

// WorktreeCreator creates a git worktree for one task via the real `git
// worktree add`, inside the workspace's fences directory, named via
// domain.WorktreeName so it is derivable without consulting a store.
//
// It used to cut the worktree as a sibling of the project's root folder, which
// put task worktrees and projects in one namespace and made the workspace walk
// report a fence as a project. WorkspaceRoot is what replaces that derivation:
// the composition root knows the one workspace, the fence resolves against it,
// and neither this package nor discovery has to trust a directory name.
//
// This is cappy's second shell-out to git, and AGENTS.md's "shelling out is
// evidence, not convenience" requires it to name its gap here rather than be
// discovered later. The gap, measured against the pinned go-git
// (v6.0.0-alpha.5): linked-worktree support exists only as
// x/plumbing/worktree.Worktree.Add — an experimental path, on an alpha module,
// operating on billy filesystems rather than on the repository the way the
// other calls in this repository do. Adopting it is a decision nobody has
// made, and the code it would replace arrived here as a byte-for-byte move
// whose whole point was to change no behaviour. What would bring go-git back:
// that API leaving x/, at which point this package is the one caller to
// convert and this comment is the record of why it was not converted sooner.
type WorktreeCreator struct {
	// WorkspaceRoot is the one workspace every fence is cut inside. Create
	// refuses without it rather than falling back to the old sibling
	// derivation: a fence resolved against nothing is a run writing wherever
	// the task id happens to point.
	WorkspaceRoot string
}

// Create adds a new worktree for rootFolder (must already be a git working
// tree) at "<workspace root>/fences/tasks-<id>", on a new branch named
// "tasks-<id>". When primaryBranch is empty, the new branch starts from
// whatever commit rootFolder's current HEAD points to; otherwise it starts from
// primaryBranch.
func (w WorktreeCreator) Create(ctx context.Context, rootFolder, primaryBranch, id string) (string, error) {
	name := domain.WorktreeName(id)
	f, err := fence.New(w.WorkspaceRoot, name)
	if err != nil {
		return "", fmt.Errorf("agentrun: %w", err)
	}
	dir := f.Path()

	// git worktree add refuses a destination whose parent is missing, and the
	// fences directory legitimately does not exist until the first run cuts one.
	if err := os.MkdirAll(fence.Root(w.WorkspaceRoot), 0o755); err != nil {
		return "", fmt.Errorf("agentrun: create fences directory: %w", err)
	}

	args := []string{"-C", rootFolder, "worktree", "add", "-b", name, dir}
	if primaryBranch != "" {
		args = append(args, primaryBranch)
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("agentrun: git worktree add %q: %w: %s", dir, err, stderr.String())
	}
	return dir, nil
}
