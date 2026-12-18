package theme

import "strings"

// Card is a titled box w cells wide and h rows tall: its edge in the scheme's
// line ink, the title and note set into the top edge as SectionHeader draws
// them, and each body line cut to the inside or padded to it, so cards drawn
// side by side align. A taller body is cut, a shorter one padded; h zero is
// the body's own height, and below three is three. The cockpit's dashboard
// is cards.
func (c Components) Card(title, note string, body []string, w, h int) []string {
	w = max(w, 6)
	if h == 0 {
		h = len(body) + 2
	}
	h = max(h, 3)
	edge := paint(c.scheme.Roles.Line, nil)
	head := c.headerLeft(title, note, w-6)
	out := []string{edge.Render("╭─ ") + head + edge.Render(" "+strings.Repeat("─", max(0, w-5-Cells(head)))+"╮")}
	side := edge.Render("│")
	for i := range h - 2 {
		line := ""
		if i < len(body) {
			line = Truncate(body[i], w-4)
		}
		out = append(out, side+" "+Pad(line, w-4)+" "+side)
	}
	return append(out, edge.Render("╰"+strings.Repeat("─", w-2)+"╯"))
}

// CardGap is the blank cells between neighbouring cards, across and down.
const CardGap = 1

// Stack is cards one under another, CardGap blank rows between each.
func Stack(cards ...[]string) []string {
	var out []string
	for i, card := range cards {
		if i > 0 {
			out = append(out, make([]string, CardGap)...)
		}
		out = append(out, card...)
	}
	return out
}

// Beside is two cards of one height side by side, CardGap cells between.
func Beside(left, right []string) []string {
	out := make([]string, len(left))
	for i := range left {
		out[i] = left[i] + strings.Repeat(" ", CardGap) + right[i]
	}
	return out
}
