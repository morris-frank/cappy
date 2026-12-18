package theme

import tea "charm.land/bubbletea/v2"

// Hitter answers which region a cell belongs to. A Frame is one; HitFunc is
// one for a model whose layout is not yet a Screen.
type Hitter interface {
	Hit(x, y int) Hit
}

// HitFunc is a layout as a function of the cell.
type HitFunc func(x, y int) Hit

// Hit is f(x, y).
func (f HitFunc) Hit(x, y int) Hit { return f(x, y) }

// Mouse routes the pointer to the region under it, and is a router a model
// calls from its Update rather than a framework it lives in: **a left click
// focuses the region it lands on, and a wheel notch scrolls the region under
// the pointer whatever has focus** (operator decision of 2026-09-25). Over an
// open modal, Frame.Hit answers the modal or its scrim, so a notch scrolls
// only the modal and a click on the scrim focuses nothing under it. The
// terminal's CellMotion is enough for both; only a hover-card that follows
// the pointer would need AllMotion.
type Mouse struct {
	// Focus is told the region a left click lands on; nil focuses nothing.
	Focus func(Hit)
	// Scroll moves each region one step per notch, -1 up and 1 down: a list
	// its selection a row, a viewport a line. Each bounds itself; a region
	// with none is not scrolled.
	Scroll map[Region]func(delta int)
}

// Route acts on msg if it is a click or a vertical wheel notch over a region
// r knows, and reports whether it did.
func (r Mouse) Route(h Hitter, msg tea.Msg) bool {
	switch msg := msg.(type) {
	case tea.MouseClickMsg:
		m := msg.Mouse()
		hit := h.Hit(m.X, m.Y)
		if m.Button != tea.MouseLeft || r.Focus == nil || hit.Region == "" || hit.Region == RegionScrim {
			return false
		}
		r.Focus(hit)
		return true
	case tea.MouseWheelMsg:
		m := msg.Mouse()
		delta := 0
		switch m.Button {
		case tea.MouseWheelUp:
			delta = -1
		case tea.MouseWheelDown:
			delta = 1
		}
		scroll := r.Scroll[h.Hit(m.X, m.Y).Region]
		if delta == 0 || scroll == nil {
			return false
		}
		scroll(delta)
		return true
	}
	return false
}
