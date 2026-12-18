package theme

import (
	"image/color"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The overlays' regions. A toast is ID'd "toast/<id>", so Hit's Index is the
// toast's own ID and not its place in the stack.
const (
	RegionHover Region = "hover"
	RegionToast Region = "toast"
	RegionScrim Region = "scrim"
	RegionModal Region = "modal"
)

// The overlays' z-order over the screen's layers, lowest first: a toast is
// drawn over a hover-card, and an open modal's scrim over both.
const (
	zHover = 10 + iota
	zToast
	zScrim
	zModal
)

// Overlays are what a screen draws over its Frame: at most one modal, at
// most one hover-card, and a toast stack. **A modal traps keys, a toast and a
// hover-card do not** — Update says which messages reach the screen under
// them. A confirmation is a modal answered by y, and an error a toast. Each
// is drawn on its own opaque ground from the seeded scheme: the modal Raised
// over a Scrim tint of the screen, the hover-card Card, a toast Snack.
type Overlays struct {
	// Modal is a confirm or the ? help; nil is none.
	Modal *Modal
	// Hover is the card anchored to the selected row; nil is none.
	Hover  *HoverCard
	Toasts Toasts
}

// Modal is a centred, bordered box, its title in the top border.
type Modal struct {
	Title, Body string
}

// HoverCard is Body anchored at column X of the frame's row Row: drawn on
// the line below it, flipped above where it would run off the bottom, and
// clamped inside the frame either way.
type HoverCard struct {
	Body   string
	X, Row int
}

// Update folds msg into o and says whether the screen under it should see
// msg too. A toast's expiry is o's alone; a key, a click or a paste stops at
// an open modal, whose owner reads it; everything else passes.
func (o Overlays) Update(msg tea.Msg) (Overlays, bool) {
	switch msg := msg.(type) {
	case ToastExpired:
		o.Toasts = o.Toasts.expire(msg.ID)
		return o, false
	case tea.KeyMsg, tea.MouseMsg, tea.PasteMsg:
		return o, o.Modal == nil
	}
	return o, true
}

// Draw composes o over f: the hover-card, the toasts, then the modal and its
// scrim, so Hit answers the top-most.
func (o Overlays) Draw(c Components, f Frame) Frame {
	r := c.scheme.Roles
	layers := append([]*lipgloss.Layer(nil), f.layers...)
	if o.Hover != nil {
		layers = append(layers, hoverLayer(r, *o.Hover, f))
	}
	layers = append(layers, toastLayers(r, o.Toasts, f)...)
	if o.Modal != nil {
		layers = append(layers, scrimLayer(r, f), modalLayer(r, *o.Modal, f))
	}
	f.layers = layers
	return compose(f)
}

// grounded is s with every cell on bg: a reset inside s hands back to bg
// rather than to the terminal's ground, as Components.selected does.
func grounded(bg color.Color, s string) string {
	ground := ansi.Style{}.BackgroundColor(bg).String()
	return ground + strings.NewReplacer("\x1b[m", "\x1b[m"+ground, "\x1b[0m", "\x1b[0m"+ground).Replace(s) + "\x1b[m"
}

// card is rows padded one cell each side and cut to at most w cells, every
// cell in ink on bg.
func card(rows []string, w int, ink, bg color.Color) (string, int) {
	inner := min(widest(rows), max(0, w-2))
	out := make([]string, len(rows))
	style := lipgloss.NewStyle().Foreground(ink)
	for i, row := range rows {
		out[i] = grounded(bg, " "+style.Render(Pad(Truncate(row, inner), inner))+" ")
	}
	return strings.Join(out, "\n"), inner + 2
}

func hoverLayer(r Roles, h HoverCard, f Frame) *lipgloss.Layer {
	rows := lines(h.Body)
	rows = rows[:min(len(rows), f.height)]
	content, w := card(rows, f.width, r.Ink, r.Card)
	y := h.Row + 1
	if y+len(rows) > f.height {
		y = h.Row - len(rows)
	}
	y = max(0, min(y, f.height-len(rows)))
	x := max(0, min(h.X, f.width-w))
	return lipgloss.NewLayer(content).ID(string(RegionHover)).X(x).Y(y).Z(zHover)
}

// toastLayers stacks the toasts in the content's bottom-right corner, newest
// lowest, so the stack never reaches the header's status slots; a toast the
// content has no row for is not drawn.
func toastLayers(r Roles, t Toasts, f Frame) []*lipgloss.Layer {
	var out []*lipgloss.Layer
	y := f.contentEnd - 1
	for i := len(t.items) - 1; i >= 0 && y >= f.contentTop; i-- {
		toast := t.items[i]
		content, w := card([]string{toast.Text}, f.width, r.OnSnack, r.Snack)
		out = append(out, lipgloss.NewLayer(content).
			ID(string(RegionToast)+"/"+strconv.Itoa(toast.ID)).X(max(0, f.width-w)).Y(y).Z(zToast))
		y--
	}
	return out
}

// scrimLayer is the screen's own text, faint on the scrim, over all of it.
func scrimLayer(r Roles, f Frame) *lipgloss.Layer {
	style := lipgloss.NewStyle().Foreground(r.Faint)
	rows := strings.Split(ansi.Strip(f.View), "\n")
	out := make([]string, f.height)
	for i := range out {
		row := ""
		if i < len(rows) {
			row = rows[i]
		}
		out[i] = grounded(r.Scrim, style.Render(Pad(Truncate(row, f.width), f.width)))
	}
	return lipgloss.NewLayer(strings.Join(out, "\n")).ID(string(RegionScrim)).Z(zScrim)
}

// modalLayer is m centred on f, two cells of scrim at least either side and
// a row above and below, its body cut to fit.
func modalLayer(r Roles, m Modal, f Frame) *lipgloss.Layer {
	body := lines(m.Body)
	inner := min(max(widest(body), Cells(m.Title)+2), max(0, f.width-8))
	body = body[:min(len(body), max(0, f.height-4))]

	edge := lipgloss.NewStyle().Foreground(r.Stroke)
	ink := lipgloss.NewStyle().Foreground(r.Ink)
	title := Truncate(m.Title, max(0, inner-1))
	top := edge.Render("╭─ ") + ink.Bold(true).Render(title) + " " +
		edge.Render(strings.Repeat("─", max(0, inner-Cells(title)-1))+"╮")
	rows := []string{grounded(r.Raised, top)}
	for _, line := range body {
		rows = append(rows, grounded(r.Raised,
			edge.Render("│")+" "+ink.Render(Pad(Truncate(line, inner), inner))+" "+edge.Render("│")))
	}
	rows = append(rows, grounded(r.Raised, edge.Render("╰"+strings.Repeat("─", inner+2)+"╯")))

	w := inner + 4
	x, y := max(0, (f.width-w)/2), max(0, (f.height-len(rows))/2)
	return lipgloss.NewLayer(strings.Join(rows, "\n")).ID(string(RegionModal)).X(x).Y(y).Z(zModal)
}

// Toast is one notice in the stack. Its Text is a fixed sentence the caller
// wrote — "saved", "sync failed" — and **never an error's words**, which name
// paths on this machine or quote a provider; nothing that makes a toast takes
// an error, so one cannot arrive by the type.
type Toast struct {
	ID   int
	Text string
}

// ToastExpired is the tick that dismisses the toast carrying ID, and only it.
type ToastExpired struct{ ID int }

// Toasts is the stack: at most max, the oldest dropped first, each expiring
// ttl after it was pushed.
type Toasts struct {
	items []Toast
	last  int
	max   int
	ttl   time.Duration
}

// NewToasts is an empty stack of at most max toasts, each shown for ttl.
func NewToasts(max int, ttl time.Duration) Toasts {
	return Toasts{max: max, ttl: ttl}
}

// Push adds text as the newest toast, answering its ID and the tick that
// expires it.
func (t Toasts) Push(text string) (Toasts, int, tea.Cmd) {
	t.last++
	id := t.last
	items := append(append([]Toast(nil), t.items...), Toast{ID: id, Text: text})
	t.items = items[max(0, len(items)-t.max):]
	// The timer starts when the command runs, not here, so a test running it
	// in a synctest bubble owns the timer (tui's frame_test.go answers).
	ttl := t.ttl
	return t, id, func() tea.Msg {
		return tea.Tick(ttl, func(time.Time) tea.Msg { return ToastExpired{ID: id} })()
	}
}

// Items is the stack, oldest first.
func (t Toasts) Items() []Toast {
	return append([]Toast(nil), t.items...)
}

func (t Toasts) expire(id int) Toasts {
	var kept []Toast
	for _, toast := range t.items {
		if toast.ID != id {
			kept = append(kept, toast)
		}
	}
	t.items = kept
	return t
}
