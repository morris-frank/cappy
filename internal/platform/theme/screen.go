package theme

import (
	"image"
	"strconv"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Region is one part of the standard screen, and the stable ID of the layer
// that draws it: a click is routed by the ID Compositor.Hit answers, so the
// names are the contract a caller's mouse handling is written against.
type Region string

// The regions, top to bottom and left to right. A tab is a sub-layer of
// RegionTabs and a badge one of RegionStatus, each ID'd "<region>/<index>".
const (
	RegionAvatar     Region = "avatar"
	RegionTitle      Region = "title"
	RegionTitleBadge Region = "title-badge"
	RegionStats      Region = "stats"
	RegionIndicators Region = "indicators"
	RegionStatus     Region = "status"
	RegionTabs       Region = "tabs"
	RegionControls   Region = "controls"
	RegionContent    Region = "content"
	RegionQuickview  Region = "quickview"
	RegionShortcuts  Region = "shortcuts"
)

// quickviewMinWidth and minContentRows are where the quickview collapses:
// narrower than the first, or leaving the content fewer rows than the second.
const (
	quickviewMinWidth = 60
	minContentRows    = 3
)

// Screen is the standard screen's slots, each handed in already drawn, top to
// bottom: a header — the avatar, then the title with its version in faint,
// above the stats slot, and the status badges
// right-aligned spanning the header's height — a space, the tab bar, the
// controls row, a rule and a space, the content,
// optionally space-rule-space and the quickview, space-rule-space, and the
// shortcuts. The layout is the vault's tui_showcase.py app_header
// and chrome sections.
//
// The stats slot is a reading, never a control: it is drawn plain and faint
// whatever styling it was handed. A tab's buttons are the controls row's, the
// space row under the tab bar, so a screen with none keeps its geometry.
//
// On a small terminal the quickview collapses first, then the stats slot, then
// the badges are cut one at a time from the last; the tab bar and the
// shortcuts always stay. Every line is cut to the width it is drawn at.
//
// Indicators, Spinner or TitleBadge makes the header two lines: the Spinner
// alone at the title row's right, and under it, beside the stats, the badges
// on one line, still one layer each, then the Indicators, then the TitleBadge
// ending at the right edge, the same on every tab; the indicators are cut to
// what the badges and the title badge leave, the title badge to what the
// badges leave, and a badge only where the badges alone do not fit. Without
// any the
// badges are one per row, as cappy-corpus draws them.
//
// `cappy launch`'s tabs draw with it.
type Screen struct {
	// Mark is the binary's idle loop; nil draws no avatar. Phase is the frame
	// drawn, advanced by the caller's one tick — the loop's own Start would
	// draw into the middle of a frame the caller repaints.
	Mark  *MarkLoop
	Phase int
	// Compact is drawn instead of Mark where the header has no room for it:
	// where Mark would leave the content fewer than minContentRows, the floor
	// the quickview collapses at. Measuring against Mark's own height instead
	// swapped her out on a 24-row terminal. Nil keeps Mark however short the
	// screen.
	Compact *MarkLoop
	// Binary names the ink the title is drawn in, as BinaryInk keys it.
	Binary, Title, Version string
	Stats                  string
	// TitleBadge is the lower line's right edge, after the Indicators, a
	// layer of its own a click lands on.
	TitleBadge string
	// Spinner is the title row's right; Indicators the lower line's right.
	Spinner, Indicators string
	Status              []string
	Tabs                []string
	Active              int
	// Controls is the tab's buttons, drawn on the row under the tab bar.
	Controls string
	Content  string
	// Quickview is the optional pane under the content; empty draws none.
	Quickview string
	Shortcuts string
}

// Frame is a rendered Screen and the compositor that drew it.
type Frame struct {
	// View is the screen, one line per row, no longer than its width.
	View string
	comp *lipgloss.Compositor
	// layers, the size and the content's rows are what an overlay is
	// composed over and placed against.
	layers                 []*lipgloss.Layer
	width, height          int
	contentTop, contentEnd int
}

// Hit is what a cell of the screen belongs to: a region, and for a tab or a
// badge which one; Index is -1 elsewhere. The zero Region is no region.
type Hit struct {
	Region Region
	Index  int
}

// Hit is the region under (x, y), by Compositor.Hit.
func (f Frame) Hit(x, y int) Hit {
	id := f.comp.Hit(x, y).ID()
	region, index, ok := strings.Cut(id, "/")
	if !ok {
		return Hit{Region: Region(id), Index: -1}
	}
	i, err := strconv.Atoi(index)
	if err != nil {
		return Hit{Region: Region(region), Index: -1}
	}
	return Hit{Region: Region(region), Index: i}
}

// Bounds is the cells the frame drew r in, by its layer; a region it did not
// draw — the quickview or the stats slot collapsed — answers false. A caller
// sizes what it hands a slot by these, and places its own clicks inside one.
func (f Frame) Bounds(r Region) (image.Rectangle, bool) {
	l := f.comp.GetLayer(string(r))
	if l == nil {
		return image.Rectangle{}, false
	}
	return image.Rect(l.GetX(), l.GetY(), l.GetX()+l.Width(), l.GetY()+l.Height()), true
}

// Render lays s out at width by height; a height of zero or less gives the
// content as many rows as it has. It composes, top to bottom, the avatar, the
// header's text and status, the tab bar, then the content, quickview and
// shortcuts, each step one helper below.
func (s Screen) Render(c Components, width, height int) Frame {
	var d layers
	textX, headerH := s.drawAvatar(&d, width, height)
	h := s.fitHeader(c, width-textX, headerH)
	h.drawText(&d, c, textX)
	h.drawStatus(&d, width)
	y := s.drawTabs(&d, c, headerH+1, width)
	return s.drawBody(&d, c, y, width, height)
}

// layers is what Render composes, one per region drawn, in drawing order.
type layers []*lipgloss.Layer

// add places content at (x, y) as a layer ID'd id; the empty id is no region.
func (d *layers) add(id Region, x, y int, content string) *lipgloss.Layer {
	l := lipgloss.NewLayer(content).X(x).Y(y)
	if id != "" {
		l.ID(string(id))
	}
	*d = append(*d, l)
	return l
}

// drawAvatar draws the mark, or Compact where Mark leaves the content too few
// rows, and answers the x the header's text starts at and the header's height.
func (s Screen) drawAvatar(d *layers, width, height int) (textX, headerH int) {
	avatarW, headerH := 0, 2
	// Nine is every row under the header but the content and the shortcuts:
	// the space, the tab bar's two, and two spaced rules of three.
	mark := s.Mark
	if mark != nil && s.Compact != nil && height > 0 &&
		height-mark.Height()-9-len(lines(s.Shortcuts)) < minContentRows {
		mark = s.Compact
	}
	if mark != nil {
		for i := range mark.Len() {
			for _, row := range mark.Frame(i) {
				avatarW = max(avatarW, Cells(row))
			}
		}
		// An avatar that would leave the title fewer than ten cells is dropped
		// rather than cut: half a mark is no mark.
		if width-avatarW-2 < 10 {
			avatarW = 0
		} else {
			headerH = max(headerH, mark.Height())
		}
	}
	if avatarW > 0 {
		d.add(RegionAvatar, 0, 0, block(mark.Frame(s.Phase), avatarW, headerH))
		textX = avatarW + 2
	}
	return textX, headerH
}

// header is the header's text column and status slot, cut to fit its room:
// the cells right of the avatar.
type header struct {
	title, stats, indicators, spinner, tag string
	badges                                 []string
	room, textY, headerH                   int
	// two is the two-line header, the Screen doc's Indicators, Spinner or
	// TitleBadge layout.
	two bool
}

// beside is the text column's cells on a row whose status slot draws w.
func (h header) beside(w int) int {
	if w == 0 {
		return h.room
	}
	return h.room - w - 2
}

// line is the two-line header's lower line: badges, indicators, title badge.
func (h header) line() string {
	parts := append([]string(nil), h.badges...)
	if h.indicators != "" {
		parts = append(parts, h.indicators)
	}
	if h.tag != "" {
		parts = append(parts, h.tag)
	}
	return strings.Join(parts, "  ")
}

// widths are the text column's cells on its two rows, beside what the status
// slot draws on each: the widest badge on both, one per row, or the spinner
// beside the title and the badges and indicators' one line beside the stats.
func (h header) widths() (int, int) {
	if !h.two {
		w := h.beside(widest(h.badges))
		return w, w
	}
	return h.beside(Cells(h.spinner)), h.beside(Cells(h.line()))
}

// cut is Truncate, save that no room drops s: Truncate keeps a zero width whole.
func cut(s string, w int) string {
	if w < 1 {
		return ""
	}
	return Truncate(s, w)
}

// fitHeader is s's header cut to room in the Screen doc's order: the spinner,
// then the stats, the badges from the last, the indicators, the title badge.
func (s Screen) fitHeader(c Components, room, headerH int) header {
	title := BinaryInk(s.Binary).Bold(true).Render(s.Title)
	if s.Version != "" {
		title += " " + lipgloss.NewStyle().Foreground(c.scheme.Roles.Faint).Faint(true).Render(s.Version)
	}
	h := header{
		title: title, stats: s.Stats, badges: s.Status, indicators: s.Indicators,
		spinner: s.Spinner, tag: s.TitleBadge, room: room, textY: (headerH - 2) / 2, headerH: headerH,
	}
	h.two = h.indicators != "" || h.spinner != "" || h.tag != ""
	if !h.two {
		h.badges = h.badges[:min(len(h.badges), headerH)]
	}
	if h.two && Cells(h.spinner) > room-Cells(title)-2 {
		h.spinner = ""
	}
	for {
		titleW, statsW := h.widths()
		switch {
		// One badge per row shares both rows with the text column, so a title
		// that does not fit costs the stats and then the badges; the one line
		// shares only the stats' row.
		case h.stats != "" && (Cells(h.stats) > statsW || !h.two && Cells(title) > titleW):
			h.stats = ""
		case len(h.badges) > 0 && (!h.two && Cells(title) > titleW || h.two && Cells(strings.Join(h.badges, "  ")) > room):
			h.badges = h.badges[:len(h.badges)-1]
		case h.indicators != "" && Cells(h.line()) > room:
			// A badge is a warning and an indicator a reading, so the
			// indicators take what the badges leave.
			left := room
			if len(h.badges) > 0 {
				left -= Cells(strings.Join(h.badges, "  ")) + 2
			}
			if h.tag != "" {
				left -= Cells(h.tag) + 2
			}
			h.indicators = cut(h.indicators, left)
		case h.tag != "" && Cells(h.line()) > room:
			left := room
			if len(h.badges) > 0 {
				left -= Cells(strings.Join(h.badges, "  ")) + 2
			}
			h.tag = cut(h.tag, left)
		default:
			return h
		}
	}
}

// drawText draws the title and, unless it was cut, the stats under it.
func (h header) drawText(d *layers, c Components, textX int) {
	titleW, statsW := h.widths()
	d.add(RegionTitle, textX, h.textY, block([]string{h.title}, max(0, min(titleW, Cells(h.title))), 1))
	if h.stats != "" {
		stats := lipgloss.NewStyle().Foreground(c.scheme.Roles.Faint).Faint(true).Render(ansi.Strip(h.stats))
		d.add(RegionStats, textX, h.textY+1, block([]string{stats}, statsW, 1))
	}
}

// drawStatus draws the status slot at the right edge: the spinner and the
// one lower line where the header is two lines, else one badge per row.
func (h header) drawStatus(d *layers, width int) {
	switch {
	case h.two:
		if h.spinner != "" {
			d.add("", width-Cells(h.spinner), h.textY, h.spinner)
		}
		x := width - Cells(h.line())
		if len(h.badges) > 0 {
			// The badges left to right along one line, each a layer of its own.
			status := d.add(RegionStatus, x, h.textY+1, strings.Join(h.badges, "  "))
			bx := 0
			for i, b := range h.badges {
				status.AddLayers(lipgloss.NewLayer(b).ID(string(RegionStatus) + "/" + strconv.Itoa(i)).X(bx).Z(1))
				bx += Cells(b) + 2
			}
		}
		right := width
		if h.tag != "" {
			d.add(RegionTitleBadge, width-Cells(h.tag), h.textY+1, h.tag)
			right -= Cells(h.tag) + 2
		}
		if h.indicators != "" {
			d.add(RegionIndicators, right-Cells(h.indicators), h.textY+1, h.indicators)
		}
	case len(h.badges) > 0:
		statusW := widest(h.badges)
		rows := make([]string, len(h.badges))
		for i, b := range h.badges {
			rows[i] = Pad("", statusW-Cells(b)) + b
		}
		status := d.add(RegionStatus, width-statusW, (h.headerH-len(h.badges))/2, block(rows, statusW, len(h.badges)))
		for i, b := range h.badges {
			status.AddLayers(lipgloss.NewLayer(b).ID(string(RegionStatus) + "/" + strconv.Itoa(i)).
				X(statusW - Cells(b)).Y(i).Z(1))
		}
	}
}

// drawTabs draws the tab bar at y, a space under the header: TabsUnderline's
// two rows, the active tab marked by its heavy stretch of the rule, so it still
// reads with colour stripped. Each tab it kept is a layer over its label and
// its stretch of the rule, at the x TabsUnderline drew it. It answers the row
// under the bar.
func (s Screen) drawTabs(d *layers, c Components, y, width int) int {
	items := make([]Tab, len(s.Tabs))
	cells := make([]string, len(s.Tabs))
	for i, name := range s.Tabs {
		items[i], cells[i] = Tab{Label: name}, " "+name+" "
	}
	bar := []string{"", ""}
	var tabs []*lipgloss.Layer
	if len(items) > 0 {
		bar = c.TabsUnderline(items, s.Active, width)
		lo, hi := tabWindow(cells, s.Active, width)
		for i, x := lo, 0; i < hi; i++ {
			cw := Cells(cells[i])
			drawn := ansi.Cut(bar[0], x, x+cw) + "\n" + ansi.Cut(bar[1], x, x+cw)
			tabs = append(tabs, lipgloss.NewLayer(drawn).ID(string(RegionTabs)+"/"+strconv.Itoa(i)).X(x).Z(1))
			x += cw
		}
	}
	d.add(RegionTabs, 0, y, block(bar, width, len(bar))).AddLayers(tabs...)
	return y + len(bar)
}

// drawBody draws, from y, the controls row, the content, the quickview where
// it does not collapse, and the shortcuts, each after a spaced rule, and
// composes the frame.
func (s Screen) drawBody(d *layers, c Components, y, width, height int) Frame {
	rule := lipgloss.NewStyle().Foreground(c.scheme.Roles.Rule).Render(strings.Repeat("─", max(0, width)))
	spaced := func() {
		d.add("", 0, y+1, rule)
		y += 3
	}

	shortcuts := lines(s.Shortcuts)
	quick := lines(s.Quickview)
	fixed := y + 3 + 3 + len(shortcuts)
	contentH := len(lines(s.Content))
	if height > 0 {
		contentH = height - fixed
	}
	showQuick := s.Quickview != "" && width >= quickviewMinWidth &&
		(height <= 0 || contentH-3-len(quick) >= minContentRows)
	if showQuick && height > 0 {
		contentH -= 3 + len(quick)
	}
	contentH = max(0, contentH)

	if s.Controls != "" {
		d.add(RegionControls, 0, y, block(lines(s.Controls), width, 1))
	}
	spaced()
	d.add(RegionContent, 0, y, block(lines(s.Content), width, contentH))
	contentTop := y
	y += contentH
	if showQuick {
		spaced()
		d.add(RegionQuickview, 0, y, block(quick, width, len(quick)))
		y += len(quick)
	}
	spaced()
	d.add(RegionShortcuts, 0, y, block(shortcuts, width, len(shortcuts)))

	return compose(Frame{
		layers: *d, width: max(0, width), height: y + len(shortcuts),
		contentTop: contentTop, contentEnd: contentTop + contentH,
	})
}

// compose draws f's layers into its View and the compositor its Hit asks.
func compose(f Frame) Frame {
	f.comp = lipgloss.NewCompositor(f.layers...)
	f.View = lipgloss.NewCanvas(f.width, f.height).Compose(f.comp).Render()
	return f
}

// block is rows cut and padded to exactly w by h cells, so a layer's bounds
// are its region's and a click on its blank tail still lands on it.
func block(rows []string, w, h int) string {
	out := make([]string, h)
	for i := range out {
		row := ""
		if i < len(rows) {
			row = rows[i]
		}
		out[i] = Pad(Truncate(row, w), w)
	}
	return strings.Join(out, "\n")
}

// lines is s split into rows; empty is none.
func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// widest is the widest of rows, in cells.
func widest(rows []string) int {
	w := 0
	for _, r := range rows {
		w = max(w, Cells(r))
	}
	return w
}
