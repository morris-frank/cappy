package theme_test

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// TestEachBinaryIsNamedInAColourOfItsOwn is the whole of what a brand buys: a
// scrollback holding both of these tools says which one is speaking before the
// name is read. Two binaries rendering identically would make the colour
// decorative rather than identifying.
func TestEachBinaryIsNamedInAColourOfItsOwn(t *testing.T) {
	t.Parallel()
	seen := map[string]string{}
	for _, name := range []string{"cappy-worker", "cappy", "cappy-corpus"} {
		got := theme.BinaryInk(name).Render("x")
		if !strings.Contains(got, "\x1b[") {
			t.Errorf("%s renders as %q, want a colour on it", name, got)
		}
		if other, taken := seen[got]; taken {
			t.Errorf("%s and %s both render as %q, want a colour each", other, name, got)
		}
		seen[got] = name
	}
}

// TestABinaryNobodyChoseAnInkForIsNamedUnbranded is Brand's rule for the same
// reason: a third tool wearing cappy-worker's colour is two tools that look like
// one, so the honest fallback claims nothing. Adding a binary and choosing its
// ink is one review.
func TestABinaryNobodyChoseAnInkForIsNamedUnbranded(t *testing.T) {
	t.Parallel()
	if got := theme.BinaryInk("stranger").Render("stranger"); got != "stranger" {
		t.Errorf("an unbranded binary rendered as %q, want the bare name", got)
	}
}

// TestTheBrandIsStrippedWhereNobodyIsWatching: the name is what a person reads
// and what a script greps, and neither may depend on the colour surviving. The
// writer is the one place that decision is made — see NewWriter — so this is
// the fallback NO_COLOR and a pipe both take.
func TestTheBrandIsStrippedWhereNobodyIsWatching(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	out := theme.NewWriter(&buf)

	if _, err := out.Write([]byte(theme.BinaryInk("cappy-worker").Render("cappy-worker") + ": boom\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := buf.String(); got != "cappy-worker: boom\n" {
		t.Errorf("a buffer received %q, want the bare name", got)
	}
}

// A page draws the brand itself as text, a tint and the ink on its fill, kept
// at the brand's chroma: cappy's are within a few steps of the corpus design's
// #1A6FB0 and #E6F3FD, derived and not copied, and a binary nobody branded
// has none.
func TestBrandInksKeepTheBrandsHue(t *testing.T) {
	t.Parallel()
	hex := func(c interface{ RGBA() (r, g, b, a uint32) }) string {
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("#%02X%02X%02X", r>>8, g>>8, b>>8)
	}
	light, ok := theme.BrandInksIn("cappy", theme.Light)
	if !ok {
		t.Fatal("cappy has no brand inks")
	}
	for name, got := range map[string][2]string{
		"text": {hex(light.Text), "#156FB1"},
		"tint": {hex(light.Tint), "#E7F2FE"},
	} {
		if got[0] != got[1] {
			t.Errorf("cappy's light %s is %s, want %s", name, got[0], got[1])
		}
	}
	dark, _ := theme.BrandInksIn("cappy", theme.Dark)
	if hex(dark.Text) == hex(light.Text) || hex(dark.Tint) == hex(light.Tint) || hex(dark.On) != hex(light.On) {
		t.Errorf("cappy's dark inks %v, light %v: want text and tint per ground, one ink on the fill", dark, light)
	}
	if _, ok := theme.BrandInksIn("stranger", theme.Light); ok {
		t.Error("an unbranded binary has brand inks")
	}
}

// markFingerprint is every colour a MarkColours holds, as sorted hex, so a
// change to any one of them, or to which glyph wears it, changes the string.
func markFingerprint(m theme.MarkColours) string {
	hex := func(c interface{ RGBA() (r, g, b, a uint32) }) string {
		if c == nil {
			return "-"
		}
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("%02X%02X%02X", r>>8, g>>8, b>>8)
	}
	var parts []string
	for r, c := range m.Palette {
		parts = append(parts, "p"+string(r)+hex(c))
	}
	for r, c := range m.Compact {
		parts = append(parts, "c"+string(r)+hex(c))
	}
	for b, c := range m.Tones {
		parts = append(parts, "t"+string(b)+hex(c))
	}
	slices.Sort(parts)
	for i, c := range m.Ramp {
		parts = append(parts, fmt.Sprintf("r%d%s", i, hex(c)))
	}
	for i, c := range m.Trail {
		parts = append(parts, fmt.Sprintf("l%d%s", i, hex(c)))
	}
	parts = append(parts, "d"+hex(m.Default), "a"+hex(m.Accent))
	return strings.Join(parts, " ")
}

// cappy's mark is drawn in exactly the colours it was drawn in, on both
// grounds: a sprite is an identity, and a colour that drifts is a different
// sprite. It is the one mark: the worker has none of its own.
func TestEachBinarysMarkKeepsItsColours(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		v    theme.Variant
		want string
	}{
		{"cappy", theme.Dark, "thF0EEE1 tk29332E tmE4E6E3 ts2998ED d2998ED a-"},
		{"cappy", theme.Light, "thF0EEE1 tk29332E tm8B8D8A ts2998ED d2998ED a-"},
		{"cappy-worker", theme.Dark, "d- a-"},
		{"stranger", theme.Dark, "d- a-"},
	} {
		if got := markFingerprint(theme.MarkColoursIn(tc.name, tc.v)); got != tc.want {
			t.Errorf("%s on %v draws\n%s\nwant\n%s", tc.name, tc.v, got, tc.want)
		}
	}
}

// Each call builds its own maps and slices: a caller that recolours one glyph
// recolours nobody else's mark.
func TestMarkColoursCallsShareNoMaps(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"cappy-corpus", "cappy", "cappy-worker"} {
		want := markFingerprint(theme.MarkColoursIn(name, theme.Dark))
		m := theme.MarkColoursIn(name, theme.Dark)
		for r := range m.Palette {
			m.Palette[r] = nil
		}
		for r := range m.Compact {
			m.Compact[r] = nil
		}
		for b := range m.Tones {
			m.Tones[b] = nil
		}
		for i := range m.Ramp {
			m.Ramp[i] = nil
		}
		for i := range m.Trail {
			m.Trail[i] = nil
		}
		if got := markFingerprint(theme.MarkColoursIn(name, theme.Dark)); got != want {
			t.Errorf("editing one call's %s colours changed the next call's", name)
		}
	}
}
