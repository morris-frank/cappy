package tui

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// groupBoard holds one branch per status group, listed in reverse of the
// order the groups are drawn, and one row each that fits none of them.
func groupBoard() domain.Board {
	return domain.Board{Repos: []domain.Repo{
		{
			Name: "acme/a", Path: "/code/acme/a", DefaultBranch: "main",
			Branches: []domain.Branch{
				{Name: "merged", Merged: true, Head: domain.Commit{At: ago(time.Hour)}},
				{Name: "gone", Upstream: &domain.Upstream{Gone: true}, Head: domain.Commit{At: ago(time.Hour)}},
				{
					Name: "waiting", Upstream: &domain.Upstream{}, Head: domain.Commit{At: ago(time.Hour)},
					PR: &domain.PullRequest{Number: 1, State: domain.PROpen, Checks: domain.CheckPending},
				},
				{Name: "dirty", Worktree: &domain.Worktree{Dirty: 1, DirtyKnown: true}, Head: domain.Commit{At: ago(time.Hour)}},
				{Name: "unpushed", Upstream: &domain.Upstream{Ahead: 1}, Head: domain.Commit{At: ago(2 * time.Hour)}},
				{
					Name: "running", Head: domain.Commit{At: ago(time.Hour)},
					Agents: []domain.AgentSession{{Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode}, LastWrite: ago(time.Minute), Live: domain.LivenessRunning}},
				},
				{
					Name: "blocked", Upstream: &domain.Upstream{}, Head: domain.Commit{At: ago(time.Hour)},
					PR: &domain.PullRequest{Number: 2, State: domain.PROpen, Checks: domain.CheckFailing},
				},
				{
					Name: "quiet", Upstream: &domain.Upstream{}, Head: domain.Commit{At: ago(time.Hour)},
					PR: &domain.PullRequest{Number: 3, State: domain.PRMerged},
				},
			},
		},
		{Name: "acme/b", Path: "/code/acme/b", Err: errUnreadable},
	}}
}

func groupModel(t *testing.T) *Model {
	t.Helper()
	m := New(stubSource{}, onRepos, WithBoard(groupBoard()),
		WithClock(func() time.Time { return now }), WithSize(100, 40))
	key(m, "a")
	return m
}

// listed is the rows as headings and names, in the order they are drawn.
func listed(rows []row) []string {
	var out []string
	for _, r := range rows {
		switch r.kind {
		case rowHeading:
			out = append(out, "# "+r.group.String())
		case rowRepo:
			out = append(out, r.repo.Name)
		default:
			out = append(out, r.branch.Name)
		}
	}
	return out
}

func TestTheBandSortGroupsRowsByStatusInOrderWithTheRestLast(t *testing.T) {
	t.Parallel()
	m := groupModel(t)

	want := []string{
		"# running", "running",
		"# dirty", "dirty", "unpushed",
		"# waiting", "waiting",
		"# gone", "gone",
		"# merged", "merged",
		"# other", "blocked", "acme/b", "quiet",
	}
	got := listed(m.rows)
	if len(got) != len(want) {
		t.Fatalf("rows %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rows %q, want %q", got, want)
		}
	}
	for _, r := range m.rows {
		if r.kind == rowHeading && r.group == groupOther && r.count != 3 {
			t.Errorf("the leftover heading counts %d, want 3", r.count)
		}
	}
}

func TestEveryOtherViewIsOneFlatList(t *testing.T) {
	t.Parallel()
	for _, v := range []view{
		{sort: byRecent},
		{sort: byName},
		{sort: byBand, filter: filterForBand(domain.BandAct)},
	} {
		b := groupBoard()
		for _, r := range grouped(build(&b, v, now, domain.DefaultPolicy()), v) {
			if r.kind == rowHeading {
				t.Errorf("%v / %v drew a heading", v.sort, v.filter)
			}
		}
	}
}

func TestTheCursorNeverLandsOnAHeading(t *testing.T) {
	t.Parallel()
	m := groupModel(t)

	check := func(how string) {
		t.Helper()
		if r, ok := m.selected(); !ok || r.kind == rowHeading {
			t.Fatalf("after %s the cursor is on %d, a heading", how, m.cursor)
		}
	}
	check("opening")
	for range len(m.rows) {
		key(m, "down")
		check("down")
	}
	for range len(m.rows) {
		key(m, "up")
		check("up")
	}
	if m.cursor != 1 {
		t.Errorf("k to the top left the cursor on %d, want the first row under its heading", m.cursor)
	}
	key(m, "g")
	check("g")
	key(m, "end")
	check("end")
}
