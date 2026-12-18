package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// pruneRemover records every tree it is asked to remove, and refuses the ones
// it is told to.
type pruneRemover struct {
	removed []string
	refuse  map[string]error
}

func (r *pruneRemover) Remove(_ context.Context, _, path string) error {
	if err := r.refuse[path]; err != nil {
		return err
	}
	r.removed = append(r.removed, path)
	return nil
}

type stubDeleter struct{ deleted []string }

func (d *stubDeleter) DeleteBranch(_ context.Context, _, branch string) error {
	d.deleted = append(d.deleted, branch)
	return nil
}

const (
	objectStoreTree = "/code/acme-example/mario/.worktrees/object-store"
	oldIndexTree    = "/code/acme-example/mario/.worktrees/old-index"
	retireCacheTree = "/code/acme-example/mario/.worktrees/retire-cache"
	oldBucketTree   = "/code/acme/terraform/.worktrees/old-bucket"
)

// prunableBoard is the fixture with two more trees x would remove beside
// object-store: one merged with its upstream still there, whose branch goes,
// and one pushed and never merged, whose branch stays — and one more in
// another repository, which pruning acme-example/mario leaves alone.
func prunableBoard(remover WorktreeRemover, deleter BranchDeleter, width int) *Model {
	board := fixture()
	old := ago(40 * 24 * time.Hour)
	board.Repos[0].Branches = append(board.Repos[0].Branches,
		domain.Branch{
			Name: "old-index", Merged: true, Head: domain.Commit{Subject: "old", At: old},
			Upstream: &domain.Upstream{Ref: "origin/old-index"},
			Worktree: &domain.Worktree{Path: oldIndexTree, DirtyKnown: true},
		},
		domain.Branch{
			Name: "retire-cache", Head: domain.Commit{Subject: "stale", At: old},
			Upstream: &domain.Upstream{Ref: "origin/retire-cache"},
			Worktree: &domain.Worktree{Path: retireCacheTree, DirtyKnown: true},
		},
	)
	board.Repos[1].Branches = append(board.Repos[1].Branches, domain.Branch{
		Name: "old-bucket", Merged: true, Head: domain.Commit{Subject: "old", At: old},
		Upstream: &domain.Upstream{Ref: "origin/old-bucket", Gone: true},
		Worktree: &domain.Worktree{Path: oldBucketTree, DirtyKnown: true},
	})
	m := New(stubSource{}, onRepos,
		WithBoard(board),
		WithClock(func() time.Time { return now }),
		WithSize(width, 32),
		WithWorktreeRemover(remover),
		WithBranchDeleter(deleter),
	)
	key(m, "a")
	selectBranch(&testing.T{}, m, "full-status")
	return m
}

// The first act removes nothing, and the one question names every tree and
// what becomes of its branch — on the default view, which hides every tidy
// row, because p sweeps the board and not the rows in view.
func TestPAsksOnceNamingEveryPathAndItsBranch(t *testing.T) {
	t.Parallel()
	remover, deleter := &pruneRemover{}, &stubDeleter{}
	m := prunableBoard(remover, deleter, 100)

	key(m, "p")

	if len(remover.removed) != 0 || len(deleter.deleted) != 0 {
		t.Fatal("something was removed on the first keystroke")
	}
	got := frame(m)
	for _, want := range []string{
		"prune these 3 in acme-example/mario?",
		"object-store · branch deleted", objectStoreTree,
		"old-index · branch deleted", oldIndexTree,
		"retire-cache · branch kept", retireCacheTree,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the confirmation does not say %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "full-status ·") || strings.Contains(got, "meetings-index ·") {
		t.Errorf("the confirmation names a tree x would refuse:\n%s", got)
	}
	if strings.Contains(got, oldBucketTree) {
		t.Errorf("the confirmation names another repository's tree:\n%s", got)
	}
}

// p acts on the selected row's repository, whichever of its rows is
// selected, and never on a tree of another one.
func TestPPrunesOnlyTheSelectedRepository(t *testing.T) {
	t.Parallel()
	remover, deleter := &pruneRemover{}, &stubDeleter{}
	m := prunableBoard(remover, deleter, 100)
	selectBranch(t, m, "retire-legacy-bucket")

	key(m, "p")
	if got := frame(m); !strings.Contains(got, "prune these 1 in acme/terraform?") || strings.Contains(got, objectStoreTree) {
		t.Errorf("the confirmation is not about acme/terraform alone:\n%s", got)
	}
	m.Update(keyPress("y"))

	if !slices.Equal(remover.removed, []string{oldBucketTree}) || !slices.Equal(deleter.deleted, []string{"old-bucket"}) {
		t.Errorf("removed %v and deleted %v, want acme/terraform's one tree", remover.removed, deleter.deleted)
	}
}

