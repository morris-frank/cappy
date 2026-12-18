package theme_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// The showcase's sparkline data: a subject and its control.
var (
	sparkSubject = []float64{3.1, 3.4, 3.2, 4.0, 4.6, 4.1, 4.4, 5.3, 5.0, 5.6, 4.9, 5.2, 5.9, 6.3, 6.1, 6.8}
	sparkControl = []float64{4.0, 4.1, 3.8, 4.2, 4.3, 4.0, 4.4, 4.1, 4.5, 4.3, 4.2, 4.6, 4.4, 4.5, 4.7, 4.6}
)

// layoutSamples is every structure, feedback and data component drawn at
// width w, in the showcase's --only separator,structure,progress,sparkline,
// charts,prompts sample data. A sample is its lines.
func layoutSamples(c theme.Components, w int) []controlLines {
	var out []controlLines
	add := func(name string, lines ...string) { out = append(out, controlLines{name, lines}) }

	add("separator/divider/focused", c.Divider(true).View)
	add("separator/divider/unfocused", c.Divider(false).View)

	add("structure/header", c.SectionHeader("PLAN", "", "", w))
	add("structure/header/note", c.SectionHeader("Wave history", "last 7 days", "", w))
	add("structure/header/tag", c.SectionHeader("Sessions", "running now 3", "reads only", w))
	for _, k := range []theme.EmptyKind{theme.EmptyNothing, theme.EmptyReading, theme.EmptyUnreadable, theme.EmptyNotWired} {
		text := map[theme.EmptyKind]string{
			theme.EmptyNothing: "No scheduled tasks. s schedules one.", theme.EmptyReading: "Reading GitHub…",
			theme.EmptyUnreadable: "Couldn't read the run log", theme.EmptyNotWired: "Not wired on this machine",
		}[k]
		add("structure/empty/"+k.String(), c.EmptyState(k, text).View)
	}
	add("structure/overflow", c.Overflow(14, "on the repos tab").View)
	add("structure/detail", c.DetailRows([]theme.Detail{
		{Label: "repo", Value: "morris-frank/cappy"},
		{Label: "branch", Value: "feat/board-chips"},
		{Label: "state", Value: c.StatusDot("2 ahead · clean", theme.StatusPositive).View},
		{Label: "go to", Value: c.Link("https://github.com/morris-frank/cappy/pull/412", "PR #412").View},
	}, w)...)
	add("structure/link", c.Link("https://github.com/morris-frank/cappy", "morris-frank/cappy").View)
	add("structure/link/none", c.Link("", "morris-frank/cappy").View)

	bar := min(w, 48)
	for _, f := range []float64{0, 0.64, 1} {
		add(fmt.Sprintf("progress/line/%.0f", f*100), c.LineProgress(f, bar).View)
	}

	add("data/meter/full", c.Meter(1, true).View)
	add("data/meter/part", c.Meter(0.43, true).View)
	add("data/meter/spent", c.Meter(0, true).View)
	add("data/meter/unread", c.Meter(0, false).View)
	add("data/sparkline/subject", c.Sparkline(sparkSubject, theme.Subject, 0, 0).View)
	add("data/sparkline/control", c.Sparkline(sparkControl, theme.Peer1, 3, 7).View)

	at := time.Date(2026, 9, 25, 12, 4, 31, 0, time.UTC)
	add("cli/result", c.Result("cappy-worker", "saved task", "“Rerun QC summary”"))
	add("cli/note", c.Note("cappy-worker", "correction declined (offline); routing the raw words"))
	add("cli/failure", c.Failure("cappy-worker", "quota: endpoint unreachable (exit 4)"))
	add("cli/log", c.LogLine(at, slog.LevelWarn, "poll slow", slog.String("source", "github"), slog.String("took", "4.2s")))
	return out
}

type controlLines struct {
	name  string
	lines []string
}

// TestEveryLayoutComponentFitsAt50And60And80: drawn for a width, no line
// runs past it, with and without the Nerd Font; a rule spans it exactly. A
// CLI line takes no width, and is measured as NewWriter folds it.
func TestEveryLayoutComponentFitsAt50And60And80(t *testing.T) {
	t.Parallel()
	for _, g := range []theme.Glyphs{theme.NerdFont(), theme.PlainWords()} {
		for _, v := range variants {
			c := controlsAt(v, colorprofile.TrueColor).WithGlyphs(g)
			for _, w := range []int{50, 60, 80} {
				for _, s := range layoutSamples(c, w) {
					for i, line := range s.lines {
						if strings.HasPrefix(s.name, "cli/") {
							// A CLI line is prose, and NewWriter folds prose.
							line = theme.Fold(line, w)
						}
						if strings.Contains(line, "\n") && !strings.HasPrefix(s.name, "cli/") {
							t.Errorf("%s at %d: line %d holds a newline", s.name, w, i)
						}
						if got := widest(line); got > w {
							t.Errorf("%s/%s at %d: line %d is %d cells: %q", variantName(v), s.name, w, i, got, ansi.Strip(line))
						}
						if strings.HasPrefix(s.name, "separator/") && !strings.Contains(s.name, "inline") &&
							!strings.Contains(s.name, "divider") && theme.Cells(line) != w {
							t.Errorf("%s at %d spans %d cells", s.name, w, theme.Cells(line))
						}
					}
				}
			}
		}
	}
}

