package theme

import "strconv"

// Structure: separators, the section header, the empty state, the overflow
// note, detail rows and the hyperlink, drawn from the seeded scheme as the
// vault's showcase draws them under --only separator,structure. Every one of
// them is one line, or lines, of at most the width it is handed, and each
// still says what it is with colour stripped: a focused divider is heavier,
// an empty state's kind is its mark.

// Divider is the one cell between a split's two panes: heavy and in the
// stroke on the side that has focus, a hairline where neither does, so focus
// reads with colour stripped.
func (c Components) Divider(focused bool) Piece {
	if focused {
		return piece(paint(c.scheme.Roles.Stroke, nil).Render("┃"))
	}
	return piece(paint(c.scheme.Roles.Line, nil).Render("│"))
}

// SectionHeader is the one section header: the title in bold ink, what it
// holds muted after a dot, and a tag pill at the right edge of w — "reads
// only" — where there is one. The note is cut before the title is, and the
// tag is dropped before either.
func (c Components) SectionHeader(title, note, tag string, w int) string {
	r := c.scheme.Roles
	if tag != "" {
		pill := c.pill(" "+tag+" ", r.Track, r.Muted, false)
		if left := w - Cells(pill) - 1; left >= Cells(title) {
			return Justify(c.headerLeft(title, note, left), pill, w, CutLeft)
		}
	}
	return c.headerLeft(title, note, w)
}

func (c Components) headerLeft(title, note string, w int) string {
	r := c.scheme.Roles
	title = Truncate(title, w)
	s := paint(r.Ink, nil).Bold(true).Render(title)
	if room := w - Cells(title); note != "" && room > 3 {
		s += paint(r.Muted, nil).Render(Truncate(" · "+note, room))
	}
	return s
}

// EmptyKind is why a list has nothing to show — four different answers,
// which is why none of them is a blank.
type EmptyKind int

const (
	// EmptyNothing is a source that was read and holds nothing.
	EmptyNothing EmptyKind = iota
	// EmptyReading is a source still being read.
	EmptyReading
	// EmptyUnreadable is a source that was asked and failed.
	EmptyUnreadable
	// EmptyNotWired is a source this machine has no way to ask.
	EmptyNotWired
)

func (k EmptyKind) String() string {
	return [...]string{"nothing", "reading", "unreadable", "not-wired"}[k]
}

// EmptyState is text beside its kind's mark: a hollow dot for nothing, the
// sprout mid-growth for reading, the alert for unreadable and a dotted ring
// for not wired. An unreadable source's text is in the negative ink and
// upright; the other three are muted and italic, since they are not faults.
func (c Components) EmptyState(k EmptyKind, text string) Piece {
	r := c.scheme.Roles
	neg := c.scheme.Status.Negative.Base
	switch k {
	case EmptyReading:
		return piece(c.Sprout(5) + " " + paint(r.Muted, nil).Italic(true).Render(text))
	case EmptyUnreadable:
		mark := "!"
		if c.glyphs.nerdFont {
			mark = iconAlert
		}
		return piece(paint(neg, nil).Render(mark) + " " + paint(neg, nil).Render(text))
	case EmptyNotWired:
		return piece(paint(r.Faint, nil).Render("◌") + " " + paint(r.Muted, nil).Italic(true).Render(text))
	default:
		return piece(paint(r.Faint, nil).Render("○") + " " + paint(r.Muted, nil).Italic(true).Render(text))
	}
}

// Overflow is the faint note under a list cut short: "+ n more", and where
// the rest is, when anywhere.
func (c Components) Overflow(n int, where string) Piece {
	s := "+ " + strconv.Itoa(n) + " more"
	if where != "" {
		s += " " + where
	}
	return piece(paint(c.scheme.Roles.Faint, nil).Render(s))
}

// Detail is one label and its value; the value is the caller's, already
// styled, and may be a hyperlink.
type Detail struct {
	Label, Value string
}

// DetailRows are rows as label-value lines, every label muted and padded to
// the widest one's width plus two, so the values start in one column, and
// every value cut to what w leaves it.
func (c Components) DetailRows(rows []Detail, w int) []string {
	col := 0
	for _, d := range rows {
		col = max(col, Cells(d.Label)+2)
	}
	col = min(col, max(0, w/2))
	label := paint(c.scheme.Roles.Muted, nil)
	out := make([]string, len(rows))
	for i, d := range rows {
		out[i] = label.Render(Pad(Truncate(d.Label, max(0, col-1)), col)) + Truncate(d.Value, max(0, w-col))
	}
	return out
}

// Hyperlink wraps text in an OSC 8 hyperlink to target: a terminal that
// understands one makes it clickable, and every terminal that does not —
// along with every pipe, through NewWriter, which strips it exactly as it
// strips colour — sees the text alone, so a link costs no column.
//
// An empty target is not a link. A hyperlink to nowhere is a click that does
// nothing, which reads as the screen being broken rather than as the thing
// having no page.
func Hyperlink(target, text string) string {
	if target == "" {
		return text
	}
	return "\x1b]8;;" + target + "\x1b\\" + text + "\x1b]8;;\x1b\\"
}

// Link is text as a hyperlink to target, underlined in the green text ink:
// Lime is never text on a light ground. With no target it is text, plain.
func (c Components) Link(target, text string) Piece {
	if target == "" {
		return piece(paint(c.scheme.Roles.Ink, nil).Render(text))
	}
	return piece(Hyperlink(target, paint(c.scheme.Roles.AccentText, nil).Underline(true).Render(text)))
}
