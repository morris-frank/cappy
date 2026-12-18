package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// stubOverview stands in for the overview's first turn: it hands ready the
// session to open, or the error that ended the turn, once asked.
type stubOverview struct {
	calls int
	err   error
	ready func(*domain.AgentSession, error)
}

func (s *stubOverview) Overview(ready func(*domain.AgentSession, error)) error {
	s.calls++
	s.ready = ready
	return s.err
}

func (s *stubOverview) finish(session *domain.AgentSession, err error) { s.ready(session, err) }

// o on the cockpit asks, and starts nothing: it is the cockpit's one door,
// and it opens only after y.
func TestTheCockpitsOverviewAsksBeforeStartingAnything(t *testing.T) {
	t.Parallel()
	starter := &stubOverview{}
	m := cockpitBoard(t, 100, 40, WithOverviewStarter(starter))

	key(m, "o")
	if starter.calls != 0 {
		t.Fatal("an agent was started on the first keystroke")
	}
	if got := ansi.Strip(frame(m)); !strings.Contains(got, "get an overview?") {
		t.Errorf("the confirmation is not drawn:\n%s", got)
	}

	key(m, "y")
	if starter.calls != 1 {
		t.Fatalf("y started %d overviews, want 1", starter.calls)
	}
	if m.Declined() {
		t.Error("a confirmed overview reads as declined")
	}
}

// A declined overview starts nothing and says so.
func TestADeclinedOverviewSaysSo(t *testing.T) {
	t.Parallel()
	starter := &stubOverview{}
	m := cockpitBoard(t, 100, 40, WithOverviewStarter(starter))

	key(m, "o")
	key(m, "n")
	if starter.calls != 0 {
		t.Fatal("a declined overview started an agent")
	}
	if !m.Declined() || !strings.Contains(m.notice, "declined") {
		t.Errorf("the decline was not said: notice %q", m.notice)
	}
}

// The first turn ending hands its session to the focus port, as e would, so
// it opens where [focus] says and never in the board's terminal; a failed
// turn is an error with the board still standing.
func TestTheOverviewOpensItsSessionThroughTheFocusPort(t *testing.T) {
	t.Parallel()
	starter, opener := &stubOverview{}, &stubOpener{}
	m := cockpitBoard(t, 100, 40, WithOverviewStarter(starter), WithSessionOpener(opener))
	key(m, "o")
	_, wait := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if wait == nil || m.notice == "" {
		t.Fatal("a started overview neither waits for its turn nor says it started")
	}

	session := domain.AgentSession{Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "0vr"}, Dir: "/w", Live: domain.LivenessDead}
	go starter.finish(&session, nil)
	var ended tea.Msg
	for _, msg := range answers(t, wait) {
		if got, ok := msg.(overviewMsg); ok {
			ended = got
		}
	}
	_, open := m.Update(ended)
	opened := false
	for _, msg := range answers(t, open) {
		_, ok := msg.(sessionOpenedMsg)
		opened = opened || ok
	}
	if !opened || len(opener.opened) != 1 || opener.opened[0] != session {
		t.Errorf("the port was handed %+v, want the overview's session", opener.opened)
	}

	key(m, "o")
	key(m, "y")
	m.Update(overviewMsg{err: errors.New("quota spent")})
	if m.err == nil {
		t.Error("a failed first turn was not said")
	}
}

// An overview started on a worker has no session this terminal could take:
// the board says where it runs and stays standing.
func TestAnOverviewOnAWorkerIsSaidAndOpensNothing(t *testing.T) {
	t.Parallel()
	m := cockpitBoard(t, 100, 40, WithOverviewStarter(&stubOverview{}))
	key(m, "o")
	key(m, "y")
	if _, cmd := m.Update(overviewMsg{}); cmd == nil || m.err != nil {
		t.Errorf("a worker's overview = cmd %v, err %v; want a refresh and no error", cmd, m.err)
	}
	if !strings.Contains(m.notice, "worker") {
		t.Errorf("notice = %q, want the worker named", m.notice)
	}
}

// A board with nothing to start the overview offers no key: a door that asks
// and then fails is worse than no door.
func TestTheOverviewIsAbsentWhereNothingCanStartIt(t *testing.T) {
	t.Parallel()
	m := cockpitBoard(t, 100, 40)
	key(m, "o")
	if m.confirming.open() {
		t.Error("o asked with nothing to start the overview")
	}
	if strings.Contains(ansi.Strip(frame(m)), "o overview") {
		t.Error("o is listed with nothing behind it")
	}
}

// The question fits every width launch is read at, and reads with colour and
// glyphs stripped.
func TestTheOverviewFitsAndReadsPlain(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, width := range []int{50, 60, 80} {
		m := cockpitBoard(t, width, 32, WithOverviewStarter(&stubOverview{}), WithGlyphs(theme.PlainWords()))
		key(m, "o")
		got := frame(m)
		if !strings.Contains(ansi.Strip(got), "get an overview?") {
			t.Errorf("at %d columns the question is not drawn:\n%s", width, got)
		}
		for _, line := range strings.Split(got, "\n") {
			if w := theme.Cells(ansi.Strip(line)); w > width {
				t.Errorf("at %d columns a line is %d wide: %q", width, w, line)
			}
		}
	}
}
