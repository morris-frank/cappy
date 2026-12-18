package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// The header's indicators: the lower line's right, the same on every tab — an
// agent live, the tasks still to do, and the loop's pace,
// in that order; the worker the desk sends to and its chat follow them at the
// right edge as the title badge. Each is one of three answers: on, off, or unknown where
// nobody took the reading, and unknown is drawn, never dropped and never zero.

// Burn is the burn the sessions tab paces by, read on its own for the header:
// Pace also asks every subscription for its quota, which is a cost the
// header cannot pay on every tab.
type Burn interface {
	Burn(ctx context.Context) (BurnReading, error)
}

// BurnReading is this machine's spend against its own trailing median, and
// the loop's pacing window the same cheap read takes from its files. Known
// false is a burn nothing could read, PacingKnown false a pacing: the two
// fail apart.
type BurnReading struct {
	Known       bool
	Ratio       float64
	PacingKnown bool
	Pacing      LoopPacing
	// Hourly is the units this machine's claude transcripts spent in each
	// hour of the last week, oldest first, the last the hour At falls in; nil
	// where nothing was read. Codex's are never summed in: its tokens are not
	// these units.
	Hourly []int64
	At     time.Time
	// MedianFiveHours is the median active five-hour stretch the ratio is
	// against, the rate the quota tab's week is ruled at.
	MedianFiveHours int64
}

// WithBurn is what makes the header's burn more than unknown.
func WithBurn(b Burn) Option {
	return func(m *Model) { m.burnSource = b }
}

// burnMsg carries one read.
type burnMsg struct {
	reading BurnReading
	err     error
}

// readBurn reads the header's burn, or nothing where no port is wired.
func (m *Model) readBurn() tea.Cmd {
	if m.burnSource == nil {
		return nil
	}
	b := m.burnSource
	return func() tea.Msg {
		reading, err := b.Burn(context.Background())
		return burnMsg{reading: reading, err: err}
	}
}

// indicators is the header's lower line's right.
func (m *Model) indicators() string {
	return joinDrawn(m.liveIndicator(), m.tasksIndicator(), m.paceIndicator())
}

// joinDrawn is the parts drawn, two cells apart.
func joinDrawn(parts ...string) string {
	kept := parts[:0]
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "  ")
}

// unknown is label and a question mark, faint: a reading nobody took, in
// the fewest cells that still say so, since the line is on every tab.
func (m *Model) unknown(label string) string {
	return m.parts.Faint(label + " ?")
}

// liveIndicator is the live marker shimmering while a session is measured
// running, unknown while the agents source did not answer or no session was
// and one could not be measured, and nothing where every session was
// measured and none runs.
func (m *Model) liveIndicator() string {
	if !m.agentsMeasured() {
		return m.unknown("live")
	}
	if len(m.running()) > 0 {
		mark := ""
		if g := m.glyphs.Band("live"); g != "live" {
			mark = m.parts.Tone(theme.StatusInfo, g) + " "
		}
		return mark + m.parts.Shimmer("live", m.markPhase).View
	}
	if len(m.sessions()) > 0 {
		return m.unknown("live")
	}
	return ""
}

// agentsMeasured says the board's agents source answered.
func (m *Model) agentsMeasured() bool {
	for _, s := range m.board.Sources {
		if s.Name == domain.SourceAgents {
			return !s.Skipped && s.Err == nil
		}
	}
	return false
}

// tasksIndicator is the saved tasks still to do, as TaskCounts buckets them:
// the mark and the number, or a question mark where nobody read them.
func (m *Model) tasksIndicator() string {
	c := m.library.Counts()
	mark := m.parts.Muted(m.glyphs.Band("to do"))
	if !m.libraryRead || (c.Unknown > 0 && c.Saved+c.Running+c.Done == 0) {
		return mark + " " + m.parts.Faint("?")
	}
	return mark + " " + m.parts.Heading(strconv.Itoa(c.Saved))
}

// paceIndicator is the loop's pace in one: its mark says the window as
// workloop's Pacing decided it — a boost outranks a hold, a written hold the
// quota floor's, and the clock runs the rest — its colour and weight say
// who decided, bold for a window somebody wrote; the number after it is the
// relative burn, from whichever read it last: the header's own port or the
// sessions tab's pacing. Either unread is a question mark, never zero. It is
// the pacing button: a click on it is u.
func (m *Model) paceIndicator() string {
	burn := m.parts.Faint("?")
	if m.burnRead && m.burn.Known {
		burn = m.parts.Muted(fmt.Sprintf("%.1f×", m.burn.Ratio))
	}
	var mark string
	switch m.pacingOffer() {
	case offerUnknown:
		mark = m.parts.Faint(m.glyphs.StatusMark("unknown"))
	case offerStopBoost:
		mark = m.parts.Strong(theme.StatusPositive, m.glyphs.Band("boost"))
	case offerLiftHold:
		mark = m.parts.Strong(theme.StatusWarning, m.glyphs.Band("hold"))
	case offerFloorHeld:
		mark = m.parts.Tone(theme.StatusWarning, m.glyphs.Band("floor"))
	default:
		mark = m.parts.Muted(m.glyphs.Band("clock"))
	}
	return mark + " " + burn
}

