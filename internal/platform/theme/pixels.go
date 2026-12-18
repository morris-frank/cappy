package theme

import (
	"image/color"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
)

// PixelRows draws a pixel grid in half blocks, two grid rows to a terminal
// row, so a pixel mark keeps the icon's square proportions. Each byte names a
// tone in tones, '.' nothing; a cell holding two tones draws the upper as its
// ink and the lower as its ground, the one cell that needs colour to be right.
// Trailing blank cells are trimmed, and a caller fitting rows beside text
// pads them back.
func PixelRows(grid []string, tones map[byte]color.Color) []string {
	ink := func(b byte) lipgloss.Style { return lipgloss.NewStyle().Foreground(tones[b]) }
	rows := make([]string, 0, (len(grid)+1)/2)
	for r := 0; r < len(grid); r += 2 {
		top, bottom := grid[r], strings.Repeat(".", len(grid[r]))
		if r+1 < len(grid) {
			bottom = grid[r+1]
		}
		var line strings.Builder
		for i := range len(top) {
			t, b := top[i], bottom[i]
			switch {
			case t == '.' && b == '.':
				line.WriteString(" ")
			case b == '.':
				line.WriteString(ink(t).Render("▀"))
			case t == '.':
				line.WriteString(ink(b).Render("▄"))
			case t == b:
				line.WriteString(ink(t).Render("█"))
			default:
				line.WriteString(ink(t).Background(tones[b]).Render("▀"))
			}
		}
		rows = append(rows, strings.TrimRight(line.String(), " "))
	}
	return rows
}

// PixelFrame is a pixel grid as a mark loop's frame, painted here and drawn
// as painted: a loop's palette names glyphs, and a half block's two tones are
// not a glyph's.
func PixelFrame(grid []string, tones map[byte]color.Color) MarkFrame {
	return MarkFrame{Lines: PixelRows(grid, tones), painted: true}
}
