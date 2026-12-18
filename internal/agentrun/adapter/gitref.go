package adapter

import (
	"context"
	"fmt"

	"github.com/go-git/go-git/v6"

	"github.com/morris-frank/cappy/internal/agentrun/app"
)

// GitRefReader reports where a working directory sits in version control, so
// the run an agent launch writes can say what the agent was given rather than
// only which directory it was given.
//
// It reads through go-git, which is this repository's rule and needs no
// exception here: HEAD and the branch it points at are exactly the facts go-git
// answers reliably. The two shell-outs cappy does keep are for facts it does
// not — a dirty count, and adding a linked worktree.
type GitRefReader struct{}

// Ref opens dir and reports its repository path, branch and commit.
//
// A detached HEAD reports no branch and a repository with no commits reports no
// commit, because both are ordinary states of a directory an agent is handed:
// the worktree cut for a task may be checked out at a commit rather than a
// name, and neither absence is a measurement that failed. Only a directory that
// is not a repository at all is an error, which the caller turns into a run
// with no refs.
func (GitRefReader) Ref(ctx context.Context, dir string) (app.GitRef, error) {
	if err := ctx.Err(); err != nil {
		return app.GitRef{}, err
	}
	repo, err := git.PlainOpen(dir)
	if err != nil {
		return app.GitRef{}, fmt.Errorf("agentrun: open %s: %w", dir, err)
	}

	ref := app.GitRef{RepoPath: dir}
	head, err := repo.Head()
	if err != nil {
		// An unborn branch: initialised, never committed to. The directory is
		// still the repository the agent was handed, so the ref stands with the
		// one fact that is true.
		return ref, nil
	}
	ref.Commit = head.Hash().String()
	if head.Name().IsBranch() {
		ref.Branch = head.Name().Short()
	}
	return ref, nil
}
