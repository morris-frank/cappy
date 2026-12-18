package adapter_test

import (
	"context"
	"testing"
	"time"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
)

// storeObject writes one object straight to the repository's store.
//
// The commits below are built this way rather than through a worktree because
// the fact under test is what HEAD points at, and going through a worktree
// would drag in the committer's own git configuration — including whether
// commits are signed, which is a property of the machine running the test and
// not of the code being tested.
func storeObject(t *testing.T, repo *git.Repository, obj interface {
	Encode(plumbing.EncodedObject) error
},
) plumbing.Hash {
	t.Helper()
	encoded := repo.Storer.NewEncodedObject()
	if err := obj.Encode(encoded); err != nil {
		t.Fatalf("encode object: %v", err)
	}
	hash, err := repo.Storer.SetEncodedObject(encoded)
	if err != nil {
		t.Fatalf("store object: %v", err)
	}
	return hash
}

// commitEmptyTree lands one commit with nothing in it, which is all these tests
// need: they are about refs, not contents.
func commitEmptyTree(t *testing.T, repo *git.Repository) plumbing.Hash {
	t.Helper()
	treeHash := storeObject(t, repo, &object.Tree{})
	who := object.Signature{Name: "test", Email: "test@example.com", When: time.Unix(0, 0).UTC()}
	return storeObject(t, repo, &object.Commit{
		Author:    who,
		Committer: who,
		Message:   "root\n",
		TreeHash:  treeHash,
	})
}

func TestGitRefReportsBranchAndCommit(t *testing.T) {
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatalf("PlainInit: %v", err)
	}
	commit := commitEmptyTree(t, repo)
	branch := plumbing.NewBranchReferenceName("tasks-tg-18")
	if err := repo.Storer.SetReference(plumbing.NewHashReference(branch, commit)); err != nil {
		t.Fatalf("SetReference: %v", err)
	}
	if err := repo.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, branch)); err != nil {
		t.Fatalf("SetReference HEAD: %v", err)
	}

	ref, err := adapter.GitRefReader{}.Ref(context.Background(), dir)
	if err != nil {
		t.Fatalf("Ref: %v", err)
	}
	if ref.RepoPath != dir {
		t.Errorf("RepoPath = %q, want %q", ref.RepoPath, dir)
	}
	if ref.Branch != "tasks-tg-18" {
		t.Errorf("Branch = %q, want the short branch name", ref.Branch)
	}
	if ref.Commit != commit.String() {
		t.Errorf("Commit = %q, want %q", ref.Commit, commit)
	}
}

// A worktree cut for one task is commonly handed over on a detached HEAD. That
// is a state to report, not a name to invent: the commit is known and the
// branch is genuinely absent.
func TestGitRefReportsADetachedHeadWithNoBranch(t *testing.T) {
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatalf("PlainInit: %v", err)
	}
	commit := commitEmptyTree(t, repo)
	if err := repo.Storer.SetReference(plumbing.NewHashReference(plumbing.HEAD, commit)); err != nil {
		t.Fatalf("SetReference HEAD: %v", err)
	}

	ref, err := adapter.GitRefReader{}.Ref(context.Background(), dir)
	if err != nil {
		t.Fatalf("Ref: %v", err)
	}
	if ref.Branch != "" {
		t.Errorf("Branch = %q, want empty for a detached HEAD", ref.Branch)
	}
	if ref.Commit != commit.String() {
		t.Errorf("Commit = %q, want %q", ref.Commit, commit)
	}
}

// An initialised repository nobody has committed to has a HEAD that resolves to
// nothing. The directory is still the repository the agent was handed.
func TestGitRefReportsAnUnbornBranch(t *testing.T) {
	dir := t.TempDir()
	if _, err := git.PlainInit(dir, false); err != nil {
		t.Fatalf("PlainInit: %v", err)
	}

	ref, err := adapter.GitRefReader{}.Ref(context.Background(), dir)
	if err != nil {
		t.Fatalf("Ref: %v", err)
	}
	if ref.RepoPath != dir {
		t.Errorf("RepoPath = %q, want %q", ref.RepoPath, dir)
	}
	if ref.Commit != "" || ref.Branch != "" {
		t.Errorf("ref = %+v, want only the repository path", ref)
	}
}

// A directory that is no repository at all is the one error, and the launch
// turns it into a run with no refs rather than a launch that did not happen.
func TestGitRefRefusesADirectoryThatIsNotARepository(t *testing.T) {
	if _, err := (adapter.GitRefReader{}).Ref(context.Background(), t.TempDir()); err == nil {
		t.Fatal("Ref() error = nil for a plain directory, want an error")
	}
}
