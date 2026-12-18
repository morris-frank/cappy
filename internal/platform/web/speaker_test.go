package web_test

import (
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// A person's colour is a function of their name alone: the same on every
// page and every run, blind to case and spacing, and always one of the fixed
// palette's, so a person reads alike in every meeting.
func TestASpeakersColourIsStableFromTheirName(t *testing.T) {
	// Pinned: a change here recolours every person on every page.
	if got := string(web.SpeakerColour("Ada Lovelace")); got != pinned {
		t.Errorf(`SpeakerColour("Ada Lovelace") = %s, pinned at %s`, got, pinned)
	}
	if a, b := web.SpeakerColour("Quill Marlowe"), web.SpeakerColour("  quill   MARLOWE "); a != b {
		t.Errorf("case and spacing changed the colour: %s, %s", a, b)
	}
	palette := web.SpeakerPalette()
	for _, name := range []string{"Ada Lovelace", "Quill Marlowe", "Lucien Wobble", "Bo Example", "Cy Example", "Dee Example", "Eli Example", "Fay Example", ""} {
		if colour := web.SpeakerColour(name); !slices.Contains(palette, colour) {
			t.Errorf("%q is %s, not a palette colour", name, colour)
		}
	}
}

// The palette is a dozen colours around the brand text's, oklch(0.53 0.13
// 247.06): its chroma, a lightness that reads on white and on a tag's ground,
// hues spread evenly and no two alike.
func TestTheSpeakerPaletteIsADozenWellSeparatedBrandColours(t *testing.T) {
	type lch struct{ l, c, h float64 }
	var colours []lch
	for _, colour := range web.SpeakerPalette() {
		var l, c, h float64
		if _, err := fmt.Sscanf(string(colour), "oklch(%f %f %f)", &l, &c, &h); err != nil {
			t.Fatalf("%s is not an oklch colour: %v", colour, err)
		}
		if l < 0.45 || l > 0.56 || c != 0.13 || h < 0 || h >= 360 {
			t.Errorf("%s is outside lightness 0.45–0.56 at chroma 0.13", colour)
		}
		colours = append(colours, lch{l, c, h})
	}
	if len(colours) != 12 {
		t.Fatalf("%d colours, want 12", len(colours))
	}
	if colours[0].h != 247.06 {
		t.Errorf("the palette does not start at the brand hue: %v", colours[0])
	}
	for i, a := range colours {
		for _, b := range colours[i+1:] {
			gap := math.Abs(a.h - b.h)
			gap = math.Min(gap, 360-gap)
			ra, rb := a.h*math.Pi/180, b.h*math.Pi/180
			deltaE := math.Sqrt((a.l-b.l)*(a.l-b.l) + math.Pow(a.c*math.Cos(ra)-b.c*math.Cos(rb), 2) + math.Pow(a.c*math.Sin(ra)-b.c*math.Sin(rb), 2))
			if gap < 29.9 || deltaE < 0.1 {
				t.Errorf("%v and %v read alike: %.1f° apart, ΔE %.3f", a, b, gap, deltaE)
			}
		}
	}
}

const pinned = "oklch(0.530 0.13 307.06)"
