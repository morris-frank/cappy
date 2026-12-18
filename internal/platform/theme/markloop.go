package theme

import (
	"errors"
	"fmt"
	"image/color"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
)

// MarkFrame is one frame of an animated mark: the whole drawing, never a diff
// against the frame before it. A diff would make every frame's meaning depend
// on the one drawn before it, so a dropped or repeated tick would leave a
// picture that is no frame at all.
type MarkFrame struct {
	// Lines is the drawing, top to bottom, blank cells as spaces.
	Lines []string
	// Palette overrides the loop's palette for the glyphs it names, in this
	// frame only — a nozzle that glows on one frame of the cycle.
	Palette map[rune]color.Color
	// Fill grounds the frame's face, as PaintMarkLine does; nil draws none.
	Fill color.Color
	// painted is a PixelFrame's: Lines are already styled.
	painted bool
}

// ErrUnevenMark is a loop whose frames are not all the same height. A renderer
// that owns the screen lays the mark out by its height, so a frame one row
// shorter would shift everything drawn below it on every cycle.
var ErrUnevenMark = errors.New("theme: every frame of a mark must be the same height")

// MarkLoop is an animated mark's frames: a loop may open on a lead-in, frames
// played once before the cycle begins — an entrance — so frame i is the
// lead-in's i'th while there is one left, and the cycle's after. It draws
// nothing itself; the cappy-worker board, the cappy board and the cappy-corpus
// browser repaint their whole screen and draw its frames through Frame.
type MarkLoop struct {
	lead    []MarkFrame
	frames  []MarkFrame
	palette map[rune]color.Color
	ink     color.Color
	height  int
}

// NewMarkLoop returns a loop over frames, colouring each glyph by the frame's
// palette, then palette, then ink. It refuses no frames and frames of
// differing heights.
func NewMarkLoop(frames []MarkFrame, palette map[rune]color.Color, ink color.Color) (*MarkLoop, error) {
	return NewMarkLoopWithLeadIn(nil, frames, palette, ink)
}

// NewMarkLoopWithLeadIn is NewMarkLoop opening on lead, played once before
// frames begin to cycle. A lead-in frame is held to the cycle's height for
// the same reason every frame is.
func NewMarkLoopWithLeadIn(lead, frames []MarkFrame, palette map[rune]color.Color, ink color.Color) (*MarkLoop, error) {
	if len(frames) == 0 {
		return nil, errors.New("theme: a mark loop needs at least one frame")
	}
	height := len(frames[0].Lines)
	for _, f := range append(append([]MarkFrame(nil), lead...), frames...) {
		if len(f.Lines) != height {
			return nil, fmt.Errorf("%w: %d rows and %d", ErrUnevenMark, height, len(f.Lines))
		}
	}
	return &MarkLoop{
		lead:    lead,
		frames:  frames,
		palette: palette,
		ink:     ink,
		height:  height,
	}, nil
}

// Frame is frame i as styled rows, uncut and with no cursor movement, for a
// renderer that owns the whole screen: it advances i on its own tick and fits
// the rows to its own width. The first Lead frames are the lead-in's.
func (m *MarkLoop) Frame(i int) []string {
	var f MarkFrame
	if 0 <= i && i < len(m.lead) {
		f = m.lead[i]
	} else {
		c := i - len(m.lead)
		f = m.frames[((c%len(m.frames))+len(m.frames))%len(m.frames)]
	}
	if f.painted {
		return append([]string(nil), f.Lines...)
	}
	rows := make([]string, 0, len(f.Lines))
	for _, line := range f.Lines {
		rows = append(rows, PaintMarkLine(line, func(r rune) (color.Color, bool) {
			if c, ok := f.Palette[r]; ok {
				return c, true
			}
			c, ok := m.palette[r]
			return c, ok
		}, m.ink, f.Fill, false))
	}
	return rows
}

// Len is how many distinct frames Frame draws, the lead-in's and then the
// cycle's, so ranging over it measures every frame the mark will ever show.
func (m *MarkLoop) Len() int { return len(m.lead) + len(m.frames) }

// Lead is how many frames the lead-in plays before the cycle begins.
func (m *MarkLoop) Lead() int { return len(m.lead) }

// Height is how many rows every frame is.
func (m *MarkLoop) Height() int { return m.height }

// PaintMarkLine draws one line of a mark: each glyph in the colour palette
// names, or ink where it names none. With a fill, every cell strictly between
// the line's outermost ink glyphs that is not itself ink is drawn on the fill,
// so the face inside an outline is grounded and the outline stays a stroke — a
// box glyph on a coloured cell reads as a block. The cells are unchanged, so
// stripped of colour it is still the drawing.
func PaintMarkLine(line string, palette func(rune) (color.Color, bool), ink, fill color.Color, bold bool) string {
	runes := []rune(line)
	isInk := func(r rune) bool {
		_, named := palette(r)
		return r != ' ' && !named
	}
	first, last := -1, -1
	if fill != nil {
		for i, r := range runes {
			if isInk(r) {
				if first < 0 {
					first = i
				}
				last = i
			}
		}
	}
	var row strings.Builder
	for i, r := range runes {
		style := lipgloss.NewStyle()
		grounded := first < i && i < last && !isInk(r)
		if grounded {
			style = style.Background(fill)
		}
		if r == ' ' && !grounded {
			row.WriteRune(r)
			continue
		}
		if r != ' ' {
			c, named := palette(r)
			if !named {
				c = ink
			}
			style = style.Foreground(c).Bold(bold)
		}
		row.WriteString(style.Render(string(r)))
	}
	return row.String()
}