// TestALayoutStateReadsWithColourStripped: the divider's focus and an empty
// state's kind are each a different glyph, not a different ink.
func TestALayoutStateReadsWithColourStripped(t *testing.T) {
	t.Parallel()
	for _, g := range []theme.Glyphs{theme.NerdFont(), theme.PlainWords()} {
		c := controlsAt(theme.Light, colorprofile.TrueColor).WithGlyphs(g)
		if ansi.Strip(c.Divider(true).View) == ansi.Strip(c.Divider(false).View) {
			t.Error("a focused divider draws what an unfocused one does")
		}
		marks := map[string]theme.EmptyKind{}
		for _, k := range []theme.EmptyKind{theme.EmptyNothing, theme.EmptyReading, theme.EmptyUnreadable, theme.EmptyNotWired} {
			mark, _, _ := strings.Cut(ansi.Strip(c.EmptyState(k, "x").View), " ")
			if other, ok := marks[mark]; ok {
				t.Errorf("%s and %s share the mark %q", k, other, mark)
			}
			marks[mark] = k
		}
	}
}

// TestNoReadingIsNotAnEmptyMeter: the plain meter and the styled one draw the
// same cells, and an unread share never draws what a spent one does.
func TestNoReadingIsNotAnEmptyMeter(t *testing.T) {
	t.Parallel()
	c := controlsAt(theme.Dark, colorprofile.TrueColor)
	for _, f := range []float64{-1, 0, 0.43, 1, 2} {
		for _, read := range []bool{true, false} {
			if got, want := ansi.Strip(c.Meter(f, read).View), theme.MeterText(f, read); got != want {
				t.Errorf("Meter(%v, %v) draws %q where MeterText draws %q", f, read, got, want)
			}
			if n := theme.Cells(theme.MeterText(f, read)); n != theme.MeterCells {
				t.Errorf("MeterText(%v, %v) is %d cells", f, read, n)
			}
		}
	}
	if theme.MeterText(0, true) == theme.MeterText(0, false) {
		t.Error("nothing left and nothing read draw the same")
	}
}

// TestLimeIsTheSubjectOnly: the subject's column is the accent and no peer's
// or the context's is.
func TestLimeIsTheSubjectOnly(t *testing.T) {
	t.Parallel()
	c := controlsAt(theme.Dark, colorprofile.TrueColor)
	accent := c.Meter(1, true).View // the accent over every cell
	lime := accent[:strings.Index(accent, "m")+1]
	for _, s := range []theme.Series{theme.Peer1, theme.Peer2, theme.Peer3, theme.Context} {
		row := c.Histogram([]float64{1}, s, 0, 1, 1)[0]
		if strings.Contains(row, lime) {
			t.Errorf("series %d draws in the subject's Lime: %q", s, row)
		}
	}
	if row := c.Histogram([]float64{1}, theme.Subject, 0, 1, 1)[0]; !strings.Contains(row, lime) {
		t.Errorf("the subject is not drawn in Lime: %q", row)
	}
}

// TestAHyperlinkIsTextWhereItPointsNowhere, and its sequence wraps the text.
func TestAHyperlinkIsTextWhereItPointsNowhere(t *testing.T) {
	t.Parallel()
	if got := theme.Hyperlink("", "mario"); got != "mario" {
		t.Errorf("an empty target linked: %q", got)
	}
	if got := theme.Hyperlink("https://x", "mario"); got != "\x1b]8;;https://x\x1b\\mario\x1b]8;;\x1b\\" {
		t.Errorf("a link reads %q", got)
	}
}

// TestNoColorAndAPipeGetNoANSIFromAnyLayoutComponent writes every line
// through NewWriter into a buffer, which is a pipe, with and without NO_COLOR.
func TestNoColorAndAPipeGetNoANSIFromAnyLayoutComponent(t *testing.T) {
	for _, noColor := range []string{"", "1"} {
		t.Setenv("NO_COLOR", noColor)
		for _, v := range variants {
			for _, s := range layoutSamples(controlsAt(v, colorprofile.TrueColor), 60) {
				var buf bytes.Buffer
				if _, err := theme.NewWriter(&buf).Write([]byte(strings.Join(s.lines, "\n"))); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(buf.String(), "\x1b") {
					t.Errorf("NO_COLOR=%q %s/%s reached a pipe styled: %q", noColor, variantName(v), s.name, buf.String())
				}
			}
		}
	}
}

func widest(s string) int {
	n := 0
	for _, l := range strings.Split(s, "\n") {
		n = max(n, theme.Cells(l))
	}
	return n
}
