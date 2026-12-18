package tui

import (
	"context"
	"errors"
	"io/fs"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// The log tab: the watch's log, tailed live. A record appears on the frame
// tick after it is written. Following the end is the only mode: scrolling up
// holds the view while records arrive, and scrolling back down to the end
// follows again, with no key of its own. Each line is drawn through theme.LogRecord, so a
// record reads here as it reads on a terminal the watch logged to directly.
// The tab reads and writes nothing else.

// WatchLog tails the watch's log. Declared beside its consumer; the file is
// the composition root's.
type WatchLog interface {
	// Tail answers the complete lines written at or after offset.
	Tail(ctx context.Context, offset int64) (LogChunk, error)
}

// LogChunk is one tail: its lines, the offset the next starts at, and whether
// the lines follow what was read before or replace it.
type LogChunk struct {
	Lines []string
	Next  int64
	Reset bool
}

// WithWatchLog wires the log tab. A board built without one still has the
// tab, and it says nothing is wired rather than drawing an empty pane.
func WithWatchLog(l WatchLog) Option {
	return func(m *Model) { m.logSource = l }
}

// logKeep is how many lines the tab holds; older ones are let go from the top.
const logKeep = 5000

type logMsg struct {
	chunk LogChunk
	err   error
}

// tailLog reads what was written since the last read, and draws it, off the
// event loop, so a long first read keeps every key and tab answering; only one
// read at a time.
func (m *Model) tailLog() tea.Cmd {
	source, from := m.logSource, m.logNext
	if source == nil || m.logReading {
		return nil
	}
	m.logReading = true
	return func() tea.Msg {
		chunk, err := source.Tail(context.Background(), from)
		chunk.Lines = theme.LogRecords(chunk.Lines)
		return logMsg{chunk: chunk, err: err}
	}
}

// applyLog appends a tail, keeps the lines a failed read left standing, and
// keeps the end in view unless the operator scrolled away from it.
func (m *Model) applyLog(msg logMsg) {
	m.logRead, m.logReading, m.logErr = true, false, msg.err
	if msg.err != nil {
		return
	}
	if msg.chunk.Reset {
		m.logLines = nil
	}
	m.logLines = append(m.logLines, msg.chunk.Lines...)
	if cut := len(m.logLines) - logKeep; cut > 0 {
		m.logLines = append([]string(nil), m.logLines[cut:]...)
		m.logScroll = max(0, m.logScroll-cut)
	}
	m.logNext = msg.chunk.Next
	if !m.logScrolled {
		m.logScroll = m.logMaxScroll()
	}
	m.logScroll = min(m.logScroll, m.logMaxScroll())
}

func (m *Model) logMaxScroll() int {
	return max(0, len(m.logLines)-m.logBodyHeight())
}

// logBodyHeight is the body less the line a failed read spends.
func (m *Model) logBodyHeight() int {
	if m.logErr != nil {
		return max(1, m.logHeight()-1)
	}
	return m.logHeight()
}

// scrollLog moves the view by delta lines. Reaching the end follows it again.
func (m *Model) scrollLog(delta int) {
	m.logScroll = max(0, min(m.logScroll+delta, m.logMaxScroll()))
	m.logScrolled = m.logScroll < m.logMaxScroll()
}

// handleLogKey is the tab's keymap: scroll, and the keys every screen has.
func (m *Model) handleLogKey(key string) (tea.Model, tea.Cmd) {
	page := max(1, m.logBodyHeight()-1)
	switch key {
	case "q":
		return m, tea.Quit
	case "?":
		m.helping = !m.helping
	case "esc":
		m.helping = false
	case "down":
		m.scrollLog(1)
	case "up":
		m.scrollLog(-1)
	case "ctrl+f", "pgdown":
		m.scrollLog(page)
	case "ctrl+b", "pgup":
		m.scrollLog(-page)
	case "g", "home":
		m.scrollLog(-len(m.logLines))
	}
	return m, nil
}

// logBody draws the log in theme's viewport under the failure a read left
// standing, or says why there is no log to draw.
func (m *Model) logBody() string {
	var lines []string
	switch {
	case m.logSource == nil:
		lines = []string{m.waveNote("no watch log is wired for this board")}
	case m.logErr != nil && len(m.logLines) == 0 && errors.Is(m.logErr, fs.ErrNotExist):
		lines = []string{
			m.waveNote("no watch log here yet: nothing has hosted watch on this data root"),
			m.parts.Muted(theme.Truncate("  "+logReason(m.logErr), m.width)),
		}
	case m.logErr != nil:
		lines = append([]string{m.parts.Tone(theme.StatusNegative, theme.Truncate("  the watch log could not be read: "+logReason(m.logErr), m.width))},
			m.logView()...)
	case !m.logRead:
		lines = []string{m.waveNote("reading the watch log…")}
	case len(m.logLines) == 0:
		lines = []string{m.waveNote("the watch log is empty: nothing has been logged yet")}
	default:
		lines = m.logView()
	}
	return strings.Join(padLines(lines, m.logHeight()), "\n") + "\n"
}

// logView is the log's lines in the viewport, each cut to it.
func (m *Model) logView() []string {
	vp := m.parts.Viewport(m.width, m.logBodyHeight())
	top := min(m.logScroll, len(m.logLines))
	shown := make([]string, len(m.logLines))
	copy(shown, m.logLines)
	for i := top; i < min(len(shown), top+m.logBodyHeight()); i++ {
		shown[i] = theme.Truncate(shown[i], vp.Width())
	}
	vp.SetContentLines(shown)
	vp.SetYOffset(m.logScroll)
	return strings.Split(m.parts.ScrollView(vp), "\n")
}

// logReason puts the reason before the path, so a narrow pane cutting the
// line keeps why and loses where.
func logReason(err error) string {
	var path *fs.PathError
	if errors.As(err, &path) {
		return path.Err.Error() + ": " + path.Path
	}
	return err.Error()
}
