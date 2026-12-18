package theme_test

import (
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// A card is exactly w by h, its title and note in its top edge, and every body
// line cut to the inside or padded to it, so cards side by side align.
func TestACardIsExactlyItsSizeWithItsTitleInItsEdge(t *testing.T) {
	c := theme.ComponentsAt(theme.LimeSeed, theme.Appearance{Variant: theme.Dark, Source: theme.Terminal}, colorprofile.TrueColor)
	body := []string{"short", strings.Repeat("a rather long line ", 10), "", "four", "five"}
	for _, w := range []int{12, 40, 100} {
		for _, h := range []int{0, 3, 4, 9} {
			lines := c.Card("task loop", "3 lanes", body, w, h)
			want := h
			if h == 0 {
				want = len(body) + 2
			}
			if len(lines) != want {
				t.Errorf("%dx%d: %d lines, want %d", w, h, len(lines), want)
			}
			for _, line := range lines {
				if got := theme.Cells(line); got != w {
					t.Errorf("%dx%d: a line is %d wide: %q", w, h, got, ansi.Strip(line))
				}
			}
			top := ansi.Strip(lines[0])
			if !strings.HasPrefix(top, "╭") || !strings.HasSuffix(top, "╮") || !strings.HasPrefix(ansi.Strip(lines[len(lines)-1]), "╰") {
				t.Errorf("%dx%d: no box: %q", w, h, top)
			}
			if w >= 40 && !strings.Contains(top, "task loop · 3 lanes") {
				t.Errorf("%dx%d: the title is not in the edge: %q", w, h, top)
			}
		}
	}
}

// Neighbouring cards are CardGap apart: Beside puts blank cells between two,
// Stack blank rows between each.
func TestCardsAreOneGapApart(t *testing.T) {
	a, b := []string{"aa", "aa"}, []string{"bb", "bb"}
	if got := theme.Beside(a, b); len(got) != 2 || got[0] != "aa"+strings.Repeat(" ", theme.CardGap)+"bb" {
		t.Errorf("Beside = %q", got)
	}
	got := theme.Stack(a, b, a)
	if len(got) != 6+2*theme.CardGap || got[2] != "" || got[4+theme.CardGap] != "" {
		t.Errorf("Stack = %q", got)
	}
}
