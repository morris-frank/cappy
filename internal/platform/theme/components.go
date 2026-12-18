package theme

import (
	"fmt"
	"image/color"
	"io"
	"math"
	"slices"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/paginator"
	"charm.land/bubbles/v2/table"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

// Components are the bubbles a TUI draws with, styled from one seeded scheme
// in the resolved light or dark variant, at one depth. The look is the vault's
// <vault>/brand/ui/2026-09-25 tui_showcase.py —
// its lists, table, textarea and chrome sections. Their tests assert what a
// reader relies on — each fits its width and NO_COLOR or a pipe gets no ANSI —
// rather than pinning bytes.
//
// Every tui package draws from these; style_guard_test.go holds it there.
type Components struct {
	scheme Scheme
	// tint is the selected row's ground: Lime most of the way to the card.
	tint color.Color
	// derived are the showcase's mix()es the controls draw with.
	derived derivedInks
	// glyphs decides a pill's caps; the zero value draws them as words.
	glyphs Glyphs
	// sprout is the spinner's ramp, soil to the stroke.
	sprout []lipgloss.Style
	// scopes are the owners ScopeStyle brands; none brands nobody.
	scopes []Scope
	// seed, variant and depth are what the scheme was derived from, which
	// RepoName derives an unlisted owner's ink and every name's from.
	seed    Seed
	variant Variant
	depth   colorprofile.Profile
}

// SelectionBar is the one selection cursor's mark, drawn in the selected
// row's first cell. It replaces ▸ with reverse video and › with bold; being a
// glyph, it still marks the row with every colour stripped.
const SelectionBar = "▌"

// Cursor is SelectionBar in the accent on no ground, for a cursor with no
// selected row under it to tint.
func (c Components) Cursor() string { return paint(c.scheme.Roles.Accent, nil).Render(SelectionBar) }

// For is what binary's TUI is drawn in: the scheme its brand seeds and the
// components styled from it, in a's variant at the terminal's depth. It is
// the one way a tui package or a composition root reaches a scheme — none
// names a seed, which seed_guard_test.go holds — and binary is the name
// cli.Binary carries, handed down by the composition root.
func For(binary string, a Appearance) (Scheme, Components) {
	return ForAt(binary, a, TerminalProfile())
}

// ForAt is For at a depth somebody chose, which is what a test pins.
func ForAt(binary string, a Appearance, depth colorprofile.Profile) (Scheme, Components) {
	seed := seedOf(binary)
	return SchemeAt(seed, a.Variant, depth), ComponentsAt(seed, a, depth)
}

// ComponentsAt is seed's components for a's variant, every ink at depth.
func ComponentsAt(seed Seed, a Appearance, depth colorprofile.Profile) Components {
	truecolor := SchemeAt(seed, a.Variant, colorprofile.TrueColor).Roles
	// The tint's 0–15 slot is the step off the ground a 16-colour terminal
	// has: bright black on a dark ground, white on a light one.
	slot, cardSlot := 8, 0
	if a.Variant == Light {
		slot, cardSlot = 7, 15
	}
	return Components{
		scheme:  SchemeAt(seed, a.Variant, depth),
		tint:    inkAt(mixHex(truecolor.Accent, truecolor.Card, 0.88), slot).at(depth),
		derived: deriveInks(truecolor, ansiHueSlot(seed.Hue), cardSlot, depth),
		sprout:  sproutRamp(truecolor.Stroke),
		seed:    seed, variant: a.Variant, depth: depth,
	}
}

// Variant is the ground c was styled for.
func (c Components) Variant() Variant { return c.variant }

// WithGlyphs is c drawing a pill's round caps where g is the Nerd Font, and
// parentheses where it is not.
func (c Components) WithGlyphs(g Glyphs) Components {
	c.glyphs = g
	return c
}

// Glyphs is the vocabulary c draws a pill's caps and a line's marks in.
func (c Components) Glyphs() Glyphs { return c.glyphs }

// mixHex is a moved t of the way to b, the showcase's mix().
func mixHex(a, b color.Color, t float64) string {
	ar, ag, ab, _ := a.RGBA()
	br, bg, bb, _ := b.RGBA()
	ch := func(x, y uint32) int {
		fx, fy := float64(x>>8), float64(y>>8)
		return int(math.RoundToEven(fx + (fy-fx)*t))
	}
	return fmt.Sprintf("%02X%02X%02X", ch(ar, br), ch(ag, bg), ch(ab, bb))
}

// selected is row, already its full width, with its first cell replaced by
// the bar and the whole of it on the tint. Every reset inside the row hands
// back to the tint rather than to the terminal's ground — the showcase's
// restore() — or a cell's own ink would end the tint where it ends.
func (c Components) selected(row string) string {
	ground := ansi.Style{}.BackgroundColor(c.tint).String()
	rest := strings.NewReplacer("\x1b[m", "\x1b[m"+ground, "\x1b[0m", "\x1b[0m"+ground).
		Replace(ansi.TruncateLeft(row, 1, ""))
	bar := lipgloss.NewStyle().Foreground(c.scheme.Roles.Accent).Background(c.tint).Render(SelectionBar)
	return bar + ground + rest + "\x1b[m"
}

// SelectedStyles are selected's bar and text as the Styles a Span carries,
// for a selection inside a line rather than a whole row: a picked file among
// a meeting's others. The bar is the accent and the text the ink, both on the
// tint.
func (c Components) SelectedStyles() (bar, text lipgloss.Style) {
	return paint(c.scheme.Roles.Accent, c.tint), paint(c.scheme.Roles.Ink, c.tint)
}

// ListDelegate draws a list row as its title, one line, marked by the one
// selection cursor. It does not highlight a filter's matches.
type ListDelegate struct{ c Components }

// ListDelegate is the delegate List draws with, for a list built elsewhere.
func (c Components) ListDelegate() ListDelegate { return ListDelegate{c} }

// Height is one line per row.
func (ListDelegate) Height() int { return 1 }

// Spacing is none: rows sit on consecutive lines.
func (ListDelegate) Spacing() int { return 0 }

// Update handles nothing; the list's own keys move the cursor.
func (ListDelegate) Update(tea.Msg, *list.Model) tea.Cmd { return nil }

// Render writes item's row, two cells in, at the list's width.
func (d ListDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	title := item.FilterValue()
	if t, ok := item.(list.DefaultItem); ok {
		title = t.Title()
	}
	sel := index == m.Index()
	ink := lipgloss.NewStyle().Foreground(d.c.scheme.Roles.Ink).Bold(sel)
	row := Pad("  "+ink.Render(Truncate(title, max(0, m.Width()-2))), m.Width())
	if sel {
		row = d.c.selected(row)
	}
	_, _ = io.WriteString(w, row)
}

// List is items in a list of width by height: no title, status bar or help of
// its own — the screen's header and shortcut line say those — and a paginator
// as Paginator draws one.
func (c Components) List(items []list.Item, width, height int) list.Model {
	l := list.New(items, c.ListDelegate(), width, height)
	l.SetShowTitle(false)
	l.SetShowStatusBar(false)
	l.SetShowHelp(false)
	// The title bar is where bubbles draws its filter; a screen's own find
	// field narrows a list, so neither takes a line here.
	l.SetFilteringEnabled(false)
	l.SetShowFilter(false)
	c.RestyleList(&l)
	return l
}

// RestyleList draws l, built by List, in c: what a TUI does to a list it
// holds when the appearance it follows moves, keeping the list's rows and
// cursor. The delegate is left alone — one of the TUI's own reads its
// components as it draws.
func (c Components) RestyleList(l *list.Model) {
	r := c.scheme.Roles
	l.Styles.NoItems = lipgloss.NewStyle().Foreground(r.Muted).Italic(true).PaddingLeft(2)
	l.Styles.PaginationStyle = lipgloss.NewStyle().PaddingLeft(2)
	l.Styles.Filter = c.TextInputStyles(FieldFocus)
	l.FilterInput.SetStyles(l.Styles.Filter)
	p := c.Paginator(1, 1)
	l.Paginator.ActiveDot, l.Paginator.InactiveDot = p.ActiveDot, p.InactiveDot
}

// TableStyles are the showcase's table: a muted bold header over a heavy rule,
// cells in ink, and the one selection cursor. A cell's padding is what the bar
// takes the place of, so the columns never move under the cursor.
func (c Components) TableStyles() table.Styles {
	r := c.scheme.Roles
	return table.Styles{
		Header: lipgloss.NewStyle().Foreground(r.Muted).Bold(true).Padding(0, 1).
			Border(lipgloss.Border{Bottom: "━"}, false, false, true, false).BorderForeground(r.Ink),
		Cell:     lipgloss.NewStyle().Foreground(r.Ink).Padding(0, 1),
		Selected: lipgloss.NewStyle().Transform(c.selected),
	}
}

// Table is cols over rows, width cells wide and height lines tall, the header
// included.
func (c Components) Table(cols []table.Column, rows []table.Row, width, height int) table.Model {
	return table.New(table.WithColumns(cols), table.WithRows(rows), table.WithWidth(width), table.WithHeight(height),
		table.WithStyles(c.TableStyles()), table.WithFocused(true))
}

// StaticTable is Table with no row selected: every row in the cell's ink,
// for a table beside the list the selection belongs to. Bubbles always draws
// its cursor's row as Selected, so here Selected is no style at all. The
// height is set after the styles, so the header's rule is counted in it.
func (c Components) StaticTable(cols []table.Column, rows []table.Row, width, height int) table.Model {
	st := c.TableStyles()
	st.Selected = lipgloss.NewStyle()
	t := table.New(table.WithColumns(cols), table.WithRows(rows), table.WithWidth(width), table.WithStyles(st))
	t.SetHeight(height)
	return t
}

// Viewport is a window width cells wide, two of them ScrollView's scrollbar.
func (c Components) Viewport(width, height int) viewport.Model {
	return viewport.New(viewport.WithWidth(max(0, width-2)), viewport.WithHeight(height))
}

// ScrollView is vp's view with a scrollbar beside it: the thumb in the stroke,
// the track a hairline, sized and placed as the showcase's viewport does. A
// window holding everything draws no bar, since nothing is scrolled.
func (c Components) ScrollView(vp viewport.Model) string {
	return c.scrollBar(vp, vp.TotalLineCount(), vp.YOffset())
}

// ScrollWindow is ScrollView over lines scrolled to offset, drawn the same, but
// handing the viewport only the window it shows: SetContentLines measures every
// line it is given, which a long transcript cannot afford once per frame.
func (c Components) ScrollWindow(lines []string, width, height, offset int) string {
	vp := c.Viewport(width, height)
	n := len(lines)
	offset = max(0, min(offset, n-vp.Height()))
	vp.SetContentLines(lines[offset:min(n, offset+vp.Height())])
	return c.scrollBar(vp, n, offset)
}

// scrollBar is vp's view beside a bar placing a window of vp's height at top
// in n lines.
func (c Components) scrollBar(vp viewport.Model, n, top int) string {
	h := vp.Height()
	lines := strings.Split(vp.View(), "\n")
	if n <= h {
		return vp.View()
	}
	thumb := max(1, int(math.RoundToEven(float64(h*h)/float64(n))))
	at := int(math.RoundToEven(float64(top) / float64(max(1, n-h)) * float64(h-thumb)))
	on := lipgloss.NewStyle().Foreground(c.scheme.Roles.Stroke).Render("┃")
	off := lipgloss.NewStyle().Foreground(c.scheme.Roles.Line).Render("│")
	for i := range lines {
		bar := off
		if at <= i && i < at+thumb {
			bar = on
		}
		lines[i] = Pad(lines[i], vp.Width()) + " " + bar
	}
	return strings.Join(lines, "\n")
}

// FieldState is which of the showcase's four a field is drawn in. Bubbles
// knows focus alone: an error or a disabled field is the caller's to say —
// a disabled one is blurred and handed no keys, and an error's words are a
// line beside the field, so the state reads with colour stripped.
type FieldState int

const (
	// FieldNormal is a field at rest.
	FieldNormal FieldState = iota
	// FieldFocus is the field taking keys.
	FieldFocus
	// FieldError is a field holding what cannot be used.
	FieldError
	// FieldDisabled is a field that takes nothing.
	FieldDisabled
)

func (s FieldState) String() string {
	return [...]string{"normal", "focus", "error", "disabled"}[s]
}

// field is a state's edge, ground and text inks. The ground is nil where the
// field sits on whatever is under it.
func (c Components) field(s FieldState) (edge, ground, text color.Color) {
	r, st := c.scheme.Roles, c.scheme.Status
	switch s {
	case FieldFocus:
		return r.Accent, nil, r.Ink
	case FieldError:
		return st.Negative.Base, st.Negative.Field, r.Ink
	case FieldDisabled:
		return r.Line, r.DisabledBg, r.DisabledFg
	default:
		return r.Field, nil, r.Ink
	}
}

// on is style over ground, or style alone where there is none.
func on(style lipgloss.Style, ground color.Color) lipgloss.Style {
	if ground == nil {
		return style
	}
	return style.Background(ground)
}

// TextInputStyles are s's single-line field: a hairline prompt in the edge's
// ink, text in ink, an italic muted placeholder and a steady Lime bar cursor.
func (c Components) TextInputStyles(s FieldState) textinput.Styles {
	edge, _, text := c.field(s)
	state := textinput.StyleState{
		Text:        lipgloss.NewStyle().Foreground(text),
		Placeholder: lipgloss.NewStyle().Foreground(c.scheme.Roles.Muted).Italic(true),
		Suggestion:  lipgloss.NewStyle().Foreground(c.scheme.Roles.Faint),
		Prompt:      lipgloss.NewStyle().Foreground(edge),
	}
	return textinput.Styles{
		Focused: state, Blurred: state,
		Cursor: textinput.CursorStyle{Color: c.scheme.Roles.Accent, Shape: tea.CursorBar},
	}
}

// TextInput is a field of width cells in s, focused where s is FieldFocus.
func (c Components) TextInput(s FieldState, width int) textinput.Model {
	in := textinput.New()
	in.Prompt = "│ "
	in.SetStyles(c.TextInputStyles(s))
	in.SetWidth(max(1, width-lipgloss.Width(in.Prompt)-1))
	if s == FieldFocus {
		in.Focus()
	}
	return in
}

// TextAreaStyles are s's multi-line field inside its box: text on the
// state's ground, with the cursor line drawn like every other. The box is
// TextArea's, not Base's, because bubbles draws Base twice around a
// placeholder.
func (c Components) TextAreaStyles(s FieldState) textarea.Styles {
	_, ground, text := c.field(s)
	plain := on(lipgloss.NewStyle(), ground)
	state := textarea.StyleState{
		Base:             plain,
		Text:             plain.Foreground(text),
		LineNumber:       plain.Foreground(c.scheme.Roles.Faint),
		CursorLineNumber: plain.Foreground(c.scheme.Roles.Muted),
		CursorLine:       plain.Foreground(text),
		EndOfBuffer:      plain.Foreground(c.scheme.Roles.Faint),
		Placeholder:      plain.Foreground(c.scheme.Roles.Muted).Italic(true),
		Prompt:           plain.Foreground(text),
		Selection:        lipgloss.NewStyle().Background(c.tint).Foreground(c.scheme.Roles.Ink),
	}
	return textarea.Styles{
		Focused: state, Blurred: state,
		Cursor: textarea.CursorStyle{Color: c.scheme.Roles.Accent, Shape: tea.CursorBar},
	}
}

// TextArea is a bubbles textarea inside the showcase's rounded box, whose
// edge is the state's ink.
type TextArea struct {
	textarea.Model
	box lipgloss.Style
}

// View is the field in its box.
func (t TextArea) View() string { return t.box.Render(t.Model.View()) }

// Update is the textarea's, keeping the box.
func (t TextArea) Update(msg tea.Msg) (TextArea, tea.Cmd) {
	var cmd tea.Cmd
	t.Model, cmd = t.Model.Update(msg)
	return t, cmd
}

// TextArea is a field of width by height cells, the box included, in s.
func (c Components) TextArea(s FieldState, width, height int) TextArea {
	edge, ground, _ := c.field(s)
	box := on(lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(edge), ground)
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.Prompt = ""
	ta.SetStyles(c.TextAreaStyles(s))
	ta.SetWidth(max(1, width-box.GetHorizontalFrameSize()))
	ta.SetHeight(max(1, height))
	if s == FieldFocus {
		ta.Focus()
	}
	return TextArea{Model: ta, box: box}
}

// Help is the shortcut line and the full help, width cells wide: a key in
// bold ink and what it does in muted, pairs joined by a faint dot, dropped
// from the right where the line would not fit — the showcase's keybar.
func (c Components) Help(width int) help.Model {
	r := c.scheme.Roles
	k := lipgloss.NewStyle().Foreground(r.Ink).Bold(true)
	d := lipgloss.NewStyle().Foreground(r.Muted)
	sep := lipgloss.NewStyle().Foreground(r.Faint)
	h := help.New()
	h.ShortSeparator = " · "
	h.Styles = help.Styles{
		Ellipsis: sep, ShortKey: k, ShortDesc: d, ShortSeparator: sep,
		FullKey: k, FullDesc: d, FullSeparator: sep,
	}
	// Bubbles adds the item that overflows when " …" no longer fits beside
	// what is already drawn, so the width it is told leaves room for one.
	h.SetWidth(max(0, width-2))
	return h
}

// ShortHelp is Help's shortcut line for keys, at most width cells, dropping
// whole pairs from the right and ending on " …" until it fits; zero is no
// limit. Bubbles adds every remaining pair once its " …" no longer fits, so
// the line is measured here rather than trusted to Help's width.
func (c Components) ShortHelp(width int, keys []key.Binding) string {
	h := c.Help(0)
	for n := len(keys); n > 0; n-- {
		line := h.ShortHelpView(keys[:n])
		if n < len(keys) {
			line += " " + h.Styles.Ellipsis.Render(h.Ellipsis)
		}
		if width <= 0 || Cells(line) <= width {
			return line
		}
	}
	return ""
}

// Keys are the bindings every screen shares, and a help.KeyMap over them.
type Keys struct {
	Up, Down, NextTab, PrevTab, Find, Help, Quit key.Binding
}

// CommonKeys are the shared bindings as the board spells them.
var CommonKeys = Keys{
	Up:      key.NewBinding(key.WithKeys("up", "k"), key.WithHelp("↑/k", "up")),
	Down:    key.NewBinding(key.WithKeys("down", "j"), key.WithHelp("↓/j", "down")),
	NextTab: key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "next tab")),
	PrevTab: key.NewBinding(key.WithKeys("shift+tab"), key.WithHelp("shift+tab", "previous tab")),
	Find:    key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "find")),
	Help:    key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
	Quit:    key.NewBinding(key.WithKeys(append([]string{"q"}, quitKeys...)...), key.WithHelp("q", "quit")),
}

