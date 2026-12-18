package domain_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// removableRepo and removableBranch are the one shape that may be removed:
// a merged branch, still checked out in a tree cappy cut under .worktrees,
// measured clean. Every case below is that shape with one thing changed, so
// what each test names is the single fact that made the answer no.
func removableRepo() domain.Repo {
	return domain.Repo{Name: "acme-example/mario", Path: "/code/acme-example/mario", DefaultBranch: "main"}
}

func removableBranch() domain.Branch {
	return domain.Branch{
		Name:     "object-store",
		Merged:   true,
		Upstream: &domain.Upstream{Ref: "origin/object-store", Gone: true},
		Worktree: &domain.Worktree{
			Path:       "/code/acme-example/mario/.worktrees/object-store",
			DirtyKnown: true,
		},
	}
}

func TestAMergedCleanPushedWorktreeCappyCutIsRemovable(t *testing.T) {
	if err := domain.RemovableWorktree(removableRepo(), removableBranch(), domain.BandTidy); err != nil {
		t.Fatalf("the one removable shape was refused: %v", err)
	}
}

func TestRemovableWorktreeRefusals(t *testing.T) {
	cases := []struct {
		name   string
		band   domain.Band
		change func(*domain.Branch)
		want   string
	}{
		{
			name: "work that is not tidying",
			band: domain.BandAct,
			want: "not tidying",
		},
		{
			name:   "nothing checked out",
			change: func(b *domain.Branch) { b.Worktree = nil },
			want:   "nothing is checked out",
		},
		{
			name:   "the repository's own working tree",
			change: func(b *domain.Branch) { b.Worktree.Main = true; b.Worktree.Path = "/code/acme-example/mario" },
			want:   "repository's own working tree",
		},
		{
			name:   "a locked worktree",
			change: func(b *domain.Branch) { b.Worktree.Locked = true },
			want:   "locked",
		},
		{
			// An agent run's tree, somebody's scratch checkout, a tree cut by
			// hand somewhere else: cappy did not put it there and has no claim
			// to taking it away.
			name:   "a tree cappy did not cut",
			change: func(b *domain.Branch) { b.Worktree.Path = "/code/acme-example/mario/.claude/worktrees/object-store" },
			want:   "is not under",
		},
		{
			name:   "a tree nested deeper than .worktrees",
			change: func(b *domain.Branch) { b.Worktree.Path = "/code/acme-example/mario/.worktrees/feat/object-store" },
			want:   "is not under",
		},
		{
			// Zero-and-unknown is a tree cappy could not read, and refusing it
			// with the dirty ones is the direction to be wrong in.
			name:   "a tree that could not be measured",
			change: func(b *domain.Branch) { b.Worktree.DirtyKnown = false },
			want:   "could not be measured",
		},
		{
			name:   "uncommitted or untracked content",
			change: func(b *domain.Branch) { b.Worktree.Dirty = 3 },
			want:   "3 uncommitted or untracked paths",
		},
		{
			name:   "a branch that was never pushed",
			change: func(b *domain.Branch) { b.Upstream = nil },
			want:   "never been pushed",
		},
		{
			// The remote ref is gone and nothing says the work landed, so this
			// checkout may be the last copy of it.
			name:   "an upstream gone with nothing saying the work landed",
			change: func(b *domain.Branch) { b.Merged = false },
			want:   "upstream is gone",
		},
		{
			name: "commits that never left the machine",
			change: func(b *domain.Branch) {
				b.Upstream = &domain.Upstream{Ref: "origin/object-store", Ahead: 2}
			},
			want: "2 commits are not pushed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			branch := removableBranch()
			if tc.change != nil {
				tc.change(&branch)
			}
			band := domain.BandTidy
			if tc.band != domain.BandQuiet {
				band = tc.band
			}

			err := domain.RemovableWorktree(removableRepo(), branch, band)
			if err == nil {
				t.Fatal("removal was allowed")
			}
			if !errors.Is(err, domain.ErrNotRemovable) {
				t.Errorf("refusal does not wrap ErrNotRemovable: %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("refusal was %q, want it to say %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), branch.Name) {
				t.Errorf("refusal does not name the branch it is about: %q", err)
			}
		})
	}
}

// A pruned tree's ref goes only where the work lives somewhere else, and
// never where commits are unpushed: every case is the removable shape with one
// fact changed.
func TestDeletableBranchKeepsEveryRefWhoseWorkMayLiveNowhereElse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*domain.Branch)
		want   string
	}{
		{"merged, upstream gone", func(*domain.Branch) {}, ""},
		{"merged, upstream still there", func(b *domain.Branch) { b.Upstream.Gone = false }, ""},
		{"unpushed commits", func(b *domain.Branch) { b.Upstream.Gone = false; b.Upstream.Ahead = 2 }, "2 commits are not pushed"},
		{"gone and not merged", func(b *domain.Branch) { b.Merged = false }, "upstream is gone and the work is not merged"},
		{"pushed and not merged", func(b *domain.Branch) { b.Merged = false; b.Upstream.Gone = false }, "not merged"},
		{"the default branch", func(b *domain.Branch) { b.IsDefault = true }, "default branch"},
	} {
		branch := removableBranch()
		tc.change(&branch)
		err := domain.DeletableBranch(branch)
		switch {
		case tc.want == "" && err != nil:
			t.Errorf("%s: refused: %v", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Errorf("%s: got %v, want a refusal saying %q", tc.name, err, tc.want)
		case tc.want != "" && !errors.Is(err, domain.ErrNotRemovable):
			t.Errorf("%s: %v does not wrap ErrNotRemovable", tc.name, err)
		}
	}
}
