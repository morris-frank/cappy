package tui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// OverviewStarter starts the cockpit's overview: an agent asked what is
// running, what is blocked, what is left and how long it will take. Overview
// returns once the first turn is running, and ready is called once, from
// another goroutine, with the session that turn can be resumed in, nil where
// none is known, or the error that ended it. Declared here beside its consumer, and
// without a context for ReviewStarter's reason: the turn outlives the key.
//
// This is the cockpit's one door. The cockpit writes nothing itself; what the
// session does is the agent's, under what the composition root allows it.
type OverviewStarter interface {
	Overview(ready func(*domain.AgentSession, error)) error
}

// WithOverviewStarter is what makes the cockpit's o more than nothing. A
// board built without one neither asks nor lists it.
func WithOverviewStarter(s OverviewStarter) Option {
	return func(m *Model) { m.overview = s }
}

// overviewMsg is the first turn's end: the session to open, or why not.
type overviewMsg struct {
	session *domain.AgentSession
	err     error
}

// askForOverview opens the question, and is the whole of what o does.
func (m *Model) askForOverview() {
	if m.overview == nil {
		return
	}
	if m.overviewing {
		m.notice = "an overview is already being read"
		return
	}
	m.err = nil
	m.confirming = question{kind: getOverview}
}

// startOverview is y's answer: the first turn starts, the board stays up,
// and the returned command waits for that turn to end.
func (m *Model) startOverview() (tea.Model, tea.Cmd) {
	done := make(chan overviewMsg, 1)
	if err := m.overview.Overview(func(s *domain.AgentSession, err error) { done <- overviewMsg{s, err} }); err != nil {
		m.err = err
		return m, nil
	}
	m.declined, m.err, m.overviewing = false, nil, true
	m.notice = "overview: claude is reading the work — it opens when ready"
	return m, func() tea.Msg { return <-done }
}

// openOverview hands the session the first turn left to the focus port, as e
// would: the board's own terminal is never handed to it.
func (m *Model) openOverview(msg overviewMsg) (tea.Model, tea.Cmd) {
	m.overviewing = false
	if msg.err != nil {
		m.err = fmt.Errorf("tui: the overview: %w", msg.err)
		return m, nil
	}
	// A session nobody named, or no port to open it through, is said; the
	// events stream names it in the log.
	if msg.session == nil || m.opener == nil {
		m.notice = "overview: running on the worker, its session named in the log"
		return m, m.refreshCockpit()
	}
	return m, tea.Batch(m.openAgent(*msg.session), m.refreshCockpit())
}
