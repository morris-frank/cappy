package tui

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// SessionOpener brings one agent session to the front of the desktop: the
// pane it runs in, its thread in an application, or a new pane resuming it —
// whichever config.toml's [focus] names for its harness. OpenDir opens a
// shell in a directory where a resumed session would open. Declared here
// beside its consumer; what answers it is the desk's focus port, handed over
// by the composition root and never copied.
//
// Neither ever runs in the board's own terminal: `cappy launch` is drawn in
// an iTerm2 hotkey window, and [focus]'s open says where else it goes.
// Opening writes nothing and records no run, which is why e and enter ask
// nothing first: bringing a window forward is not an act the board owes a y for.
type SessionOpener interface {
	OpenSession(ctx context.Context, s domain.AgentSession) error
	OpenDir(ctx context.Context, dir string) error
}

// WithSessionOpener is what makes e, enter, the open badge and the
// overview's session more than nothing. A board built without one draws no
// badge.
func WithSessionOpener(o SessionOpener) Option {
	return func(m *Model) { m.opener = o }
}

// sessionOpenTimeout bounds one open. iTerm2's scan waits for its hotkey
// window to reveal itself, and a scripting bridge that hangs must not leave
// an open pending forever.
const sessionOpenTimeout = 30 * time.Second

// sessionOpenedMsg is one open's answer, naming what was opened.
type sessionOpenedMsg struct {
	what string
	err  error
}

// openableSession is the selected row's session, where it has an id the
// focus port can reach it by: a repos row's latest session, or a sessions-tab
// row that is a board session. A recorded launch carries no session id, so it
// is never one.
func (m *Model) openableSession() (domain.AgentSession, bool) {
	if m.opener == nil {
		return domain.AgentSession{}, false
	}
	var agent domain.AgentSession
	switch m.screen {
	case screenSessions:
		entries := m.sessionEntries()
		if m.runsCursor < 0 || m.runsCursor >= len(entries) || entries[m.runsCursor].session == nil {
			return domain.AgentSession{}, false
		}
		agent = entries[m.runsCursor].session.agent
	case screenBoard:
		row, ok := m.selected()
		if !ok || row.branch == nil {
			return domain.AgentSession{}, false
		}
		if agent, ok = row.branch.LatestAgent(); !ok {
			return domain.AgentSession{}, false
		}
	default:
		return domain.AgentSession{}, false
	}
	return agent, agent.SessionID != ""
}

// openSession is e, and a click on the open badge: the session goes to the
// port off the update loop, and the board says what it asked for.
func (m *Model) openSession() tea.Cmd {
	s, ok := m.openableSession()
	if !ok {
		return nil
	}
	return m.openAgent(s)
}

// openDir is enter on a repos row: a shell in the directory the row's agent
// session works in, below the checkout where it was started there, and the
// worktree otherwise.
func (m *Model) openDir() tea.Cmd {
	row, ok := m.selected()
	if m.opener == nil || !ok || row.branch == nil {
		return nil
	}
	dir := ""
	if agent, ok := row.branch.LatestAgent(); ok {
		dir = agent.Dir
	}
	if dir == "" && row.branch.Worktree != nil {
		dir = row.branch.Worktree.Path
	}
	if dir == "" {
		return nil
	}
	return m.openDirAt(dir)
}

// openDirAt hands one directory to the port off the update loop.
func (m *Model) openDirAt(dir string) tea.Cmd {
	m.err = nil
	m.notice = "opening " + dir
	opener := m.opener
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), sessionOpenTimeout)
		defer cancel()
		return sessionOpenedMsg{what: dir, err: opener.OpenDir(ctx, dir)}
	}
}

// openAgent hands one session to the port off the update loop.
func (m *Model) openAgent(s domain.AgentSession) tea.Cmd {
	m.err = nil
	m.notice = fmt.Sprintf("opening %s session %s", s.Agent(), s.SessionID)
	opener := m.opener
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), sessionOpenTimeout)
		defer cancel()
		return sessionOpenedMsg{what: "session " + s.SessionID, err: opener.OpenSession(ctx, s)}
	}
}

// applySessionOpened says how the open went. One the strategy could not reach
// is an error in the bar, never silence.
func (m *Model) applySessionOpened(msg sessionOpenedMsg) {
	if msg.err != nil {
		m.err = fmt.Errorf("tui: open %s: %w", msg.what, msg.err)
		return
	}
	m.notice = "opened " + msg.what
}

// openBadgePiece is the sessions tab's open badge, drawn in the repos pane's
// session badge's treatment.
func (m *Model) openBadgePiece() theme.Piece {
	return m.badgePiece(badge{kind: "session", label: "open", open: true})
}

// openBadgeCol is where the sessions heading drew the open badge, or false
// where it drew none. The renderer and the click read this one answer.
func (m *Model) openBadgeCol() (int, bool) {
	_, col, ok := m.runsHeadingLayout()
	return col, ok
}

// pressOpenBadge is a click on the sessions heading.
func (m *Model) pressOpenBadge(x int) tea.Cmd {
	col, ok := m.openBadgeCol()
	if !ok || x < col || x >= col+m.openBadgePiece().Width {
		return nil
	}
	return m.openSession()
}

// runsHeadingLayout is the sessions heading, and the column its open badge
// starts at where it has one. The badge outranks the transcript label on the
// right, and the counts on the left give way to it before it is dropped: a
// target that cannot be seen cannot be clicked. Dropped, it is dropped whole,
// and e still opens.
func (m *Model) runsHeadingLayout() (string, int, bool) {
	left, right := m.runsHeadingParts()
	_, openable := m.openableSession()
	if !openable || m.screen != screenSessions {
		if right == "" {
			return theme.Truncate(left, m.width), 0, false
		}
		return theme.Justify(left, right, m.width, theme.DropRight), 0, false
	}
	b := m.openBadgePiece()
	if rw := lipgloss.Width(right); right != "" && lipgloss.Width(left)+1+b.Width+1+rw <= m.width {
		col := m.width - rw - 1 - b.Width
		return theme.Pad(left, col) + b.View + " " + right, col, true
	}
	col := m.width - b.Width
	if col < 2 {
		return theme.Truncate(left, m.width), 0, false
	}
	return theme.Pad(theme.Truncate(left, col-1), col) + b.View, col, true
}
