package theme

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
)

// terminalScreen replays what the spinner wrote the way a terminal would: a
// carriage return moves the cursor back to column zero and everything after it
// overwrites what was there rather than appending to it, and a newline leaves
// the line behind as it stands. What comes back is what an operator is looking
// at, which is the thing these tests are about — the byte stream is correct in
// every case where the screen is wrong.
func terminalScreen(written string) []string {
	var screen []string
	var line []rune
	col := 0
	flush := func() {
		screen = append(screen, strings.TrimRight(string(line), " "))
		line, col = nil, 0
	}
	for _, r := range written {
		switch r {
		case '\r':
			col = 0
		case '\n':
			flush()
		default:
			for col >= len(line) {
				line = append(line, ' ')
			}
			line[col] = r
			col++
		}
	}
	flush()
	return screen
}

// terminalLine is terminalScreen for the writes that never end a line.
func terminalLine(written string) string {
	screen := terminalScreen(written)
	return screen[len(screen)-1]
}

func TestAPermanentLineDoesNotInheritTheFramesTail(t *testing.T) {
	t.Parallel()
	// The published-note path rendered as
	// "/…/2026-09-18 Acme++.mdcom …G73KYVGIYSDB (1m35s)": the line was
	// written straight over the frame, so the frame's tail stayed beside it.
	var buf bytes.Buffer
	s := NewSpinner(&buf, "cappy-corpus")

	s.frame(0, "fetching 2/99 artifacts: teams transcript (1m35s)")
	s.line("/vault/2026-09-18 Acme++.md")

	want := []string{"cappy-corpus: /vault/2026-09-18 Acme++.md", ""}
	if got := terminalScreen(buf.String()); !slices.Equal(got, want) {
		t.Errorf("terminal holds %q, want %q — the frame's tail is not part of the line", got, want)
	}
}

func TestClearErasesTheWidestLineDrawnAndNotTheLastOne(t *testing.T) {
	t.Parallel()
	// A label that shrinks by more than the frame's three trailing spaces leaves
	// the tail of the longer one behind, and clear covering only the current
	// label is what left it there at Stop.
	var buf bytes.Buffer
	s := NewSpinner(&buf, "cappy-corpus")

	s.frame(0, "fetching 2/99 artifacts: teams transcript for somebody (1m35s)")
	s.frame(1, "publishing")
	s.clear()

	if got := terminalLine(buf.String()); got != "" {
		t.Errorf("terminal holds %q after clear, want an empty line", got)
	}
}

func TestClearErasesALabelsWideGlyphsByColumnRatherThanByByte(t *testing.T) {
	t.Parallel()
	// A byte count says a three-byte glyph occupies three cells. It occupies one,
	// or two when it is wide, so a label carrying either is erased by the wrong
	// amount — and the wide case is the one that leaves something on the screen.
	var buf bytes.Buffer
	s := NewSpinner(&buf, "cappy-corpus")

	s.frame(0, "読んでいます 7/38")
	s.clear()

	if got := terminalLine(buf.String()); got != "" {
		t.Errorf("terminal holds %q after clear, want the wide label fully erased", got)
	}
}

func TestClearWritesNothingWhenNothingWasDrawn(t *testing.T) {
	t.Parallel()
	// The guarantee the non-terminal path rests on: no animation means no width
	// to erase, so no carriage return reaches a log.
	var buf bytes.Buffer
	NewSpinner(&buf, "cappy-corpus").clear()

	if buf.Len() != 0 {
		t.Errorf("expected nothing written, got %q", buf.String())
	}
}

func TestAFrameIsCutToTheTerminalRatherThanWrappingOntoASecondLine(t *testing.T) {
	// A frame wider than the terminal wraps, and a carriage return cannot reach
	// the line it wrapped from — so every tick leaves a line behind and the
	// spinner becomes a column of braille.
	for _, width := range narrowSpinnerWidths {
		t.Setenv("COLUMNS", strconv.Itoa(width))

		var buf bytes.Buffer
		s := NewSpinner(&buf, "cappy-corpus")
		s.frame(0, "fetching 27/99 artifacts: teams transcript for somebody (1m35s)")

		got := terminalLine(buf.String())
		if cells := lipgloss.Width(got); cells > width {
			t.Errorf("width %d: the frame is %d cells wide: %q", width, cells, got)
		}
		if !strings.HasPrefix(got, frames[0]+" fetching 27/99") {
			t.Errorf("width %d: expected the head of the label to survive, got %q", width, got)
		}
	}
}

func TestAPermanentLineIsFoldedRatherThanCut(t *testing.T) {
	// A permanent line is not held by a carriage return, so nothing is lost by
	// letting it use a second line — and what it names is usually a path, which
	// is the one thing that must not lose its tail.
	t.Setenv("COLUMNS", "50")

	var buf bytes.Buffer
	s := NewSpinner(&buf, "cappy-corpus")
	s.line("/vault/2026-09-18 a meeting note with a long name.md")

	screen := terminalScreen(buf.String())
	if len(screen) < 3 {
		t.Fatalf("expected the line to fold, terminal holds %q", screen)
	}
	if !strings.Contains(strings.Join(screen, " "), "a long name.md") {
		t.Errorf("expected the whole path to survive the fold, terminal holds %q", screen)
	}
	for _, line := range screen {
		if cells := lipgloss.Width(line); cells > 50 {
			t.Errorf("line is %d cells wide: %q", cells, line)
		}
	}
}

// narrowSpinnerWidths is the three widths this repository lays out against.
var narrowSpinnerWidths = []int{50, 60, 80}

func TestACountedFrameDrawsTheBarBeforeTheLabelAndStillFits(t *testing.T) {
	// A sweep that knows how much work it has shows how far along it is as
	// theme's line progress, and the bar is cut with the rest rather than
	// pushing the frame onto a second line.
	for _, width := range narrowSpinnerWidths {
		t.Setenv("COLUMNS", strconv.Itoa(width))

		var buf bytes.Buffer
		s := NewSpinner(&buf, "cappy-corpus")
		s.Count(1, 4)
		s.frame(0, "reading 1/4 accounts, 12 artifacts found, 1 failed")

		got := terminalLine(buf.String())
		if cells := lipgloss.Width(got); cells > width {
			t.Errorf("width %d: the frame is %d cells wide: %q", width, cells, got)
		}
		bar := stripped(s.styles.LineProgress(0.25, spinnerBar).View)
		if !strings.HasPrefix(got, frames[0]+" "+bar+" reading 1/4") {
			t.Errorf("width %d: want the bar %q before the label, got %q", width, bar, got)
		}
	}
}

func TestAnUncountedFrameDrawsNoBar(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	s := NewSpinner(&buf, "cappy-corpus")
	s.Count(3, 4)
	s.Count(0, 0)
	s.frame(0, "publishing notes")
	if got := terminalLine(buf.String()); !strings.HasPrefix(got, frames[0]+" publishing notes") {
		t.Errorf("a frame with no counter drew %q, want the label alone", got)
	}
}

func stripped(s string) string {
	var buf bytes.Buffer
	_, _ = NewPlainWriter(&buf).Write([]byte(s))
	return buf.String()
}
