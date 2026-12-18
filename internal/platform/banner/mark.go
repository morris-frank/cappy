package banner

import (
	"image/color"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// Mark is one binary's wordmark: what Block draws in the rows left of the
// title. There are two kinds, Mask and Sprite, because a pixel face and a
// drawing made of box glyphs are different artwork and neither encodes the
// other without losing what it is. The methods are unexported, so the two
// kinds are the whole of the set.
//
// The colours live in the mark rather than in theme.Profile, and that is a
// reversal of what this package used to claim. The old rule was that the grid
// names tones and the theme decides what a tone looks like, so that one mark
// could be re-inked by a second profile — which was the right shape while there
// was one mark. There are several now, each a different character, and a
// character is not re-inkable. What theme still owns is every style around the
// mark — the title, the tagline, and the writer that honours NO_COLOR, which is
// the one road every colour here leaves the process by.
type Mark interface {
	// rows is the mark drawn as styled lines, at least two, each padded to
	// columns cells so the text beside it starts in one column.
	rows(v theme.Variant) []string
	columns() int
}

// Mask is a pixel wordmark: a grid of tones and the three colours they are.
// Two grid rows share one terminal row through half blocks.
type Mask struct {
	// Rows is the grid, top to bottom. Each byte names a tone: 'h' highlight,
	// 'm' mid, 's' shadow, 'k' outline, '.' nothing at all. Every row is the same width;
	// nothing here checks that, because a malformed literal is a compile-time
	// mistake in one of two files rather than a runtime condition.
	Rows []string

	// The tones, as absolute colours. A logo that drifts with a palette
	// is not a logo.
	Highlight color.Color
	Mid       color.Color
	Shadow    color.Color
	Outline   color.Color
	// LightMid is Mid on a light ground, where Mid would vanish into it; nil
	// keeps Mid.
	LightMid color.Color
}

// columns is the grid's width, taken from its first row: a grid whose rows
// disagree is a typo in a literal, not a case to handle.
func (m Mask) columns() int {
	if len(m.Rows) == 0 {
		return 0
	}
	return len(m.Rows[0])
}

// Sprite is a wordmark drawn in glyphs: the rows exactly as they are printed,
// and the colour of each glyph. Stripped of colour it is still the drawing,
// which a Mask is not.
type Sprite struct {
	// Lines is the drawing, top to bottom, blank cells as spaces. A row is
	// measured in terminal cells, never bytes: every glyph in a box drawing is
	// three bytes wide and one cell.
	Lines []string

	// Palette colours the glyphs it names; every other non-blank glyph is
	// Default.
	Palette map[rune]color.Color
	Default color.Color
	// Fill grounds the face inside the outline — see theme.PaintMarkLine; nil
	// draws none.
	Fill color.Color
	// Bold draws every glyph at bold weight.
	Bold bool
}

func (s Sprite) columns() int {
	w := 0
	for _, line := range s.Lines {
		w = max(w, theme.Cells(line))
	}
	return w
}

func (s Sprite) rows(theme.Variant) []string {
	width := s.columns()
	palette := func(r rune) (color.Color, bool) {
		c, ok := s.Palette[r]
		return c, ok
	}
	out := make([]string, 0, len(s.Lines))
	for _, line := range s.Lines {
		row := theme.PaintMarkLine(line, palette, s.Default, s.Fill, s.Bold)
		out = append(out, row+strings.Repeat(" ", width-theme.Cells(line)))
	}
	return out
}
