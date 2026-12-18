package tui

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// The header's worker button: where this desk sends, on every tab, and W or
// a click on it asks to send to the next listed worker. The switch moves
// only where the desk sends — no worker stops and no work moves — so its
// question says so.

// Reach is whether the active worker answered the last time it was asked.
// The zero value is unknown.
type Reach int

const (
	ReachUnknown Reach = iota
	ReachAnswering
	ReachSilent
)

// ChatReading is whether the worker polls chat. A worker that could not take
// the bot token's lock runs without chat, and the header badges it; Known
// false is a worker that did not say.
type ChatReading struct {
	Known   bool
	Polling bool
	// Why is the worker's words for not polling.
	Why string
}

// WorkerReading is where the desk sends: the active worker, the one W would
// switch to (empty with nothing to switch to), whether a variable pins it,
// and whether it is on this machine's loopback.
type WorkerReading struct {
	Active, Next string
	Pinned       bool
	Local        bool
	Reach        Reach
	Chat         ChatReading
}

// WorkerSwitch is the header's worker button. Declared beside its consumer;
// the composition root writes only the desk's own choice of worker.
type WorkerSwitch interface {
	Workers(ctx context.Context) (WorkerReading, error)
	SwitchTo(ctx context.Context, name string) (WorkerReading, error)
}

// WithWorkerSwitch is what draws the worker button and makes W a key.
func WithWorkerSwitch(s WorkerSwitch) Option {
	return func(m *Model) { m.workerSwitch = s }
}

type workerMsg struct {
	reading WorkerReading
	err     error
}

// readWorker reads the button, or nothing where no switch is wired.
func (m *Model) readWorker() tea.Cmd {
	if m.workerSwitch == nil {
		return nil
	}
	s := m.workerSwitch
	return func() tea.Msg {
		r, err := s.Workers(context.Background())
		return workerMsg{reading: r, err: err}
	}
}

// workerIndicator is the button: the active worker's name, in warning words
// while it is not answering and with a question mark while nobody asked.
func (m *Model) workerIndicator() string {
	if m.workerSwitch == nil {
		return ""
	}
	if !m.workerRead {
		return m.unknown("worker")
	}
	label := m.worker.Active
	switch m.worker.Reach {
	case ReachSilent:
		return m.parts.Tone(theme.StatusWarning, label+" not answering")
	case ReachUnknown:
		label += " ?"
	}
	return m.parts.Button(theme.Button{Label: label, Kind: theme.ButtonLink, Tone: theme.ToneSecondary}).View
}

// chatIndicator badges a worker running without chat, says nothing while it
// polls, and is unknown where it did not say.
func (m *Model) chatIndicator() string {
	switch {
	case m.workerSwitch == nil || !m.workerRead:
		return ""
	case !m.worker.Chat.Known:
		return m.unknown("chat")
	case !m.worker.Chat.Polling:
		return m.parts.Tone(theme.StatusWarning, "chat off")
	}
	return ""
}

// workerBadge is the title badge: the worker button, then its chat.
func (m *Model) workerBadge() string {
	return joinDrawn(m.workerIndicator(), m.chatIndicator())
}

// pressWorker is a click on the title badge, on the worker button: it is the
// badge's first part.
func (m *Model) pressWorker(x int) {
	box, ok := m.screenFrame().Bounds(theme.RegionTitleBadge)
	if button := m.workerIndicator(); ok && button != "" && x < box.Min.X+lipgloss.Width(button) {
		m.askToSwitchWorker()
	}
}

// askToSwitchWorker opens the question W answers, naming the worker it
// would send to; a pin and a single worker are said in words.
func (m *Model) askToSwitchWorker() {
	switch {
	case m.workerSwitch == nil:
		return
	case !m.workerRead:
		m.notice = "where the desk sends is unread — nothing to switch"
	case m.worker.Pinned:
		m.notice = "CAPPY_WORKER_URL pins the worker — unset it to switch"
	case m.worker.Next == "":
		m.notice = "config.toml lists no other worker"
	default:
		m.err = nil
		m.confirming = question{kind: switchWorker, target: m.worker.Next}
	}
}

// switchWorkerTo is y's answer: the switch the question named, unless the
// list moved under it.
func (m *Model) switchWorkerTo(name string) (tea.Model, tea.Cmd) {
	if name != m.worker.Next {
		m.err = fmt.Errorf("tui: the next worker is no longer %s; nothing was switched", name)
		return m, nil
	}
	r, err := m.workerSwitch.SwitchTo(context.Background(), name)
	if err != nil {
		m.err = err
		return m, nil
	}
	m.worker, m.workerRead, m.declined, m.err = r, true, false, nil
	m.notice = "now sending to " + r.Active
	if r.Reach == ReachSilent {
		m.notice += ", which is not answering"
	}
	return m, m.collect()
}