// PacingDoor is the header's pacing button: it writes the loop's pacing files
// and returns the window they now say. Declared beside its consumer; the
// composition root writes through the writer `wave`'s pacing flags use.
type PacingDoor interface {
	StartBoost(ctx context.Context) (LoopPacing, error)
	StopBoost(ctx context.Context) (LoopPacing, error)
	LiftHold(ctx context.Context) (LoopPacing, error)
	// SetHold holds the loop for held, which the writer bounds, and why.
	SetHold(ctx context.Context, held time.Duration, why string) (LoopPacing, error)
}

// WithPacingDoor is what makes the header's pacing indicator a button, and u
// a key. A board built without one draws the indicator and offers nothing.
func WithPacingDoor(d PacingDoor) Option {
	return func(m *Model) { m.pacingDoor = d }
}

// pacingOffer is what the pacing button would do now.
type pacingOffer int

const (
	offerUnknown pacingOffer = iota
	offerNothing
	offerStartBoost
	offerStopBoost
	offerLiftHold
	// offerFloorHeld is the 5-hour quota floor holding the loop: measured,
	// never written, so there is nothing to lift, and a boost defers to it.
	offerFloorHeld
)

func (m *Model) pacingOffer() pacingOffer {
	switch {
	case !m.burnRead || !m.burn.PacingKnown:
		return offerUnknown
	case m.burn.Pacing.Boosted > 0:
		return offerStopBoost
	case m.burn.Pacing.Held > 0:
		return offerLiftHold
	case m.paced && m.pacing.Floor.Held:
		return offerFloorHeld
	case m.pacingDoor != nil:
		return offerStartBoost
	}
	return offerNothing
}

// pressPacing is a click on the indicators, on the pace indicator: they are
// right-aligned and it is their last part.
func (m *Model) pressPacing(x int) {
	box, ok := m.screenFrame().Bounds(theme.RegionIndicators)
	if ok && x >= box.Max.X-lipgloss.Width(m.paceIndicator()) {
		m.askToPace()
	}
}

// askToPace opens the question u answers, and is the whole of what u does: a
// floor hold and an unread pacing are said in words, and nothing is written.
func (m *Model) askToPace() {
	if m.pacingDoor == nil {
		return
	}
	switch offer := m.pacingOffer(); offer {
	case offerUnknown:
		m.notice = "the loop's pacing is unread — nothing to change"
	case offerFloorHeld:
		m.notice = "the quota floor holds the loop: it is measured, not written, so there is nothing to lift"
	case offerStartBoost, offerStopBoost, offerLiftHold:
		// A written hold's reason is said where it is lifted: the header
		// carries only its mark.
		m.err = nil
		m.confirming = question{kind: changePacing, number: int(offer), target: m.burn.Pacing.HoldReason}
	}
}

// typeHold is a key typed into an open loop's boost question: a digit, h or
// m spells a hold's length into it, and backspace takes one back, so u then
// 90 asks to hold for ninety minutes instead. Any other key is not one.
func (m *Model) typeHold(asked question, key string) bool {
	if asked.kind != changePacing || pacingOffer(asked.number) != offerStartBoost {
		return false
	}
	switch {
	case key == "backspace" && asked.chord != "":
		asked.chord = asked.chord[:len(asked.chord)-1]
	case len(key) == 1 && strings.Contains("0123456789hm", key):
		asked.chord += key
	default:
		return false
	}
	m.confirming = asked
	return true
}

// holdLength reads what typeHold spelled: bare trailing digits are minutes.
func holdLength(typed string) (time.Duration, error) {
	if typed[len(typed)-1] >= '0' && typed[len(typed)-1] <= '9' {
		typed += "m"
	}
	held, err := time.ParseDuration(typed)
	if err != nil || held <= 0 {
		return 0, fmt.Errorf("tui: %q is no length to hold for; nothing was written", typed)
	}
	return held, nil
}

// changePace is y's answer: the write the question named, and the window it
// leaves drawn at once rather than at the next read. A typed length makes an
// open loop's boost a hold of that length, with no reason: one is typed at a
// terminal or sent to the API.
func (m *Model) changePace(offer pacingOffer, typed string) (tea.Model, tea.Cmd) {
	if offer != m.pacingOffer() {
		m.err = fmt.Errorf("tui: the loop's pacing moved under the question; nothing was written")
		return m, nil
	}
	write, done := m.pacingDoor.StartBoost, "boost started"
	if typed != "" {
		held, err := holdLength(typed)
		if err != nil {
			m.err = err
			return m, nil
		}
		write = func(ctx context.Context) (LoopPacing, error) { return m.pacingDoor.SetHold(ctx, held, "") }
		done = "hold set for " + held.String()
	}
	switch offer {
	case offerStopBoost:
		write, done = m.pacingDoor.StopBoost, "boost stopped"
	case offerLiftHold:
		write, done = m.pacingDoor.LiftHold, "hold lifted"
	}
	pacing, err := write(context.Background())
	if err != nil {
		m.err = err
		return m, nil
	}
	m.burn.Pacing, m.declined, m.err, m.notice = pacing, false, nil, done
	return m, nil
}
