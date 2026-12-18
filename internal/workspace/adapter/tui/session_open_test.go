package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// stubOpener stands in for the desk's focus port: it records every
// session it was asked to bring forward, and answers with err.
type stubOpener struct {
	opened []domain.AgentSession
	dirs   []string
	err    error
}

func (s *stubOpener) OpenDir(_ context.Context, dir string) error {
	s.dirs = append(s.dirs, dir)
	return s.err
}

func (s *stubOpener) OpenSession(_ context.Context, session domain.AgentSession) error {
	s.opened = append(s.opened, session)
	return s.err
}

func openerBoard(opener SessionOpener, b domain.Board, width int) *Model {
	return New(stubSource{}, onRepos,
		WithBoard(b),
		WithClock(func() time.Time { return now }),
		WithSize(width, 32),
		WithSessionOpener(opener),
	)
}

func clickAt(x, y int) tea.MouseClickMsg {
	return tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}
}

func hasOpenBadge(m *Model) bool {
	for _, b := range m.badges() {
		if b.label == "open" {
			return true
		}
	}
	return false
}

// The badge is a target, and a session with no id is no target: the focus
// port reaches a session by its own id, so a row without one draws nothing.
func TestTheOpenBadgeIsDrawnOnlyWhereASessionIDIsKnown(t *testing.T) {
	t.Parallel()
	opener := &stubOpener{}
	m := openerBoard(opener, fixture(), 100)

	selectBranch(t, m, "full-status")
	if !hasOpenBadge(m) || !strings.Contains(ansi.Strip(frame(m)), "open") {
		t.Errorf("a session with an id draws no open badge:\n%s", ansi.Strip(frame(m)))
	}
	selectBranch(t, m, "main")
	if hasOpenBadge(m) {
		t.Error("a row with no session draws an open badge")
	}

	b := fixture()
	b.Repos[0].Branches[1].Agents[0].SessionID = ""
	m = openerBoard(opener, b, 100)
	selectBranch(t, m, "full-status")
	if hasOpenBadge(m) {
		t.Error("a session with no id draws an open badge")
	}

	unwired := board()
	selectBranch(t, unwired, "full-status")
	if hasOpenBadge(unwired) {
		t.Error("a board with no focus port wired draws an open badge")
	}

	// The sessions tab: a board session carries its id; a recorded launch
	// carries none, so its heading offers nothing.
	s := entryBoard(t, 120, WithSessionOpener(opener))
	if !strings.Contains(strings.Split(ansi.Strip(frame(s)), "\n")[s.geometry().content.Min.Y], "open") {
		t.Errorf("the sessions tab's heading has no open badge on a running session:\n%s", ansi.Strip(frame(s)))
	}
	s.runsCursor = 2
	if _, ok := s.openableSession(); ok {
		t.Error("a recorded launch, which carries no session id, is offered as openable")
	}
}

// e on the repos tab hands the selected session to the port, whole — its harness decides the strategy, its directory and id what it
// reaches — and says it did.
func TestTheOpenKeyReachesTheFocusPortWithTheSelectedSession(t *testing.T) {
	t.Parallel()
	opener := &stubOpener{}
	m := openerBoard(opener, fixture(), 100)
	selectBranch(t, m, "full-status")

	_, cmd := m.Update(keyPress("e"))
	run(t, m, cmd)
	if len(opener.opened) != 1 {
		t.Fatalf("e opened %d sessions, want 1", len(opener.opened))
	}
	got := opener.opened[0]
	if got.SessionID != "610a6ecf" || got.Harness != agentlog.HarnessClaudeCode || got.Dir != "/code/acme-example/mario/.claude/worktrees/full-status/internal" {
		t.Errorf("the port was handed %+v, want the row's claude session in its own directory", got)
	}
	if !strings.Contains(m.notice, "610a6ecf") {
		t.Errorf("the open was not said: notice %q", m.notice)
	}
	if m.Copied() != "" || m.Chosen() != "" {
		t.Error("opening a session quit the board")
	}

	// The sessions tab has no e: its badge is its one door to the port.
	s := entryBoard(t, 120, WithSessionOpener(opener))
	_, cmd = s.Update(keyPress("e"))
	run(t, s, cmd)
	if len(opener.opened) != 1 {
		t.Errorf("the sessions tab's e reached the port: %+v", opener.opened)
	}
}

// A click on either badge reaches the port, as e does on the repos tab.
func TestClickingTheOpenBadgeOpensTheSession(t *testing.T) {
	t.Parallel()
	opener := &stubOpener{}
	m := openerBoard(opener, fixture(), 100)
	selectBranch(t, m, "full-status")
	for _, b := range m.badges() {
		if b.label == "open" {
			_, cmd := m.Update(clickAt(b.col, m.badgeLineY()))
			run(t, m, cmd)
		}
	}
	if len(opener.opened) != 1 {
		t.Fatalf("the repos badge opened %d sessions, want 1", len(opener.opened))
	}

	s := entryBoard(t, 120, WithSessionOpener(opener))
	col, ok := s.openBadgeCol()
	if !ok {
		t.Fatal("the sessions heading has no open badge to click")
	}
	_, cmd := s.Update(clickAt(col, s.geometry().content.Min.Y))
	run(t, s, cmd)
	if len(opener.opened) != 2 {
		t.Errorf("the sessions badge opened %d sessions in all, want 2", len(opener.opened))
	}
}

// A session the strategy cannot reach is said, and the board stays up.
func TestASessionTheStrategyCannotReachIsSaid(t *testing.T) {
	t.Parallel()
	opener := &stubOpener{err: errors.New("focus: no way to reach this session on this desktop")}
	m := openerBoard(opener, fixture(), 100)
	selectBranch(t, m, "full-status")

	_, cmd := m.Update(keyPress("e"))
	run(t, m, cmd)
	if m.err == nil || !strings.Contains(ansi.Strip(frame(m)), "no way to reach") {
		t.Errorf("an unreachable session was silent:\n%s", ansi.Strip(frame(m)))
	}
}

// Every line fits at 50, 60 and 80 columns on both tabs the badge is drawn on.
func TestEveryLineFitsWithTheOpenBadge(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 60, 80} {
		m := openerBoard(&stubOpener{}, fixture(), width)
		selectBranch(t, m, "full-status")
		s := entryBoard(t, width, WithSessionOpener(&stubOpener{}), WithTranscripts(longTranscripts()))
		for name, model := range map[string]*Model{"repos": m, "sessions": s} {
			for i, line := range strings.Split(frame(model), "\n") {
				if got := lipgloss.Width(line); got > width {
					t.Errorf("%s at %d columns, line %d is %d cells wide:\n%s", name, width, i, got, line)
				}
			}
		}
	}
}
