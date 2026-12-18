package theme

import (
	"image/color"
	"math"
	"strings"
)

// Data: the quota meter and the sparkline, drawn from the
// seeded scheme as the vault's showcase draws them under --only
// sparkline,charts. **Lime is the subject, and only the subject**: a
// comparison takes the scheme's peers — gold, azure and rose on the Lime seed —
// or its neutral context, and never another green.

// MeterCells is the quota meter's width: ten keeps a row inside a phone's
// message and a narrow terminal alike, so the two boards read the same.
const MeterCells = 10

// MeterText is the one quota meter in plain text, for a surface that draws
// no style — Telegram's <pre> block — and the glyphs Meter styles: remaining
// in full blocks, the rest light shade. **A share nothing read is a row of
// dots, never an empty bar**: "no reading" and "nothing left" must not draw
// the same, because acting on the first as though it were the second is the
// mistake the fail-closed telemetry rule exists to prevent.
func MeterText(remaining float64, read bool) string {
	if !read {
		return strings.Repeat("·", MeterCells)
	}
	filled := meterFilled(remaining)
	return strings.Repeat("█", filled) + strings.Repeat("░", MeterCells-filled)
}

func meterFilled(remaining float64) int { return int(clamp01(remaining)*MeterCells + 0.5) }

// Meter is MeterText styled: what is left in Lime, the rest the track, and
// no reading faint.
func (c Components) Meter(remaining float64, read bool) Piece {
	r := c.scheme.Roles
	if !read {
		return piece(paint(r.Faint, nil).Render(MeterText(0, false)))
	}
	filled := meterFilled(remaining)
	return piece(paint(r.Accent, nil).Render(strings.Repeat("█", filled)) +
		paint(r.Track, nil).Render(strings.Repeat("░", MeterCells-filled)))
}

// Series is whose values a mark draws: the subject, one of up to three
// peers, or the context around them.
type Series int

const (
	// Subject is what the chart is about, and the one series in Lime.
	Subject Series = iota
	// Peer1 to Peer3 are comparisons, in the scheme's peer order.
	Peer1
	Peer2
	Peer3
	// Context is a baseline or control, in the neutral.
	Context
)

// seriesInk is s's colour: fill says whether the mark is a full cell, where the
// subject is the accent, or a thin glyph, where it is the stroke — Lime reads
// on white only as a fill. A peer the scheme lacks falls to the context.
func (c Components) seriesInk(s Series, fill bool) color.Color {
	switch {
	case s == Subject && fill:
		return c.scheme.Roles.Accent
	case s == Subject:
		return c.scheme.Roles.Stroke
	case s >= Peer1 && s <= Peer3 && int(s-Peer1) < len(c.scheme.Peers):
		return c.scheme.Peers[s-Peer1]
	default:
		return c.scheme.Context
	}
}

// eighthsUp are the bottom-anchored blocks a sparkline is drawn in.
var eighthsUp = []rune("▁▂▃▄▅▆▇█")

// Sparkline is vals as one cell each in s's ink, scaled from lo to hi; where
// lo is not below hi, from the values' own least to greatest. Two series on
// one scale are two calls with the same lo and hi.
func (c Components) Sparkline(vals []float64, s Series, lo, hi float64) Piece {
	if lo >= hi && len(vals) > 0 {
		lo, hi = vals[0], vals[0]
		for _, v := range vals {
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
	}
	span := hi - lo
	if span == 0 {
		span = 1
	}
	cells := make([]rune, len(vals))
	for i, v := range vals {
		cells[i] = eighthsUp[min(7, max(0, int((v-lo)/span*7.999)))]
	}
	return piece(paint(c.seriesInk(s, false), nil).Render(string(cells)))
}
