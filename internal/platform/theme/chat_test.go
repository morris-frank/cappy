package theme_test

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// chatSamples is every chat component drawn at width w, in the showcase's
// --only bubbles,markers sample data at its print-mode tick.
func chatSamples(c theme.Components, w int) []controlLines {
	var out []controlLines
	add := func(name string, lines ...string) { out = append(out, controlLines{name, lines}) }

	add("bubble/user", c.Bubble(theme.Message{
		From: theme.FromUser, Name: "You", At: "12:05",
		Text: "Is the yield effect at site B real, or noise?",
	}, w)...)
	add("bubble/assistant", c.Bubble(theme.Message{
		From: theme.FromAssistant, Name: "mario", At: "12:05",
		Text: "Within noise at this depth: +3.1% ±4.0 (90% CI). The direction matches site A, but six plots cannot separate it from plot-to-plot variance.",
	}, w)...)
	add("bubble/markdown", c.Bubble(theme.Message{
		From: theme.FromAssistant, Name: "assistant", At: "today 12:05", Markdown: true,
		Text: "## Site B\n\nWithin **noise** at this depth; see `trial-07.csv`.\n\n- six plots\n- one season",
	}, w)...)
	add("shimmer/short", c.Shimmer("Thinking", 5).View)
	add("shimmer/long", c.Shimmer("Reading 3 files", 10).View)
	add("tool/done", c.ToolStep(theme.ToolStep{Verb: "Read", Target: "samples/trial-07.csv", Result: "42 rows · 1.2s", State: theme.StepDone}, 0, w)...)
	add("tool/running", c.ToolStep(theme.ToolStep{Verb: "Query", Target: "benchmark · site-A", State: theme.StepRunning}, 5, w)...)
	add("tool/failed", c.ToolStep(theme.ToolStep{Verb: "Fetch", Target: "satellite/ndvi", Result: "timeout after 30s", State: theme.StepFailed}, 0, w)...)
	add("tool/called", c.ToolStep(theme.ToolStep{Verb: "Bash", Target: "mise run check", State: theme.StepCalled}, 0, w)...)
	return out
}

// TestAChatLineCarriesNoColourUnderNoColor: NO_COLOR on a terminal is the
// Ascii depth, where a chat line may keep its weight but no ink, and on a pipe
// it is the text alone.
func TestAChatLineCarriesNoColourUnderNoColor(t *testing.T) {
	for _, v := range variants {
		for _, s := range chatSamples(controlsAt(v, colorprofile.Ascii), 60) {
			for i, line := range s.lines {
				var buf bytes.Buffer
				if _, err := (&colorprofile.Writer{Forward: &buf, Profile: colorprofile.Ascii}).WriteString(line); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(buf.String(), "38;") || strings.Contains(buf.String(), "48;") {
					t.Errorf("%s/%s#%d carries a colour under NO_COLOR: %q", variantName(v), s.name, i, buf.String())
				}
			}
		}
	}
	t.Setenv("NO_COLOR", "1")
	for _, v := range variants {
		for _, s := range chatSamples(controlsAt(v, colorprofile.TrueColor), 60) {
			var buf bytes.Buffer
			if _, err := theme.NewWriter(&buf).Write([]byte(strings.Join(s.lines, "\n"))); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(buf.String(), "\x1b") {
				t.Errorf("NO_COLOR %s/%s reached a pipe styled: %q", variantName(v), s.name, buf.String())
			}
		}
	}
}

// TestEveryChatLineFitsTheWidthItIsHanded: no line is wider than the
// columns the component was given, with and without the Nerd Font.
func TestEveryChatLineFitsTheWidthItIsHanded(t *testing.T) {
	t.Parallel()
	for _, v := range variants {
		for _, w := range []int{50, 60, 80} {
			for _, s := range chatSamples(controlsAt(v, colorprofile.TrueColor).WithGlyphs(theme.PlainWords()), w) {
				for i, line := range s.lines {
					if got := theme.Cells(line); got > w {
						t.Errorf("--no-glyphs %s/%s#%d at %d: %d cells", variantName(v), s.name, i, w, got)
					}
				}
			}
			for _, s := range chatSamples(controlsAt(v, colorprofile.TrueColor), w) {
				for i, line := range s.lines {
					if got := theme.Cells(line); got > w {
						t.Errorf("%s/%s#%d at %d: %d cells", variantName(v), s.name, i, w, got)
					}
				}
			}
		}
	}
}

