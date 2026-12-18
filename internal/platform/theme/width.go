package theme

import (
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
)

// DefaultWidth is what cappy lays out to when the destination is a terminal
// that will not say how wide it is. Eighty is the width every terminal opens
// at and the one a person who has never resized anything is reading.
const DefaultWidth = 80

// MinWidth is the narrowest layout cappy will aim at. Below it the text is not
// made more readable by folding — a column or two of prose is a column of
// hyphenless rubble — so a pane that narrow gets lines it can scroll rather
// than lines it cannot read.
const MinWidth = 20

// Width reports the display columns w should be laid out to, or 0 when there
// is no width to lay out to at all.
//
// Zero is the answer for a pipe, a file and a test's buffer, and it is the
// load-bearing one: those destinations have no columns, and folding into them
// would put a line break in the middle of a path somebody is about to grep for.
// It is the same rule NewWriter already applies to colour — cappy adapts its
// presentation for a human watching and for nobody else.
//
// COLUMNS outranks the terminal. It is what a caller sets to say "lay out to
// this", which is how a narrow pane inside a multiplexer, and this package's
// own tests, ask for a width nothing can be measured from.
func Width(w io.Writer) int {
	if columns, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && columns > 0 {
		return max(columns, MinWidth)
	}

	file, ok := w.(*os.File)
	if !ok || !term.IsTerminal(file.Fd()) {
		return 0
	}

	// A terminal that cannot be measured is still a terminal somebody is
	// reading, so it gets the default rather than the unbounded lines a pipe
	// gets.
	columns, _, err := term.GetSize(file.Fd())
	if err != nil || columns <= 0 {
		return DefaultWidth
	}
	return max(columns, MinWidth)
}

// IsTerminal reports whether w is a terminal somebody is reading, which is the
// one question Width asks before it answers zero and the one a caller asks
// before it writes a control sequence rather than prose.
//
// It is deliberately not "Width(w) > 0": COLUMNS says how wide to lay out to
// and says nothing about what is on the other end, so a test buffer and a
// piped invocation under COLUMNS have a width and are still not terminals.
// Prose folded into a buffer is harmless; an erase-screen sequence written
// into one is a defect in whatever reads it.
func IsTerminal(w io.Writer) bool {
	file, ok := w.(*os.File)
	return ok && term.IsTerminal(file.Fd())
}

// Truncate cuts s to width display cells, marking the cut with an ellipsis.
// Width zero leaves s alone, which is what makes it safe to call with whatever
// Width answered; a negative width is a column with no room left in it, and
// leaves nothing.
//
// Cells rather than bytes: a byte count says a three-byte glyph occupies three
// columns, which is wrong in both directions and wrong by two for every wide
// one. The styling survives the cut — a truncated line that lost its reset
// sequence colours everything printed after it.
func Truncate(s string, width int) string {
	if width < 0 {
		return ""
	}
	if width == 0 || ansi.StringWidth(s) <= width {
		return s
	}
	return ansi.Truncate(s, width, "…")
}

// Pad fills s out to width cells with spaces, styling discounted; a wider s is
// returned whole. It is the one place a column is padded, because a column
// padded by runes puts every wide character — CJK, an emoji — one cell past
// where its neighbours end.
func Pad(s string, width int) string {
	if n := width - ansi.StringWidth(s); n > 0 {
		return s + strings.Repeat(" ", n)
	}
	return s
}

// Give is which side of a Justify gives way when both will not fit.
type Give int

const (
	// DropRight keeps left, cut to the width, and drops right whole: the
	// right is a remark about the left and means nothing on its own.
	DropRight Give = iota
	// CutLeft keeps right whole and cuts left to what is left of the line,
	// because the right-hand block is the shorter reading and the one a cut
	// would lose outright. A right wider than the line is itself cut.
	CutLeft
	// CutRight cuts right first and drops it before it is a stub, and only
	// then cuts left: the left is what a click needs.
	CutRight
)

// stubCells is the narrowest a CutRight right-hand block is kept at.
const stubCells = 8

// Justify puts left at the start of width cells and right at their end, with
// at least a space between. Where both will not fit, give says which gives
// way. Width zero is a destination with no width, and gets the two a space
// apart; a negative width leaves nothing, as Truncate's does. An empty right
// under CutRight is no status at all, and the left is not padded for it.
func Justify(left, right string, width int, give Give) string {
	switch {
	case width < 0:
		return ""
	case width == 0:
		return left + " " + right
	case give == CutRight && right == "":
		return Truncate(left, width)
	}
	l, r := ansi.StringWidth(left), ansi.StringWidth(right)
	if gap := width - l - r; gap >= 1 {
		return left + strings.Repeat(" ", gap) + right
	}
	switch give {
	case CutLeft:
		if r+1 < width {
			return Truncate(left, width-r-1) + " " + right
		}
		return Truncate(right, width)
	case CutRight:
		room := width - l - 1
		if room < stubCells {
			return Truncate(left, width)
		}
		right = Truncate(right, room)
		return left + strings.Repeat(" ", width-l-ansi.StringWidth(right)) + right
	default:
		return Truncate(left, width)
	}
}

// Fold breaks s onto lines of at most width cells, at word boundaries where
// there is one and mid-word where a word is longer than the line. Width zero
// leaves s alone.
//
// A folded line keeps its own indentation on every line it became, so a nested
// list item that ran long still reads as one item rather than as an item and a
// stray sentence in the left margin. A line that opens with a label — a word,
// then two or more spaces, then prose, which is every help screen and every
// aligned report cappy prints — hangs under the prose instead, because a
// summary that folded back to the label column reads as the next command in
// the list.
func Fold(s string, width int) string {
	if width <= 0 {
		return s
	}

	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if ansi.StringWidth(line) <= width {
			continue
		}

		// The head is everything the continuations line up under — the
		// indentation, and the label column when there is one. It is kept
		// exactly as it was written rather than re-flowed, because that
		// alignment is the only thing holding a help screen's columns
		// together.
		head := line[:hangingIndent(line)]
		body := width - ansi.StringWidth(head)
		// A head wider than the line it would fold into leaves nothing to fold
		// into; the line stays long rather than becoming a column of
		// indentation with a letter on the end of it.
		if body < MinWidth {
			continue
		}

		folded := ansi.Wrap(line[len(head):], body, "")
		lines[i] = head + strings.ReplaceAll(folded, "\n", "\n"+strings.Repeat(" ", ansi.StringWidth(head)))
	}
	return strings.Join(lines, "\n")
}

// hangingIndent is how much of line the continuations should line up under:
// its indentation, or the column its prose starts at when a label precedes it.
// The answer is a byte offset into line, because the head is copied rather than
// rebuilt.
func hangingIndent(line string) int {
	lead := len(line) - len(strings.TrimLeft(line, " \t"))

	label := line[lead:]
	word := strings.IndexAny(label, " \t")
	if word < 0 {
		return lead
	}
	prose := len(label[word:]) - len(strings.TrimLeft(label[word:], " \t"))
	// One space is a sentence, not a column. Two or more is somebody aligning a
	// second field, and that field is what the fold hangs under.
	if prose < 2 {
		return lead
	}
	return lead + word + prose
}

// Cells is how many terminal cells s occupies once drawn, with any styling
// discounted. It is the measure Truncate and Fold cut by, exported for a
// caller laying glyphs out in columns.
//
// Measured with charmbracelet/x/ansi, which is what lipgloss measures with, so
// the two cannot disagree. A column is cut, folded, padded and justified by
// Truncate, Fold, Pad and Justify here and by no copy.
func Cells(s string) int { return ansi.StringWidth(s) }
