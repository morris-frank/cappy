package theme

import (
	"math"
	"strings"
)

// Plots: the braille sparkline and the histogram, as the vault's
// <vault>/brand/term/2026-09-25 TUI.py draws them under --only
// sparkline,charts (braille_spark); its line plot and grouped columns are
// left out until a screen draws one. The colour roles are data.go's: a dot is
// a thin mark, so the subject is the stroke; a column fills its cells, so the
// subject is the accent; a peer is a peer in both, never another green.
//
// Braille and block elements are Unicode and no Nerd Font glyph, so
// --no-glyphs draws every plot as it is.

// span is vals' least and greatest, lo and hi where lo is below hi.
func span(vals []float64, lo, hi float64) (float64, float64) {
	if lo < hi || len(vals) == 0 {
		return lo, hi
	}
	lo, hi = vals[0], vals[0]
	for _, v := range vals {
		lo, hi = math.Min(lo, v), math.Max(hi, v)
	}
	return lo, hi
}

// frac is v's place from lo to hi, a flat span reading as zero.
func frac(v, lo, hi float64) float64 {
	if hi == lo {
		return 0
	}
	return (v - lo) / (hi - lo)
}

// BrailleSpark is vals two to a cell, each a bottom-anchored column of one to
// four dots scaled over the values' own range, in s's thin ink. An odd last
// value has no partner and is not drawn, as upstream.
func (c Components) BrailleSpark(vals []float64, s Series) Piece {
	left, right := [4]rune{0x40, 0x04, 0x02, 0x01}, [4]rune{0x80, 0x20, 0x10, 0x08}
	lo, hi := span(vals, 0, 0)
	level := func(v float64) int { return min(3, max(0, int(frac(v, lo, hi)*3.999))) }
	var cells []rune
	for i := 0; i+1 < len(vals); i += 2 {
		r := rune(0x2800)
		for k := 0; k <= level(vals[i]); k++ {
			r += left[k]
		}
		for k := 0; k <= level(vals[i+1]); k++ {
			r += right[k]
		}
		cells = append(cells, r)
	}
	return piece(paint(c.seriesInk(s, false), nil).Render(string(cells)))
}

// columnEighths are a column cell's nine fills, empty to full.
var columnEighths = []rune(" ▁▂▃▄▅▆▇█")

// Histogram is vals as bottom-anchored columns h rows tall and cw cells wide,
// side by side with no gap, to an eighth of a row on one scale from zero to
// the greatest value, in s's fill ink. Where ref is positive, the row it falls
// in carries a dotted rule wherever no column reaches it. No axis: the caller
// says in words what a column and the rule are.
func (c Components) Histogram(vals []float64, s Series, ref float64, cw, h int) []string {
	cw, h = max(1, cw), max(1, h)
	top := ref
	for _, v := range vals {
		top = math.Max(top, v)
	}
	if top <= 0 {
		top = 1
	}
	refRow := -1
	if ref > 0 {
		refRow = min(h-1, int(ref/top*float64(h)))
	}
	fill, rule := paint(c.seriesInk(s, true), nil), paint(c.scheme.Roles.Rule, nil)
	out := make([]string, 0, h)
	for row := h - 1; row >= 0; row-- {
		var line strings.Builder
		for _, v := range vals {
			lvl := min(8, max(0, int(math.Max(0, v)/top*float64(h)*8-float64(row)*8)))
			switch {
			case lvl > 0:
				line.WriteString(fill.Render(strings.Repeat(string(columnEighths[lvl]), cw)))
			case row == refRow:
				line.WriteString(rule.Render(strings.Repeat("┈", cw)))
			default:
				line.WriteString(strings.Repeat(" ", cw))
			}
		}
		out = append(out, line.String())
	}
	return out
}
