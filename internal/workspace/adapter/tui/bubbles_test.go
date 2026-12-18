package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// wheel drives one notch at a cell: -1 up, 1 down.
func wheel(t *testing.T, m *Model, x, y, delta int) {
	t.Helper()
	button := tea.MouseWheelDown
	if delta < 0 {
		button = tea.MouseWheelUp
	}
	_, cmd := m.Update(tea.MouseWheelMsg{X: x, Y: y, Button: button})
	run(t, m, cmd)
}

// clickOn clicks the first cell where want is drawn.
func clickOn(t *testing.T, m *Model, want string) {
	t.Helper()
	x, y := cellOf(t, m, want)
	click(m, x, y)
}

// cellOf is the column and row where want first appears in the frame.
func cellOf(t *testing.T, m *Model, want string) (int, int) {
	t.Helper()
	for y, line := range strings.Split(frame(m), "\n") {
		plain := ansi.Strip(line)
		if i := strings.Index(plain, want); i >= 0 {
			return theme.Cells(plain[:i]), y
		}
	}
	t.Fatalf("%q is not drawn:\n%s", want, frame(m))
	return 0, 0
}

// The wheel scrolls the pane under the pointer, whichever has focus: over the
// transcript it scrolls the transcript and the selection stays; over the list
// it moves the selection. Neither takes focus.
func TestTheWheelScrollsTheSessionsPaneUnderThePointer(t *testing.T) {
	t.Parallel()
	m := entryBoard(t, 120, WithTranscripts(longTranscripts()))
	content := m.geometry().content
	paneX := content.Min.X + m.runsListWidth() + 5
	y := content.Min.Y + 3

	wheel(t, m, paneX, y, 1)
	wheel(t, m, paneX, y, 1)
	if m.previewOffset != 2 || m.runsCursor != 0 {
		t.Errorf("two notches over the transcript: offset %d cursor %d, want 2 and 0", m.previewOffset, m.runsCursor)
	}
	if m.paneFocused() {
		t.Error("the wheel focused the transcript")
	}
	// One notch short of the end, then two notches: the second meets the clamp.
	limit := m.paneLineCount() - m.runsHeight()
	m.scrollPane(limit - 1 - m.previewOffset)
	wheel(t, m, paneX, y, 1)
	wheel(t, m, paneX, y, 1)
	if m.previewOffset != limit {
		t.Errorf("the wheel scrolled the transcript past its end: offset %d, want %d", m.previewOffset, limit)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	wheel(t, m, content.Min.X+4, y, 1)
	if m.runsCursor != 1 {
		t.Errorf("a notch over the list with the transcript focused left the cursor on %d", m.runsCursor)
	}
}

// The transcript is theme's viewport: a transcript longer than the pane draws
// a scrollbar at the pane's right edge, the thumb moving down as it scrolls.
func TestALongTranscriptDrawsAScrollbar(t *testing.T) {
	t.Parallel()
	m := entryBoard(t, 120, WithTranscripts(longTranscripts()))
	content := m.geometry().content
	edge := m.width - 1
	thumbAt := func() int {
		lines := strings.Split(frame(m), "\n")
		for y := content.Min.Y + 1; y < content.Max.Y; y++ {
			if r := []rune(ansi.Strip(lines[y])); len(r) > edge && r[edge] == '┃' {
				return y
			}
		}
		return -1
	}
	top := thumbAt()
	if top < 0 {
		t.Fatalf("no scrollbar thumb at column %d:\n%s", edge, frame(m))
	}
	for range 60 {
		m.scrollPane(1)
	}
	if got := thumbAt(); got <= top {
		t.Errorf("scrolled to the end, the thumb is at row %d, was %d", got, top)
	}
}

// The list is theme's: the selected session is marked by the one selection
// bar, which still reads with colour stripped.
func TestTheSessionsListMarksTheSelectionWithThemesBar(t *testing.T) {
	t.Parallel()
	m := entryBoard(t, 120)
	_, y := cellOf(t, m, "full-status")
	line := ansi.Strip(strings.Split(frame(m), "\n")[y])
	if !strings.HasPrefix(line, theme.SelectionBar) {
		t.Errorf("the selected row = %q, want theme's selection bar first", line)
	}
	if strings.Contains(frame(m), "▸") {
		t.Errorf("the old cursor is still drawn:\n%s", frame(m))
	}
}

// The burn is the pace indicator's number, a region the frame can hit, and
// an unread burn is still said; the chain's phase is the cockpit's, not the
// sessions tab's header.
func TestTheBurnIsThePaceIndicatorsNumber(t *testing.T) {
	t.Parallel()
	for _, pace := range []Pacing{{Agents: 3, BurnKnown: true, BurnRatio: 1.2}, {}} {
		m := waveBoard(t, WithPace(stubPace{pacing: pace}),
			WithLoop(stubLoop{step: LoopStep{Phase: PhaseSupervising}}))
		burn := "unknown 1.2×"
		if !pace.BurnKnown {
			burn = "unknown ?"
		}
		x, y := cellOf(t, m, burn)
		if y >= m.tabLine() {
			t.Errorf("%q is drawn under the header, at row %d", burn, y)
		}
		if hit := m.screenFrame().Hit(x, y); hit.Region != theme.RegionIndicators {
			t.Errorf("%q is in region %q, want the indicators", burn, hit.Region)
		}
		if header := strings.Join(headerRows(m), "\n"); strings.Contains(header, "supervisor running") {
			t.Errorf("the sessions tab's header still draws the phase:\n%s", header)
		}
	}
}

// The quota board is theme's viewport: longer than the tab it draws a
// scrollbar, and the wheel over it scrolls it, bounded at both ends.
func TestTheWheelScrollsTheQuotaBoard(t *testing.T) {
	t.Parallel()
	m := quotaBoard(&stubQuota{board: quotaFixture}, 100, 18)
	showQuota(t, m)
	content := m.geometry().content
	if !strings.Contains(frame(m), "┃") {
		t.Errorf("a board longer than the tab draws no scrollbar:\n%s", frame(m))
	}
	for range 40 {
		wheel(t, m, 10, content.Min.Y+1, 1)
	}
	if got := frame(m); !strings.Contains(got, "claude/default") {
		t.Errorf("the wheel never reached the endpoint board:\n%s", got)
	}
	for range 40 {
		wheel(t, m, 10, content.Min.Y+1, -1)
	}
	if m.quotaScroll != 0 {
		t.Errorf("the wheel scrolled past the top: %d", m.quotaScroll)
	}
}
