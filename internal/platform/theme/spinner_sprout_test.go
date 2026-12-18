package theme

import (
	"fmt"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

func TestEverySproutFrameIsOneCellWide(t *testing.T) {
	t.Parallel()
	// The line is held in place by a carriage return and the label is cut to
	// what is left after the glyph, so a frame that was two cells wide on some
	// terminals would move the label by one column every tick — which is why
	// the emoji variant of this animation is deliberately not the one taken.
	for i, f := range frames {
		if cells := lipgloss.Width(f); cells != 1 {
			t.Errorf("frame %d (%q) is %d cells wide, want 1", i, f, cells)
		}
	}
}

// sprout is Lime's dark components, the ramp's calibration: its stroke is
// brand lime.
func sprout() Components {
	return ComponentsAt(LimeSeed, Appearance{Variant: Dark}, colorprofile.TrueColor)
}

func TestTheSproutGrowsFromSoilToItsSchemesStrokeAndStaysThere(t *testing.T) {
	t.Parallel()
	// The ramp is the animation as much as the glyphs are: the seed is the
	// colour of the ground it is in, and the frames past the one it opens on
	// are the same plant waving rather than a second germination fading back.
	// It opens into the scheme's stroke, as the script's sprout() does: brand
	// lime on Lime's dark ground, and each binary's own elsewhere.
	const soilInk = "38;2;66;60;45"
	for name, c := range map[string]Components{
		"lime/dark":          sprout(),
		"lime/light":         ComponentsAt(LimeSeed, Appearance{Variant: Light}, colorprofile.TrueColor),
		"cappy-worker/dark":  ComponentsAt(seedOf("cappy-worker"), Appearance{Variant: Dark}, colorprofile.TrueColor),
		"cappy-corpus/light": ComponentsAt(seedOf("cappy-corpus"), Appearance{Variant: Light}, colorprofile.TrueColor),
	} {
		r, g, b, _ := c.scheme.Roles.Stroke.RGBA()
		strokeInk := fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)
		if got := c.Sprout(0); !strings.Contains(got, soilInk) {
			t.Errorf("%s: the first frame is %q, want it inked soil", name, got)
		}
		for i := 7; i < len(frames); i++ {
			if got := c.Sprout(i); !strings.Contains(got, strokeInk) {
				t.Errorf("%s: frame %d is %q, want it inked the stroke %s", name, i, got, strokeInk)
			}
		}
		if got := c.Sprout(3); strings.Contains(got, soilInk) || strings.Contains(got, strokeInk) {
			t.Errorf("%s: frame 3 is %q, want a mixture rather than either end", name, got)
		}
	}
	if got := sprout().Sprout(7); !strings.Contains(got, "38;2;153;220;71") {
		t.Errorf("Lime's open sprout is %q, want the script's dark stroke #99DC47", got)
	}
}

func TestOnlyTheGlyphIsInked(t *testing.T) {
	t.Parallel()
	// The label keeps Muted whatever the glyph is doing: the sprout is what
	// says "still working", and a counter that grew and greened with it would
	// be progress competing with the result the operator is waiting for.
	for i := range frames {
		if got := sprout().Sprout(i); !strings.HasSuffix(got, frames[i]+"\x1b[m") {
			t.Errorf("frame %d renders as %q, want the ink closed around the glyph alone", i, got)
		}
	}
}

func TestTheCycleIsAskedForByAnyIndex(t *testing.T) {
	t.Parallel()
	// The board counts frames from a tick that never resets, so the index this
	// is asked for is unbounded — and a counter that wrapped negative would be
	// a panic on a dashboard rather than a wrong colour.
	for _, i := range []int{-1, -len(frames), len(frames), 10 * len(frames)} {
		if got := sprout().Sprout(i); got == "" {
			t.Errorf("Sprout(%d) drew nothing", i)
		}
	}
}
