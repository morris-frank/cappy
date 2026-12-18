package theme

import (
	"errors"
	"image/color"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	markRed  = color.RGBA{R: 0xD2, G: 0x36, B: 0x28, A: 0xFF}
	markGold = color.RGBA{R: 0xB4, G: 0x82, B: 0x40, A: 0xFF}
)

func twoFrames() []MarkFrame {
	return []MarkFrame{
		{Lines: []string{"▄▄▄", "█▓█", "▀ ▀"}},
		{Lines: []string{" ▄ ", "█▓█", " ▀ "}, Palette: map[rune]color.Color{'▓': markGold}},
	}
}

func TestAMarkWhoseFramesDifferInHeightIsRefused(t *testing.T) {
	t.Parallel()
	// A renderer lays the mark out by its height; a shorter frame would shift
	// what is drawn below it every cycle.
	frames := append(twoFrames(), MarkFrame{Lines: []string{"▄▄▄", "█▓█"}})
	if _, err := NewMarkLoop(frames, nil, markRed); !errors.Is(err, ErrUnevenMark) {
		t.Errorf("expected ErrUnevenMark, got %v", err)
	}
}

func TestAFramesPaletteOverridesTheLoopsForThatFrameOnly(t *testing.T) {
	t.Parallel()
	m, err := NewMarkLoop(twoFrames(), map[rune]color.Color{'▓': markRed}, markRed)
	if err != nil {
		t.Fatal(err)
	}
	red := lipgloss.NewStyle().Foreground(markRed).Render("▓")
	gold := lipgloss.NewStyle().Foreground(markGold).Render("▓")

	if row := m.Frame(0)[1]; !strings.Contains(row, red) || strings.Contains(row, gold) {
		t.Errorf("frame 0 should draw ▓ in the loop's red, got %q", row)
	}
	if row := m.Frame(1)[1]; !strings.Contains(row, gold) {
		t.Errorf("frame 1 should draw ▓ in its own gold, got %q", row)
	}
}

// TestALeadInPlaysOnceAndThenTheLoopCycles: frame i is the lead-in's while one
// is left and the cycle's after, never the lead-in again.
func TestALeadInPlaysOnceAndThenTheLoopCycles(t *testing.T) {
	t.Parallel()
	lead := []MarkFrame{{Lines: []string{"  ▄", "  █", "  ▀"}}, {Lines: []string{" ▄▄", " █▓", " ▀ "}}}
	m, err := NewMarkLoopWithLeadIn(lead, twoFrames(), nil, markRed)
	if err != nil {
		t.Fatal(err)
	}
	if m.Lead() != 2 || m.Len() != 4 {
		t.Fatalf("Lead() = %d, Len() = %d, want 2 and 4", m.Lead(), m.Len())
	}
	top := func(i int) string { return ansi.Strip(m.Frame(i)[0]) }
	for i, want := range []string{"  ▄", " ▄▄", "▄▄▄", " ▄ ", "▄▄▄", " ▄ ", "▄▄▄"} {
		if got := top(i); got != want {
			t.Errorf("frame %d's top row = %q, want %q", i, got, want)
		}
	}
	for i := range m.Len() + 4 {
		if got := len(m.Frame(i)); got != m.Height() {
			t.Errorf("frame %d is %d rows, want the mark's %d", i, got, m.Height())
		}
	}
}

func TestALeadInOfAnotherHeightIsRefused(t *testing.T) {
	t.Parallel()
	lead := []MarkFrame{{Lines: []string{"▄▄▄", "█▓█"}}}
	if _, err := NewMarkLoopWithLeadIn(lead, twoFrames(), nil, markRed); !errors.Is(err, ErrUnevenMark) {
		t.Errorf("expected ErrUnevenMark, got %v", err)
	}
}
