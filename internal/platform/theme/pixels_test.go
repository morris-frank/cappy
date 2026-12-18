package theme_test

import (
	"image/color"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// Two grid rows share one terminal row, a cell holding two tones drawing the
// upper as its ink and the lower as its ground, so a pixel mark keeps its
// square proportions in a header as it does in a banner.
func TestAPixelGridIsHalfBlocksTwoRowsToACell(t *testing.T) {
	t.Parallel()
	tones := map[byte]color.Color{'m': lipgloss.Color("#D23628"), 'h': lipgloss.Color("#F0EEE1")}
	rows := theme.PixelRows([]string{".m", "mh", "m."}, tones)
	if len(rows) != 2 {
		t.Fatalf("three grid rows drew %d terminal rows, want 2", len(rows))
	}
	if got := ansi.Strip(rows[0]); got != "▄▀" {
		t.Errorf("first row = %q, want ▄▀", got)
	}
	if got := ansi.Strip(rows[1]); got != "▀" {
		t.Errorf("second row = %q, want ▀ with the blank cell trimmed", got)
	}
}

// A pixel frame is drawn as it was painted: the loop does not re-ink it.
func TestAPixelFrameIsDrawnAsPainted(t *testing.T) {
	t.Parallel()
	tones := map[byte]color.Color{'m': lipgloss.Color("#D23628")}
	frame := theme.PixelFrame([]string{"mm", "mm"}, tones)
	loop, err := theme.NewMarkLoop([]theme.MarkFrame{frame}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := loop.Frame(0); len(got) != 1 || got[0] != frame.Lines[0] {
		t.Errorf("Frame(0) = %q, want the painted row %q", got, frame.Lines)
	}
}