// A repository with nothing to prune says so by name and asks nothing, even
// while another repository has trees to prune.
func TestPInARepositoryWithNothingToPruneSaysSo(t *testing.T) {
	t.Parallel()
	m := prunableBoard(&pruneRemover{}, &stubDeleter{}, 100)
	m.board.Repos[1].Branches = m.board.Repos[1].Branches[:2]
	m.rebuild()
	selectBranch(t, m, "retire-legacy-bucket")

	key(m, "p")

	if m.confirming.open() {
		t.Fatal("p asked about a repository with nothing to prune")
	}
	if m.err == nil || !strings.Contains(m.err.Error(), "acme/terraform") {
		t.Errorf("err %v, want it to name acme/terraform", m.err)
	}
}

func TestAConfirmedPruneRemovesEveryTreeAndOnlyTheMergedBranches(t *testing.T) {
	t.Parallel()
	remover, deleter := &pruneRemover{}, &stubDeleter{}
	m := prunableBoard(remover, deleter, 100)

	key(m, "p")
	_, cmd := m.Update(keyPress("y"))

	slices.Sort(remover.removed)
	if want := []string{objectStoreTree, oldIndexTree, retireCacheTree}; !slices.Equal(remover.removed, want) {
		t.Errorf("removed %v, want %v", remover.removed, want)
	}
	slices.Sort(deleter.deleted)
	if want := []string{"object-store", "old-index"}; !slices.Equal(deleter.deleted, want) {
		t.Errorf("deleted %v, want %v — an unmerged branch is never deleted", deleter.deleted, want)
	}
	if m.Declined() || m.err != nil || cmd == nil {
		t.Errorf("declined %v, err %v, refreshed %v", m.Declined(), m.err, cmd != nil)
	}
	if !strings.Contains(frame(m), "pruned 3 worktrees and deleted 2 branches") {
		t.Errorf("the board does not say what it pruned:\n%s", frame(m))
	}
}

// Any key but y is a decline: it removes nothing, is the command's exit 3, and
// leaves the board standing on its rows.
func TestOnlyYPrunesAndADeclineIsTheCommandsOutcome(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"n", "esc", "q", "j", "p"} {
		remover, deleter := &pruneRemover{}, &stubDeleter{}
		m := prunableBoard(remover, deleter, 100)

		key(m, "p")
		_, cmd := m.Update(keyPress(k))

		if len(remover.removed) != 0 || len(deleter.deleted) != 0 {
			t.Errorf("%q removed %v and deleted %v", k, remover.removed, deleter.deleted)
		}
		if !m.Declined() {
			t.Errorf("%q was not read as a decline", k)
		}
		if cmd != nil || m.confirming.open() {
			t.Errorf("%q: the board did not stay up with the question closed", k)
		}
		if got := frame(m); strings.Contains(got, "prune these") || strings.Contains(got, retireCacheTree) {
			t.Errorf("%q: the question is still drawn:\n%s", k, got)
		}
	}
}

// A tree git refuses is reported on the board, keeps its branch, and costs
// the trees after it nothing.
func TestATreeThatRefusesMidBatchCostsNobodyElseTheirRemoval(t *testing.T) {
	t.Parallel()
	refusal := errors.New("git worktree remove: contains untracked files")
	remover := &pruneRemover{refuse: map[string]error{oldIndexTree: refusal}}
	deleter := &stubDeleter{}
	m := prunableBoard(remover, deleter, 100)

	key(m, "p")
	m.Update(keyPress("y"))

	slices.Sort(remover.removed)
	if want := []string{objectStoreTree, retireCacheTree}; !slices.Equal(remover.removed, want) {
		t.Errorf("removed %v, want %v", remover.removed, want)
	}
	if !slices.Equal(deleter.deleted, []string{"object-store"}) {
		t.Errorf("deleted %v; a refused tree's branch must stay", deleter.deleted)
	}
	if m.Declined() {
		t.Error("a refusal was recorded as a decline")
	}
	if got := frame(m); !strings.Contains(got, "pruned 2 of 3") || !strings.Contains(got, "untracked files") {
		t.Errorf("the refusal never reached the board:\n%s", got)
	}
}

func TestEveryPruneLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	refusal := errors.New(strings.Repeat("git worktree remove refused ", 6))
	for _, width := range []int{50, 60, 80} {
		for _, step := range []string{"question", "refused", "help"} {
			remover := &pruneRemover{refuse: map[string]error{oldIndexTree: refusal}}
			m := prunableBoard(remover, &stubDeleter{}, width)
			switch step {
			case "question":
				key(m, "p")
			case "refused":
				key(m, "p")
				m.Update(keyPress("y"))
			case "help":
				key(m, "?")
			}
			got := frame(m)
			if step == "question" && !strings.Contains(got, "prune these 3 in acme-example/mario?") {
				t.Errorf("at %d columns the question was not asked:\n%s", width, got)
			}
			for i, line := range strings.Split(strings.TrimRight(got, "\n"), "\n") {
				if w := lipgloss.Width(line); w > width {
					t.Errorf("at %d columns, on the %s, line %d is %d cells wide: %q", width, step, i, w, line)
				}
			}
		}
	}
}

func keyPress(k string) tea.KeyPressMsg { return tea.KeyPressMsg{Code: []rune(k)[0], Text: k} }
