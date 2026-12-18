package theme_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// sampleTabs is the showcase's TABS.
var sampleTabs = []theme.Tab{
	{Label: "Overview"},
	{Label: "Samples", Count: 128},
	{Label: "Sites", Count: 12},
	{Label: "Evidence", Count: 3},
	{Label: "Reports"},
}

// tabBinaries are the brands a tab strip is pinned in: each binary's own, and
// the Lime nobody chose one over.
var tabBinaries = []string{"cappy-worker", "cappy-corpus", "mario"}

// tabSamples is the tab strip drawn at width w, active where the showcase's
// s_tabs() has it.
func tabSamples(c theme.Components, w int) []controlLines {
	return []controlLines{
		{"underline", c.TabsUnderline(sampleTabs, 1, w)},
	}
}

func tabsFor(binary string, v theme.Variant, depth colorprofile.Profile, g theme.Glyphs) theme.Components {
	_, c := theme.ForAt(binary, theme.Appearance{Variant: v, Source: theme.Terminal}, depth)
	return c.WithGlyphs(g)
}

// TestTheTabStripFitsAndKeepsTheActiveTab: at 50, 60 and 80 columns, with
// and without the Nerd Font, no line runs past the width, the strip's lines are
// one width, and the active tab is always drawn — a strip too wide drops whole
// tabs from its ends, never the active one.
func TestTheTabStripFitsAndKeepsTheActiveTab(t *testing.T) {
	t.Parallel()
	for _, g := range []theme.Glyphs{theme.NerdFont(), theme.PlainWords()} {
		for _, v := range variants {
			c := tabsFor("cappy-worker", v, colorprofile.TrueColor, g)
			for _, w := range []int{30, 50, 60, 80} {
				for active := range sampleTabs {
					for _, s := range []controlLines{{"underline", c.TabsUnderline(sampleTabs, active, w)}} {
						for i, line := range s.lines {
							if got := theme.Cells(line); got > w || got != theme.Cells(s.lines[0]) {
								t.Errorf("%s at %d, line %d: %d cells against the first line's %d", s.name, w, i, got, theme.Cells(s.lines[0]))
							}
						}
						if !strings.Contains(ansi.Strip(strings.Join(s.lines, "\n")), sampleTabs[active].Label) {
							t.Errorf("%s at %d dropped the active tab %q", s.name, w, sampleTabs[active].Label)
						}
					}
				}
			}
		}
	}
}

// TestTheActiveTabReadsWithColourStripped: the underline's heavy rule marks
// the active tab in a glyph, not an ink.
func TestTheActiveTabReadsWithColourStripped(t *testing.T) {
	t.Parallel()
	c := tabsFor("cappy-corpus", theme.Light, colorprofile.NoTTY, theme.PlainWords())
	under := c.TabsUnderline(sampleTabs, 1, 80)
	if rule := ansi.Strip(under[1]); strings.Count(rule, "━") != theme.Cells(" Samples (128) ") {
		t.Errorf("the underline does not mark exactly the active tab: %q", rule)
	}
}

// TestNoColorAndAPipeGetNoANSIFromTheTabStrip writes the tab strip, in each
// binary's brand, through NewWriter into a buffer, which is a pipe, with and
// without NO_COLOR.
func TestNoColorAndAPipeGetNoANSIFromTheTabStrip(t *testing.T) {
	for _, noColor := range []string{"", "1"} {
		t.Setenv("NO_COLOR", noColor)
		for _, binary := range tabBinaries {
			for _, v := range variants {
				for _, s := range tabSamples(tabsFor(binary, v, colorprofile.TrueColor, theme.NerdFont()), 60) {
					var buf bytes.Buffer
					if _, err := theme.NewWriter(&buf).Write([]byte(strings.Join(s.lines, "\n"))); err != nil {
						t.Fatal(err)
					}
					if strings.Contains(buf.String(), "\x1b") {
						t.Errorf("NO_COLOR=%q %s/%s/%s reached a pipe styled: %q", noColor, binary, variantName(v), s.name, buf.String())
					}
				}
			}
		}
	}
}
