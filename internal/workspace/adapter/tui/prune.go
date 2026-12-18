package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// BranchDeleter deletes a branch's ref once prune has removed its tree.
// Declared here beside its consumer; a board built without one prunes trees
// and keeps every branch, which its confirmation says.
type BranchDeleter interface {
	DeleteBranch(ctx context.Context, repoPath, branch string) error
}

// WithBranchDeleter is what lets p delete a pruned tree's branch as well as
// the tree.
func WithBranchDeleter(deleter BranchDeleter) Option {
	return func(m *Model) { m.deleter = deleter }
}

// pruneTarget is one tree p would remove, and whether its branch goes with it.
type pruneTarget struct {
	repo, path, branch string
	deleteBranch       bool
}

// prunable is every tree domain.RemovableWorktree accepts in the repository
// at repoPath — every band, whatever the filter or find is showing, because p
// is a sweep of a repository and not an act on the rows in view.
func (m *Model) prunable(repoPath string) []pruneTarget {
	var targets []pruneTarget
	for _, r := range build(&m.board, view{filter: showAll}, m.now(), m.policy) {
		if r.kind != rowBranch || r.repo == nil || r.branch == nil || r.repo.Path != repoPath {
			continue
		}
		if domain.RemovableWorktree(*r.repo, *r.branch, r.band) != nil {
			continue
		}
		targets = append(targets, pruneTarget{
			repo:         r.repo.Path,
			path:         r.branch.Worktree.Path,
			branch:       r.branch.Name,
			deleteBranch: m.deleter != nil && domain.DeletableBranch(*r.branch) == nil,
		})
	}
	return targets
}

// askToPrune opens the one confirmation for the selected row's repository,
// and is the whole of what the first keystroke does. A row selects its
// repository, whether it is a branch, a worktree or a pull request, and the
// question names the repository, so it is never read as an act on the row. A
// sweep the screen cannot name in full is not asked about at all: the
// question is only worth answering when every path it would remove is in
// front of the operator.
func (m *Model) askToPrune() {
	row, ok := m.selected()
	if m.remover == nil || !ok || row.repo == nil {
		return
	}
	name := repoLabel(row.repo)
	targets := m.prunable(row.repo.Path)
	q := question{kind: pruneWorktrees, target: name, prune: targets}
	switch {
	case len(targets) == 0:
		m.err = errors.New("tui: nothing to prune in " + name + ": no worktree is tidy, clean, pushed and under " + domain.WorktreeDir)
		return
	case len(m.questionLines(q)) > m.modalRows():
		m.err = fmt.Errorf("tui: the %d worktrees to prune in %s do not fit this terminal; nothing was asked", len(targets), name)
		return
	}
	m.err = nil
	m.confirming = q
}

// pruneLines names every target, in the question's modal width wide: its
// branch and what becomes of it, then its path, hard-wrapped rather than cut,
// because a path is what is being checked.
func (m *Model) pruneLines(targets []pruneTarget, width int) []string {
	lines := []string{m.parts.Heading(theme.Truncate("branches go only where merged", width))}
	indent := "  "
	for _, t := range targets {
		fate := "branch kept"
		if t.deleteBranch {
			fate = "branch deleted"
		}
		lines = append(lines, m.parts.InkStyle().Render(theme.Truncate(t.branch+" · "+fate, width)))
		for _, part := range wrap(t.path, max(1, width-len(indent))) {
			lines = append(lines, indent+m.parts.Muted(part))
		}
	}
	return lines
}

// prune is the second act. Every target is checked back against the board as
// it stands now, so a tree that stopped being removable between the two acts
// is left alone; one that git refuses is reported and costs no other target
// its removal; and a branch is deleted only after its own tree is gone.
func (m *Model) prune(asked []pruneTarget) (tea.Model, tea.Cmd) {
	now := map[pruneTarget]bool{}
	if len(asked) > 0 {
		for _, t := range m.prunable(asked[0].repo) {
			now[t] = true
		}
	}

	var failures []string
	removed, deleted := 0, 0
	for _, t := range asked {
		if !now[t] {
			failures = append(failures, t.path+" is no longer prunable")
			continue
		}
		if err := m.remover.Remove(context.Background(), t.repo, t.path); err != nil {
			failures = append(failures, err.Error())
			continue
		}
		removed++
		if !t.deleteBranch {
			continue
		}
		if err := m.deleter.DeleteBranch(context.Background(), t.repo, t.branch); err != nil {
			failures = append(failures, err.Error())
			continue
		}
		deleted++
	}

	m.declined = false
	m.err = nil
	if len(failures) > 0 {
		m.err = fmt.Errorf("tui: pruned %d of %d: %s", removed, len(asked), strings.Join(failures, "; "))
	} else {
		m.notice = fmt.Sprintf("pruned %d worktrees and deleted %d branches", removed, deleted)
	}
	if removed == 0 {
		return m, nil
	}
	return m, m.collect()
}
