package theme_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// The showcase's sample data under --only sparkline,charts, all illustrative.
var (
	sparkVals = []float64{3.1, 3.4, 3.2, 4.0, 4.6, 4.1, 4.4, 5.3, 5.0, 5.6, 4.9, 5.2, 5.9, 6.3, 6.1, 6.8}
)

// plotSamples is every plot drawn once at width w.
func plotSamples(c theme.Components, w int) [][2]string {
	return [][2]string{
		{"braillespark", c.BrailleSpark(sparkVals, theme.Subject).View},
		{"histogram", strings.Join(c.Histogram(sparkVals, theme.Subject, 4.5, w/len(sparkVals), 6), "\n")},
	}
}

var plotWidths = []int{50, 60, 80}

// TestEveryPlotLineFitsTheTerminalItIsReadingOn is the 50/60/80 rule.
func TestEveryPlotLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	for _, w := range plotWidths {
		for _, v := range variants {
			_, c := theme.ForAt("cappy-worker", theme.Appearance{Variant: v}, colorprofile.TrueColor)
			for _, s := range plotSamples(c, w) {
				for _, line := range strings.Split(s[1], "\n") {
					if got := lipgloss.Width(line); got > w {
						t.Errorf("%s/%s at %d: %d cells: %q", variantName(v), s[0], w, got, ansi.Strip(line))
					}
				}
			}
		}
	}
}

// TestNoColorAndAPipeGetNoANSIFromAnyPlot writes every plot through NewWriter
// into a buffer, which is a pipe, with and without NO_COLOR.
func TestNoColorAndAPipeGetNoANSIFromAnyPlot(t *testing.T) {
	for _, noColor := range []string{"", "1"} {
		t.Setenv("NO_COLOR", noColor)
		_, c := theme.ForAt("cappy-corpus", theme.Appearance{}, colorprofile.TrueColor)
		for _, s := range plotSamples(c, 60) {
			var buf bytes.Buffer
			if _, err := theme.NewWriter(&buf).Write([]byte(s[1])); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(buf.String(), "\x1b") {
				t.Errorf("NO_COLOR=%q %s reached a pipe styled: %q", noColor, s[0], buf.String())
			}
		}
	}
}

// TestAPlotsSubjectIsTheBinarysOwnInk: the subject is drawn in the scheme's
// stroke where the mark is a thin dot and its accent where it fills a cell,
// so two binaries draw one plot in two colours, and a peer in neither.
func TestAPlotsSubjectIsTheBinarysOwnInk(t *testing.T) {
	t.Parallel()
	sgr := func(c interface{ RGBA() (r, g, b, a uint32) }) string {
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)
	}
	seen := map[string]bool{}
	for _, binary := range []string{"cappy-worker", "cappy-corpus"} {
		s, c := theme.ForAt(binary, theme.Appearance{Variant: theme.Dark}, colorprofile.TrueColor)
		spark := c.BrailleSpark(sparkVals, theme.Subject).View
		if !strings.Contains(spark, sgr(s.Roles.Stroke)) {
			t.Errorf("%s: the sparkline is not in the stroke: %q", binary, spark)
		}
		if peer := c.BrailleSpark(sparkVals, theme.Peer1).View; !strings.Contains(peer, sgr(s.Peers[0])) {
			t.Errorf("%s: a peer's sparkline is not in the first peer: %q", binary, peer)
		}
		cols := strings.Join(c.Histogram(sparkVals, theme.Subject, 0, 1, 6), "\n")
		if !strings.Contains(cols, sgr(s.Roles.Accent)) {
			t.Errorf("%s: the histogram's subject is not in the accent", binary)
		}
		seen[sgr(s.Roles.Stroke)] = true
	}
	if len(seen) != 2 {
		t.Errorf("two binaries draw their subject in one ink")
	}
}

// TestABrailleSparkIsTwoValuesACell: each cell holds a pair, bottom-anchored,
// so the least value is one dot and the greatest the full column of four.
func TestABrailleSparkIsTwoValuesACell(t *testing.T) {
	t.Parallel()
	_, c := theme.ForAt("cappy-worker", theme.Appearance{}, colorprofile.NoTTY)
	if got := ansi.Strip(c.BrailleSpark([]float64{0, 3, 1, 2}, theme.Subject).View); got != "⣸⣴" {
		t.Errorf("got %q, want ⣸⣴", got)
	}
	if got := c.BrailleSpark(sparkVals, theme.Subject); got.Width != len(sparkVals)/2 {
		t.Errorf("width %d, want %d", got.Width, len(sparkVals)/2)
	}
}