// quitKeys quit every full screen from anywhere, a modal or a text field
// included. Esc is not one: it backs out of one thing — a modal, a find, a
// focused pane — and otherwise does nothing, so a reflexive press never ends
// the screen.
var quitKeys = []string{"ctrl+c", "ctrl+q", "ctrl+d"}

// Quits reports whether msg is a key that quits every full screen.
func Quits(msg tea.Msg) bool {
	k, ok := msg.(tea.KeyPressMsg)
	return ok && slices.Contains(quitKeys, k.String())
}

// ShortHelp is the shortcut line's pairs, in the order they are dropped last
// to first.
func (k Keys) ShortHelp() []key.Binding {
	return []key.Binding{k.Up, k.Down, k.NextTab, k.Find, k.Help, k.Quit}
}

// FullHelp is the help overlay's columns: moving, changing tab, and acting.
func (k Keys) FullHelp() [][]key.Binding {
	return [][]key.Binding{{k.Up, k.Down}, {k.NextTab, k.PrevTab}, {k.Find, k.Help, k.Quit}}
}

// Paginator is total items perPage at a time, drawn as dots: the page shown
// in the stroke, the rest faint — a glyph each, so the page still reads with
// colour stripped.
func (c Components) Paginator(perPage, total int) paginator.Model {
	p := paginator.New()
	p.Type = paginator.Dots
	p.PerPage = max(1, perPage)
	p.SetTotalPages(total)
	p.ActiveDot = lipgloss.NewStyle().Foreground(c.scheme.Roles.Stroke).Render("●")
	p.InactiveDot = lipgloss.NewStyle().Foreground(c.scheme.Roles.Faint).Render("○")
	return p
}
