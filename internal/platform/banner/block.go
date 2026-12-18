package banner

import (
	"image/color"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// gutter separates the mark from the text beside it.
const gutter = "  "

// Block returns the header a binary prints above a command: its mark on the
// left, and beside it the title Line gives, with tagline under it.
//
// The mark, the title and the tagline are all the caller's, because all three
// are what distinguishes one of these binaries from the next. c is the
// binary's seeded scheme, which draws the title in binary's ink and the
// tagline muted — see theme.CLI.
//
// width is the columns the header has to fit in, zero for a destination with
// none. The text beside the mark is cut to what is left after the mark and the
// gutter rather than folded: the mark is as tall as it is, so a folded line
// would be a tagline sitting under the wordmark in the left margin. The mark
// itself is never cut — a wordmark missing its last two letters is not a
// smaller wordmark.
func Block(c theme.Components, binary string, m Mark, title, tool, tagline string, width int) string {
	// The text is two lines, centred against however tall the mark is — an odd
	// height leaves the spare row below — so it reads as one block rather than
	// a caption that ran out of mark.
	text := width - m.columns() - len(gutter)
	if width == 0 {
		text = 0 // no width to cut to, and Truncate leaves nothing of a negative one
	}
	rows := m.rows(c.Variant())
	top := (len(rows) - 2) / 2
	beside := map[int]string{
		top:     c.Named(binary, theme.Truncate(Line(title, tool), text)),
		top + 1: c.Muted(theme.Truncate(tagline, text)),
	}

	lines := make([]string, 0, len(rows))
	for i, row := range rows {
		if t, ok := beside[i]; ok {
			row += gutter + t
		}
		// Trailing blanks are the mark's empty right-hand cells; nothing is
		// drawn there, so nothing needs to be written there either.
		lines = append(lines, strings.TrimRight(row, " "))
	}
	return strings.Join(lines, "\n")
}

func (m Mask) rows(v theme.Variant) []string {
	mid := m.Mid
	if v == theme.Light && m.LightMid != nil {
		mid = m.LightMid
	}
	rows := theme.PixelRows(m.Rows, map[byte]color.Color{'h': m.Highlight, 'm': mid, 's': m.Shadow, 'k': m.Outline})
	for i, row := range rows {
		rows[i] = row + strings.Repeat(" ", m.columns()-theme.Cells(row))
	}
	return rows
}
