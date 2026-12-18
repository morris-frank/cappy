package theme_test

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// narrowWidths are the three the repository lays out against: 50 is the pane
// somebody has split twice and the floor cappy is asked to be acceptable at, 60
// is the one it must be readable at, and 80 is the width a terminal opens at.
var narrowWidths = []int{50, 60, 80}

func TestABufferHasNoWidthAndAPipedLineIsLeftWhole(t *testing.T) {
	// The load-bearing case. A pipe, a file and a test's buffer have no
	// columns, so folding into one would put a line break in the middle of a
	// path somebody is about to grep for.
	t.Setenv("COLUMNS", "")

	var buf bytes.Buffer
	if got := theme.Width(&buf); got != 0 {
		t.Fatalf("expected a buffer to report no width, got %d", got)
	}

	long := strings.Repeat("path/to/something ", 20)
	if got := theme.Fold(long, theme.Width(&buf)); got != long {
		t.Errorf("expected the line to survive whole, got %q", got)
	}
	if got := theme.Truncate(long, theme.Width(&buf)); got != long {
		t.Errorf("expected the line to survive whole, got %q", got)
	}
}

func TestColumnsIsWhatLaysOutADestinationNothingCanBeMeasuredFrom(t *testing.T) {
	var buf bytes.Buffer
	for _, width := range narrowWidths {
		t.Setenv("COLUMNS", strconv.Itoa(width))
		if got := theme.Width(&buf); got != width {
			t.Errorf("COLUMNS=%d: expected width %d, got %d", width, width, got)
		}
	}

	// A width nothing could lay out into is not honoured: below MinWidth,
	// folding produces a column of rubble rather than prose.
	t.Setenv("COLUMNS", "3")
	if got := theme.Width(&buf); got != theme.MinWidth {
		t.Errorf("expected a width below the floor to be raised to it, got %d", got)
	}

	t.Setenv("COLUMNS", "not a number")
	if got := theme.Width(&buf); got != 0 {
		t.Errorf("expected an unreadable COLUMNS to be ignored, got %d", got)
	}
}

func TestFoldKeepsEveryLineInsideTheWidthInCellsAndNotBytes(t *testing.T) {
	t.Parallel()
	// Wide glyphs and styling are where a byte count goes wrong in both
	// directions: a three-byte glyph is one column and may be two, and an
	// escape sequence is several bytes and no columns at all.
	lines := []string{
		strings.Repeat("the quick brown fox ", 8),
		"  ▄▄█▄█▄ 日本語のテキストがここにあります、そしてそれは長いです",
		theme.Default(theme.Appearance{}).Failure.Render(strings.Repeat("styled words that run on ", 5)),
		"  quota            Show what a launch would be paid for: subscriptions and the priced endpoint board",
	}

	for _, width := range narrowWidths {
		for _, line := range lines {
			for _, folded := range strings.Split(theme.Fold(line, width), "\n") {
				if got := ansi.StringWidth(folded); got > width {
					t.Errorf("width %d: line is %d cells wide: %q", width, got, folded)
				}
			}
		}
	}
}

func TestAFoldedHelpLineHangsUnderItsSummaryAndNotUnderItsVerb(t *testing.T) {
	t.Parallel()
	// A summary folded back to the verb column reads as the next command in
	// the list, which is the one way a help screen can be actively misleading.
	const line = "  quota            Show what a launch would be paid for: subscriptions and the priced endpoint board"

	folded := strings.Split(theme.Fold(line, 60), "\n")
	if len(folded) < 2 {
		t.Fatalf("expected the line to fold, got %q", folded)
	}
	if !strings.HasPrefix(folded[0], "  quota            Show") {
		t.Errorf("expected the label column to survive the fold, got %q", folded[0])
	}
	for _, continuation := range folded[1:] {
		if !strings.HasPrefix(continuation, strings.Repeat(" ", 19)) {
			t.Errorf("expected the continuation to hang under the summary, got %q", continuation)
		}
	}
}

func TestTruncateCutsOnCellsAndKeepsTheStyling(t *testing.T) {
	t.Parallel()
	styled := theme.Default(theme.Appearance{}).Failure.Render("a sentence that is going to be cut short")

	for _, width := range narrowWidths {
		got := theme.Truncate(styled, width)
		if cells := ansi.StringWidth(got); cells > width {
			t.Errorf("width %d: truncated to %d cells: %q", width, cells, got)
		}
		if !strings.Contains(got, "\x1b[") {
			t.Errorf("width %d: expected the styling to survive the cut, got %q", width, got)
		}
	}

	if got := theme.Truncate("日本語のテキスト", 5); ansi.StringWidth(got) > 5 {
		t.Errorf("expected wide glyphs to be counted as two cells, got %q", got)
	}
}

