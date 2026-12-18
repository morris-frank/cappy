package tui

import (
	"fmt"
)

// Watch is the `watch` a launch keeps running beside the board: attached to
// one another process holds, or hosted in this one. Declared beside its
// consumer; the lock, the surfaces and the pid file are the composition
// root's, and the board only reads what it is told and asks before it stops
// anything.
type Watch interface {
	// WatchState is a reading of memory the composition root holds, cheap
	// enough for the frame tick.
	WatchState() WatchState
	// StopPoller stops the process pid, which WatchState named as holding
	// chat's poll, and refuses if something else holds it now.
	StopPoller(pid int) error
}

// WatchState is what the board draws about the watch.
type WatchState struct {
	// Err is why the watch this launch hosted stopped; nil while it runs,
	// or when this launch attached to another's. The header says "watch
	// failed" while it is set.
	Err error
	// Conflict says chat's getUpdates answers that another process is
	// polling the bot, and PollerPID is that process where the pid file
	// names a live one, else zero.
	Conflict  bool
	PollerPID int
	// VaultCopies are the conflict copies in the team vault's checkout,
	// shown until each is deleted.
	VaultCopies []string
}

// WithWatch is what makes t more than a key that does nothing.
func WithWatch(w Watch) Option {
	return func(m *Model) {
		m.watch = w
		m.readWatch()
	}
}

func (m *Model) readWatch() {
	if m.watch != nil {
		m.watchState = m.watch.WatchState()
	}
}

// watchLine is the header's status badge while chat's poll is held elsewhere,
// on every tab, because until it is resolved the chat surface this launch is
// running hears nothing; the repos tab's shortcut bar offers t to stop it.
func (m *Model) watchLine() string {
	s := m.watchState
	switch {
	case !s.Conflict:
		return ""
	case s.PollerPID > 0:
		return fmt.Sprintf("pid %d polls chat", s.PollerPID)
	default:
		return "chat polled, no pid"
	}
}

// askToStopPoller opens the question naming the pid. Nothing is signalled
// here; a conflict with no pid to name offers nothing to stop.
func (m *Model) askToStopPoller() {
	if m.watch == nil || !m.watchState.Conflict || m.watchState.PollerPID <= 0 {
		return
	}
	m.err = nil
	m.confirming = question{kind: stopPoller, number: m.watchState.PollerPID}
}

// stopPollerAnswered is the second act: the pid the operator read is checked
// back against the reading, and only then signalled.
func (m *Model) stopPollerAnswered(pid int) (*Model, error) {
	m.readWatch()
	if !m.watchState.Conflict || m.watchState.PollerPID != pid {
		return m, fmt.Errorf("tui: pid %d no longer holds chat's poll; nothing was stopped", pid)
	}
	if err := m.watch.StopPoller(pid); err != nil {
		return m, err
	}
	m.declined = false
	m.notice = fmt.Sprintf("stopped pid %d — chat polls here on its next try", pid)
	return m, nil
}