// TestAChatStateReadsWithColourStripped: whose message it is and a failed
// step are shapes and words, not colour alone.
func TestAChatStateReadsWithColourStripped(t *testing.T) {
	t.Parallel()
	for _, g := range []theme.Glyphs{theme.NerdFont(), theme.PlainWords()} {
		c := controlsAt(theme.Light, colorprofile.TrueColor).WithGlyphs(g)
		plain := func(lines ...string) string { return ansi.Strip(strings.Join(lines, "\n")) }

		user := c.Bubble(theme.Message{From: theme.FromUser, Name: "You", Text: "hi"}, 60)
		mine := c.Bubble(theme.Message{From: theme.FromAssistant, Name: "mario", Text: "hi"}, 60)
		if !strings.HasPrefix(ansi.Strip(user[1]), " ") || strings.HasPrefix(ansi.Strip(mine[1]), " ") {
			t.Errorf("the user's bubble is not on the right and cappy's on the left:\n%s\n%s", plain(user...), plain(mine...))
		}
		done := plain(c.ToolStep(theme.ToolStep{Verb: "Read", State: theme.StepDone}, 0, 60)...)
		failed := plain(c.ToolStep(theme.ToolStep{Verb: "Read", State: theme.StepFailed}, 0, 60)...)
		if done == failed {
			t.Errorf("a failed step draws what a done one does: %q", done)
		}
	}
}

// TestACalledStepSharesNoInkWithADoneOrAFailedOne: a transcript records the
// call and not its outcome, so its mark claims neither in either theme.
func TestACalledStepSharesNoInkWithADoneOrAFailedOne(t *testing.T) {
	t.Parallel()
	sgr := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	ink := func(c theme.Components, s theme.StepState) string {
		line := c.ToolStep(theme.ToolStep{Verb: "Read", State: s}, 0, 60)[0]
		return strings.Join(sgr.FindAllString(line[:strings.Index(line, " ")], -1), "")
	}
	for _, v := range variants {
		c := controlsAt(v, colorprofile.TrueColor)
		called := ink(c, theme.StepCalled)
		if called == "" || called == ink(c, theme.StepDone) || called == ink(c, theme.StepFailed) {
			t.Errorf("%s: a called step's mark %q is not an ink of its own", variantName(v), called)
		}
	}
}

// TestTheShimmerMoves: a later tick draws a different frame.
func TestTheShimmerMoves(t *testing.T) {
	t.Parallel()
	c := controlsAt(theme.Dark, colorprofile.TrueColor)
	if c.Shimmer("Thinking", 2).View == c.Shimmer("Thinking", 3).View {
		t.Error("the shimmer does not travel from one tick to the next")
	}
}

// TestEachBinarysChatIsInItsOwnBrand: For hands each binary components whose
// user bubble is its own seed's, in both variants.
func TestEachBinarysChatIsInItsOwnBrand(t *testing.T) {
	t.Parallel()
	for _, v := range variants {
		a := theme.Appearance{Variant: v, Source: theme.Terminal}
		_, ros := theme.ForAt("cappy-worker", a, colorprofile.TrueColor)
		_, pol := theme.ForAt("cappy-corpus", a, colorprofile.TrueColor)
		m := theme.Message{From: theme.FromUser, Name: "You", Text: "hi"}
		if strings.Join(ros.Bubble(m, 60), "\n") == strings.Join(pol.Bubble(m, 60), "\n") {
			t.Errorf("%s: cappy-worker and cappy-corpus draw the same user bubble", variantName(v))
		}
	}
}

// A markdown bubble is drawn, not quoted: the syntax is gone, strong text is
// bold, a list keeps its bullets, and every reset glamour writes hands back to
// the bubble's ground so no styled word ends it early.
func TestAMarkdownBubbleDrawsTheMarkdownOnItsGround(t *testing.T) {
	t.Parallel()
	c := controlsAt(theme.Light, colorprofile.TrueColor)
	lines := c.Bubble(theme.Message{
		From: theme.FromAssistant, Name: "assistant", Markdown: true,
		Text: "# Done\n\nThe sweep **waits** on `clock.Fake` now.\n\n- one\n- two",
	}, 60)
	plain := ansi.Strip(strings.Join(lines, "\n"))
	for _, gone := range []string{"**", "`", "# Done", "- one"} {
		if strings.Contains(plain, gone) {
			t.Errorf("markdown syntax %q was drawn as text:\n%s", gone, plain)
		}
	}
	for _, kept := range []string{"Done", "waits", "clock.Fake", "• one", "• two"} {
		if !strings.Contains(plain, kept) {
			t.Errorf("%q is missing from the drawn markdown:\n%s", kept, plain)
		}
	}
	body := strings.Join(lines, "\n")
	if !strings.Contains(body, "\x1b[1m") && !regexp.MustCompile(`\x1b\[[0-9;]*;1[;m]`).MatchString(body) {
		t.Errorf("strong text is not bold: %q", body)
	}
	reset := regexp.MustCompile(`\x1b\[0?m`)
	for i, line := range lines[2 : len(lines)-1] {
		for _, at := range reset.FindAllStringIndex(line, -1) {
			if rest := line[at[1]:]; rest != "" && !strings.HasPrefix(rest, "\x1b[") {
				t.Errorf("line %d resets to the terminal's ground mid-bubble: %q", i+2, line)
			}
		}
	}
}