func TestTheWriterFoldsWhatIsWrittenThroughItAndThePlainOneDoesNot(t *testing.T) {
	// The folding is at the writer rather than at each call site, so a command
	// written tomorrow inherits it without remembering to.
	const line = "cappy-worker: a failure whose message is longer than a narrow terminal is wide, and then some more\n"

	for _, width := range narrowWidths {
		t.Setenv("COLUMNS", strconv.Itoa(width))

		var folded bytes.Buffer
		if _, err := theme.NewWriter(&folded).Write([]byte(line)); err != nil {
			t.Fatalf("write: %v", err)
		}
		for _, got := range strings.Split(strings.TrimRight(folded.String(), "\n"), "\n") {
			if cells := ansi.StringWidth(got); cells > width {
				t.Errorf("width %d: line is %d cells wide: %q", width, cells, got)
			}
		}

		var plain bytes.Buffer
		if _, err := theme.NewPlainWriter(&plain).Write([]byte(line)); err != nil {
			t.Fatalf("write: %v", err)
		}
		if plain.String() != line {
			t.Errorf("width %d: expected the plain writer to leave the line alone, got %q", width, plain.String())
		}
	}
}

func TestAWriteThatEndsMidLineIsNotHeldBack(t *testing.T) {
	// Folding a line is a presentation improvement; losing one is a defect, so
	// a fragment with no newline goes out as it is rather than waiting for a
	// newline that may never come.
	t.Setenv("COLUMNS", "50")

	var buf bytes.Buffer
	const fragment = "answer the prompt: "
	if _, err := theme.NewWriter(&buf).Write([]byte(fragment)); err != nil {
		t.Fatalf("write: %v", err)
	}
	if buf.String() != fragment {
		t.Errorf("expected the fragment to be written straight through, got %q", buf.String())
	}
}

// TestAPipeIsNotATerminalHoweverWideCOLUMNSSaysItIs separates the two
// questions Width answers at once. COLUMNS says how wide to lay out to and
// says nothing about what is on the other end, so a caller deciding whether to
// write a control sequence asks IsTerminal and never Width.
func TestAPipeIsNotATerminalHoweverWideCOLUMNSSaysItIs(t *testing.T) {
	t.Setenv("COLUMNS", "80")

	read, write, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		_ = read.Close()
		_ = write.Close()
	})

	if theme.IsTerminal(write) {
		t.Error("a pipe is not a terminal")
	}
	if theme.IsTerminal(&bytes.Buffer{}) {
		t.Error("a test's buffer is not a terminal")
	}
	if got := theme.Width(write); got != 80 {
		t.Errorf("Width = %d, want COLUMNS to still decide the layout", got)
	}
}

func TestPadFillsCellsAndNotRunes(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"main", "修正", " running", theme.Default(theme.Appearance{}).Failure.Render("styled")} {
		if got := theme.Cells(theme.Pad(s, 12)); got != 12 {
			t.Errorf("%q padded to 12 is %d cells", s, got)
		}
	}
	if got := theme.Pad("longer than four", 4); got != "longer than four" {
		t.Errorf("a wider string was not returned whole: %q", got)
	}
}

func TestANegativeWidthLeavesNothingAndZeroLeavesItAlone(t *testing.T) {
	t.Parallel()
	if got := theme.Truncate("words", -1); got != "" {
		t.Errorf("a column with no room kept %q", got)
	}
	if got := theme.Truncate("words", 0); got != "words" {
		t.Errorf("no width cut the words to %q", got)
	}
}

func TestJustifyPutsRightAtTheEdgeAndGivesWayAsAsked(t *testing.T) {
	t.Parallel()
	for _, width := range narrowWidths {
		for _, give := range []theme.Give{theme.DropRight, theme.CutLeft, theme.CutRight} {
			if got := theme.Justify("修正 left", "right", width, give); theme.Cells(got) != width || !strings.HasSuffix(got, "right") {
				t.Errorf("width %d, give %d: %q", width, give, got)
			}
			long := strings.Repeat("left ", 20)
			if got := theme.Justify(long, "right side", width, give); theme.Cells(got) > width {
				t.Errorf("width %d, give %d: %d cells: %q", width, give, theme.Cells(got), got)
			}
		}
		long := strings.Repeat("left ", 20)
		if got := theme.Justify(long, "right side", width, theme.DropRight); strings.Contains(got, "right") {
			t.Errorf("DropRight kept the right: %q", got)
		}
		if got := theme.Justify(long, "right side", width, theme.CutLeft); !strings.HasSuffix(got, " right side") {
			t.Errorf("CutLeft lost the right: %q", got)
		}
		if got := theme.Justify(long[:width-12], strings.Repeat("r", 40), width, theme.CutRight); !strings.HasPrefix(got, long[:width-12]) || !strings.HasSuffix(got, "…") {
			t.Errorf("CutRight did not cut the right first: %q", got)
		}
		if got := theme.Justify(long[:width-4], "right side", width, theme.CutRight); strings.Contains(got, "r…") {
			t.Errorf("CutRight kept a stub: %q", got)
		}
	}
}
