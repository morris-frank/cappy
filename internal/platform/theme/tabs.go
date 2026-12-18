package theme

import (
	"strings"
)

// The showcase's underline tab strip, from its s_tabs() section, drawn in the
// seeded components so each binary's strip is in its own accent. The active
// tab is always marked by a glyph as well as an ink: the heavy rule.

// Tab is one item of a tab strip: its label, and a count drawn beside it
// where the style has room, zero for none.
type Tab struct {
	Label string
	Count int
}

// TabsUnderline is items on one line over a rule, the active tab's stretch of
// it heavy and in the accent. Too wide for w, the counts go first, then whole
// tabs from the ends, never the active one.
func (c Components) TabsUnderline(items []Tab, active, w int) []string {
	r := c.scheme.Roles
	cells := func(counts bool) []string {
		out := make([]string, len(items))
		for i, t := range items {
			ink := paint(r.Muted, nil)
			if i == active {
				ink = paint(r.Ink, nil).Bold(true)
			}
			s := " " + ink.Render(t.Label)
			if counts && t.Count != 0 {
				s += " " + c.Counter(t.Count, CounterNeutral).View
			}
			out[i] = s + " "
		}
		return out
	}
	tabs := cells(true)
	if lo, hi := tabWindow(tabs, active, w); lo > 0 || hi < len(tabs) {
		tabs = cells(false)
	}
	lo, hi := tabWindow(tabs, active, w)
	var top, bot strings.Builder
	for i := lo; i < hi; i++ {
		top.WriteString(tabs[i])
		if i == active {
			bot.WriteString(paint(r.Accent, nil).Render(strings.Repeat("━", Cells(tabs[i]))))
		} else {
			bot.WriteString(paint(r.Line, nil).Render(strings.Repeat("─", Cells(tabs[i]))))
		}
	}
	return []string{top.String(), bot.String()}
}

// tabWindow is the run of tabs, [lo, hi), that holds active and fits in w:
// the active tab, then as many before it as fit, then as many after.
func tabWindow(tabs []string, active, w int) (lo, hi int) {
	lo, hi = active, active+1
	used := Cells(tabs[active])
	for lo > 0 && used+Cells(tabs[lo-1]) <= w {
		lo--
		used += Cells(tabs[lo])
	}
	for hi < len(tabs) && used+Cells(tabs[hi]) <= w {
		used += Cells(tabs[hi])
		hi++
	}
	return lo, hi
}
