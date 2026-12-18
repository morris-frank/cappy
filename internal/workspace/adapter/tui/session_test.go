package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// board is the fixture wired with nothing but a clock and a size: the
// configuration every key below works in, because none of them needs a port.
func board() *Model {
	return New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(100, 32),
	)
}

// A running session and a dead one are the same row's two answers, so they
// must not be the same colour. The words already differ; this is the half a
// reader takes in before reading either of them.
func TestARunningSessionAndADeadOneAreDrawnInDifferentInk(t *testing.T) {
	t.Parallel()
	m := board()

	running := m.signalStyle(domain.SignalAgentLive).Render("x")
	dead := m.signalStyle(domain.SignalAgentDead).Render("x")

	if running == dead {
		t.Errorf("running and dead render identically (%q) — the two states share ink", running)
	}
	if dead == m.signalStyle(domain.SignalAgentRecent).Render("x") {
		t.Error("dead and merely-quiet share ink — a measured session reads as an unmeasured one")
	}
}

// The board rule, on the row: a session nothing could measure says so in
// words. Drawing nothing there would read as a session cappy had checked.
func TestAnUnmeasuredSessionIsReportedUnknownRatherThanLeftOut(t *testing.T) {
	t.Parallel()
	b := fixture()
	b.Repos[0].Branches[1].Agents[0].Live = domain.LivenessUnknown

	m := New(stubSource{}, onRepos, WithBoard(b), WithClock(func() time.Time { return now }), WithSize(100, 32))
	selectBranch(t, m, "full-status")

	if got := frame(m); !strings.Contains(got, "liveness unknown") {
		t.Errorf("the detail says nothing about an unmeasured session:\n%s", got)
	}
}

// enter opens a shell in the session's own directory through the focus port,
// where [focus] says, and never in the board's terminal: an agent launched
// below the checkout is where the operator wants to be. It quits nothing.
func TestEnterOpensTheSessionsOwnDirectoryThroughTheFocusPort(t *testing.T) {
	t.Parallel()
	opener := &stubOpener{}
	m := openerBoard(opener, fixture(), 100)
	selectBranch(t, m, "full-status")

	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	for _, msg := range answers(t, cmd) {
		if _, quit := msg.(tea.QuitMsg); quit {
			t.Error("enter quit the board")
		}
	}
	if want := "/code/acme-example/mario/.claude/worktrees/full-status/internal"; len(opener.dirs) != 1 || opener.dirs[0] != want {
		t.Errorf("enter opened %q, want %q", opener.dirs, want)
	}
	if m.Chosen() != "" || m.Copied() != "" {
		t.Errorf("enter ended the board on %q / %q", m.Chosen(), m.Copied())
	}
}

// A session whose store never said where it was started, or a row with no
// session, opens the worktree, which is the most cappy knows.
func TestEnterFallsBackToTheWorktree(t *testing.T) {
	t.Parallel()
	b := fixture()
	b.Repos[0].Branches[1].Agents[0].Dir = ""
	opener := &stubOpener{}
	m := openerBoard(opener, b, 100)

	selectBranch(t, m, "full-status")
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	answers(t, cmd)
	selectBranch(t, m, "main")
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	answers(t, cmd)

	want := []string{"/code/acme-example/mario/.claude/worktrees/full-status", "/code/acme-example/mario"}
	if strings.Join(opener.dirs, " ") != strings.Join(want, " ") {
		t.Errorf("enter opened %q, want %q", opener.dirs, want)
	}
}

// c was enter's twin, a cd line printed on quitting, and in a hotkey window
// nobody reads it: it is no key now.
func TestCIsNoKey(t *testing.T) {
	t.Parallel()
	opener := &stubOpener{}
	m := openerBoard(opener, fixture(), 100)
	selectBranch(t, m, "full-status")

	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"}); cmd != nil || m.Copied() != "" || len(opener.dirs)+len(opener.opened) != 0 {
		t.Errorf("c did something: cmd %v, copied %q, opened %v %v", cmd, m.Copied(), opener.dirs, opener.opened)
	}
}
