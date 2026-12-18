package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestTheBoardsSpinnerIsTheOneTheThemeOwns(t *testing.T) {
	t.Parallel()
	// The board typed out its own braille cycle beside the spinner's, so the
	// two animations cappy has were free to drift into two different tools
	// saying "still working" two different ways. It asks the theme now, and
	// this is what would fail if a second cycle were typed here again. The
	// glyph alone: the board's frame reaches the operator through the same
	// writer everything else does, which strips the ink a buffer cannot show.
	m := newModel(t, 100, 32)
	m.loading = true
	m.frame = 4

	header := strings.Join(headerRows(m), "\n")
	if !strings.Contains(header, ansi.Strip(m.parts.Sprout(4))) {
		t.Errorf("the header does not carry the theme's fourth frame: %q", header)
	}
}

func TestTheBoardSaysNothingWhileItIsNotCollecting(t *testing.T) {
	t.Parallel()
	// The spinner is the only thing on the header that claims work is in
	// flight, so a board that is merely idle must not be wearing one.
	m := newModel(t, 100, 32)
	m.loading = false
	m.frame = 4

	header := firstLine(frame(m), "cappy-worker")
	if strings.Contains(header, ansi.Strip(m.parts.Sprout(4))) {
		t.Errorf("the header carries a spinner with nothing collecting: %q", header)
	}
}
