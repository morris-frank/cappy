package theme

import (
	"image/color"
	"strconv"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

// The controls: badges, buttons, the switch and the radio, drawn from the
// seeded scheme in the resolved variant as the vault's
// <vault>/brand/ui/2026-09-25 tui_showcase.py
// draws them under --only badges,buttons,switch. Its button groups — the
// segmented control and the toolbar — are left out until a screen needs one.
//
// **Shape carries meaning**: a button is a rectangle — its ground or its
// edges square — and a badge or a switch a pill, with round caps. A pill
// without the Nerd Font is parenthesised rather than squared, so it still is
// not a button.
//
// Each control is one line and reports its own width, which is what a hit
// layer wrapping it is sized by. An icon is the caller's, from a resolved
// Glyphs: no control constructs one.

// Piece is a control drawn: its one line and the cells it spans.
type Piece struct {
	View  string
	Width int
}

func piece(view string) Piece { return Piece{View: view, Width: Cells(view)} }

// A pill's caps under the font: Powerline's half circles.
const pillLeft, pillRight = "", ""

// derivedInks are the showcase's mix()es, each an ink of its own at depth.
type derivedInks struct {
	// ring is focus: Lime part way to the card.
	ring color.Color
	// sep is the hairline between two unselected segments.
	sep color.Color
	// A disabled switch's track and knob, on and off.
	onTrack, onKnob, offTrack color.Color
}

// cardSlot is the card's 0–15 slot: a half-mix to the card rounds to it at 16
// colours, where the track's own slot would hide the disabled knob.
func deriveInks(tc Roles, hueSlot, cardSlot int, depth colorprofile.Profile) derivedInks {
	return derivedInks{
		ring:     inkAt(mixHex(tc.Accent, tc.Card, 0.45), hueSlot).at(depth),
		sep:      inkAt(mixHex(tc.Muted, tc.Track, 0.5), 8).at(depth),
		onTrack:  inkAt(mixHex(tc.Accent, tc.Card, 0.6), hueSlot).at(depth),
		onKnob:   inkAt(mixHex(tc.OnAccent, tc.Card, 0.5), 8).at(depth),
		offTrack: inkAt(mixHex(tc.Track, tc.Card, 0.5), cardSlot).at(depth),
	}
}

// paint is a style in fg over bg, either nil for none.
func paint(fg, bg color.Color) lipgloss.Style {
	s := lipgloss.NewStyle()
	if fg != nil {
		s = s.Foreground(fg)
	}
	if bg != nil {
		s = s.Background(bg)
	}
	return s
}

// caps is a pill's two ends, each in its own ground's ink.
func (c Components) caps(left, right color.Color) (string, string) {
	l, r := "(", ")"
	if c.glyphs.nerdFont {
		l, r = pillLeft, pillRight
	}
	return paint(left, nil).Render(l), paint(right, nil).Render(r)
}

func (c Components) pill(body string, ground, text color.Color, bold bool) string {
	l, r := c.caps(ground, ground)
	return l + paint(text, ground).Bold(bold).Render(body) + r
}

// ring is s inside the focus ring, or a space either side where unfocused, so
// focusing a control never moves what is beside it.
func (c Components) ring(s string, focus bool) string {
	if focus {
		ring := paint(c.derived.ring, nil)
		return ring.Render("▐") + s + ring.Render("▌")
	}
	return " " + s + " "
}

// Status is which of the four functional triples a badge is drawn in.
type Status int

const (
	StatusPositive Status = iota
	StatusWarning
	StatusNegative
	StatusInfo
)

func (s Status) String() string { return [...]string{"positive", "warning", "negative", "info"}[s] }

func (c Components) triple(s Status) StatusTriple {
	st := c.scheme.Status
	return [...]StatusTriple{st.Positive, st.Warning, st.Negative, st.Info}[s]
}

// StatusDot is label beside a dot in s's colour. The label is ink, since a
// warning is never text and the dot is never the only cue.
func (c Components) StatusDot(label string, s Status) Piece {
	return piece(paint(c.triple(s).Base, nil).Render("●") + " " + paint(c.scheme.Roles.Ink, nil).Render(label))
}

// Fill is how an icon-only badge sits: bare, on its status's field, or on
// its solid colour.
type Fill int

const (
	FillNone Fill = iota
	FillSubtle
	FillSolid
)

// IconBadge is icon in s's colour. Icon-only, so the caller says what it
// means beside it or in a hover-card.
func (c Components) IconBadge(icon string, s Status, f Fill) Piece {
	t := c.triple(s)
	switch f {
	case FillSubtle:
		return piece(c.pill(icon, t.Field, t.Base, true))
	case FillSolid:
		return piece(c.pill(icon, t.Base, c.scheme.Roles.OnSecondary, true))
	default:
		return piece(paint(t.Base, nil).Render(icon))
	}
}

// CounterTone is a counter pill's ground.
type CounterTone int

const (
	// CounterAlert is the negative solid, and caps at 99+.
	CounterAlert CounterTone = iota
	CounterAccent
	CounterNeutral
)

// Counter is n in a pill.
func (c Components) Counter(n int, tone CounterTone) Piece {
	r := c.scheme.Roles
	text := strconv.Itoa(n)
	var ground, ink color.Color
	switch tone {
	case CounterAccent:
		ground, ink = r.Accent, r.OnAccent
	case CounterNeutral:
		ground, ink = r.Track, r.Ink
	default:
		ground, ink = c.scheme.Status.Negative.Base, r.OnSecondary
		if n > 99 {
			text = "99+"
		}
	}
	return piece(c.pill(text, ground, ink, true))
}

// Shield is label on the neutral track and value on s's field, one pill.
func (c Components) Shield(label, value string, s Status) Piece {
	r, t := c.scheme.Roles, c.triple(s)
	l, rc := c.caps(r.Track, t.Field)
	return piece(l + paint(r.Ink, r.Track).Render(label+" ") + paint(t.Text, t.Field).Bold(true).Render(" "+value) + rc)
}

// Count is one of Funnel's rungs: an icon, a number and what it counts.
type Count struct {
	Icon, N, Label string
}

// ButtonKind is how much a button asserts itself.
type ButtonKind int

const (
	ButtonFilled ButtonKind = iota
	// ButtonText is a label with no ground or edge.
	ButtonText
	// ButtonLink is an underlined label: an action that reads as a link.
	ButtonLink
)

func (k ButtonKind) String() string { return [...]string{"filled", "text", "link"}[k] }

// Tone is what a button does.
type Tone int

const (
	TonePrimary Tone = iota
	ToneSecondary
	ToneDanger
)

func (t Tone) String() string { return [...]string{"primary", "secondary", "danger"}[t] }

// ControlState is which of the three a button or a switch is drawn in.
type ControlState int

const (
	ControlNormal ControlState = iota
	// ControlFocus is drawn inside a ring, so it reads with colour stripped.
	ControlFocus
	ControlDisabled
)

func (s ControlState) String() string { return [...]string{"normal", "focus", "disabled"}[s] }

// Button is one button; an empty Label with an Icon is icon-only.
type Button struct {
	Label, Icon string
	Kind        ButtonKind
	Tone        Tone
	State       ControlState
}

// Button draws b.
func (c Components) Button(b Button) Piece {
	r, neg := c.scheme.Roles, c.scheme.Status.Negative.Base
	inner := strings.TrimSpace(b.Icon + " " + b.Label)
	body := " " + inner + " "
	if b.Label != "" {
		body = "  " + inner + "  "
	}
	disabled, focus := b.State == ControlDisabled, b.State == ControlFocus
	// text is the tone's ink wherever a button has no ground of its own.
	text := [...]color.Color{r.AccentText, r.Ink, neg}[b.Tone]
	if disabled {
		text = r.Faint
	}

	switch b.Kind {
	case ButtonText:
		return piece(c.ring(paint(text, nil).Bold(true).Render(body), focus))
	case ButtonLink:
		pad := body[:strings.Index(body, inner)]
		return piece(c.ring(pad+paint(text, nil).Underline(!disabled).Render(inner)+pad, focus))
	default:
		ground := [...]color.Color{r.Accent, r.Secondary, neg}[b.Tone]
		ink := [...]color.Color{r.OnAccent, r.OnSecondary, r.OnSecondary}[b.Tone]
		if disabled {
			ground, ink = r.DisabledBg, r.DisabledFg
		}
		return piece(c.ring(paint(ink, ground).Bold(true).Render(body), focus))
	}
}

// Switch is a pill whose knob sits right when on and left when off, so the
// state reads with colour stripped.
func (c Components) Switch(on bool, s ControlState) Piece {
	r := c.scheme.Roles
	track, knob := r.Track, r.Muted
	if on {
		track, knob = r.Accent, r.OnAccent
	}
	if s == ControlDisabled {
		track, knob = c.derived.offTrack, r.Faint
		if on {
			track, knob = c.derived.onTrack, c.derived.onKnob
		}
	}
	k := paint(knob, track).Bold(true).Render("●")
	gap := paint(nil, track).Render("  ")
	body := k + gap
	if on {
		body = gap + k
	}
	l, rc := c.caps(track, track)
	return piece(c.ring(l+body+rc, s == ControlFocus))
}

// Radio is one option of a radio list: a filled ring where chosen and a
// hollow one where not, beside its label, inside the focus ring where the
// cursor is — so which is chosen and which is focused both read with colour
// stripped. The showcase has none; a list of them is the caller's lines.
func (c Components) Radio(label string, chosen bool, s ControlState) Piece {
	r := c.scheme.Roles
	mark, ink, text := "○", r.Faint, r.Ink
	if chosen {
		mark, ink = "◉", r.Accent
	}
	if s == ControlDisabled {
		ink, text = r.Faint, r.DisabledFg
	}
	return piece(c.ring(paint(ink, nil).Render(mark)+" "+paint(text, nil).Render(label), s == ControlFocus))
}
