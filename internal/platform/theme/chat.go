package theme

import (
	"image/color"
	"strconv"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Chat: message bubbles, the shimmer and tool steps, drawn from the seeded
// scheme as the vault's <vault>/brand/term/2026-09-25 TUI.py draws them under
// --only bubbles,markers. Anything that moves takes the frame as tick, so a
// caller's clock drives it and a test can step it. Each still says what it is
// with colour stripped: whose bubble by its side, a failed step by a mark of
// its own.
//
// Left out on purpose, because nothing cappy runs produces them: the
// showcase's read receipt, response icons, quote, citation, tool chip, typing
// dots, failed send, collapsible thought and streaming cursor. A chat surface
// that can report one is what brings it back.

// Speaker is who a message is from, which decides its ground and its side.
type Speaker int

const (
	// FromAssistant is mario: a raised bubble on the left.
	FromAssistant Speaker = iota
	// FromUser is the person: a bubble in the seed's tint on the right.
	FromUser
)

// Message is one bubble's sender, time and prose. Markdown reads Text as
// markdown, drawn by glamour in the scheme's inks, rather than as plain words.
type Message struct {
	From     Speaker
	Name, At string
	Text     string
	Markdown bool
}

// maxBubble is the widest a bubble grows, whatever it is handed: past it a
// line is too long to read.
const maxBubble = 60

// bubble is lines of plain text on ground, wrapped to fit w cells: half a cell
// of ground above and below, since a filled cell cannot round its corners.
func (c Components) bubble(text string, ground color.Color, w int) []string {
	return c.framed(wrapped(text, max(1, min(w, maxBubble)-4)), ground, true)
}

// framed is lines in a bubble on ground, inked here where ink says so and
// already inked where it does not.
func (c Components) framed(lines []string, ground color.Color, ink bool) []string {
	inner := 0
	for _, l := range lines {
		inner = max(inner, Cells(l))
	}
	outer := inner + 4
	text, fill := paint(c.scheme.Roles.Ink, ground), paint(nil, ground)
	out := []string{paint(ground, nil).Render(strings.Repeat("▄", outer))}
	for _, l := range lines {
		pad := fill.Render(strings.Repeat(" ", outer-2-Cells(l)))
		if ink {
			l = text.Render(l)
		}
		out = append(out, fill.Render("  ")+l+pad)
	}
	return append(out, paint(ground, nil).Render(strings.Repeat("▀", outer)))
}

// rightOf is each line pushed against the right of w cells.
func rightOf(lines []string, w int) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.Repeat(" ", max(0, w-Cells(l))) + l
	}
	return out
}

// Bubble is m in at most w cells: its sender bold beside the faint time, then
// the bubble. The user's sits on the right in the seed's tint, the time
// before the name; cappy's on the left, raised.
func (c Components) Bubble(m Message, w int) []string {
	r := c.scheme.Roles
	name, at := paint(r.Ink, nil).Bold(true).Render(Truncate(m.Name, max(0, w-Cells(m.At)-1))), ""
	if m.At != "" {
		at = paint(r.Faint, nil).Render(m.At)
	}
	ground := r.Raised
	if m.From == FromUser {
		ground = r.UserBubble
	}
	body := c.bubble(m.Text, ground, w)
	if m.Markdown {
		body = c.framed(c.markdown(m.Text, ground, max(1, min(w, maxBubble)-4)), ground, false)
	}
	if m.From == FromUser {
		return rightOf(append([]string{strings.TrimLeft(at+" "+name, " ")}, body...), w)
	}
	return append([]string{strings.TrimRight(name+" "+at, " ")}, body...)
}

// Shimmer is label with a highlight travelling across it: ink where it is,
// half-way to muted either side, both bold, muted beyond.
func (c Components) Shimmer(label string, tick int) Piece {
	r := c.scheme.Roles
	word := []rune(label)
	p := ((tick%(len(word)+4))+len(word)+4)%(len(word)+4) - 2
	var b strings.Builder
	for i, ch := range word {
		ink, near := r.Muted, false
		switch i - p {
		case 0:
			ink, near = r.Ink, true
		case -1, 1:
			ink, near = c.halfway(r.Ink, r.Muted), true
		}
		b.WriteString(paint(ink, nil).Bold(near).Render(string(ch)))
	}
	return piece(b.String())
}

// halfway is the ink between a and b at the depth they were resolved at: the
// mix in true colour, its nearest step in 256, and b where there are only 16.
func (c Components) halfway(a, b color.Color) color.Color {
	hex := mixHex(a, b, 0.5)
	switch a.(type) {
	case ansi.BasicColor:
		return b
	case ansi.IndexedColor:
		return lipgloss.Color(strconv.Itoa(nearest256(hex)))
	default:
		return lipgloss.Color("#" + hex)
	}
}

// StepState is where a tool step is.
type StepState int

const (
	// StepRunning is a step still going: the sprout.
	StepRunning StepState = iota
	// StepDone is a step that returned: a dot in the positive ink.
	StepDone
	// StepFailed is a step that did not: a cross in the negative ink, and its
	// result in it too.
	StepFailed
	// StepCalled is a step whose outcome nobody recorded, as in a transcript,
	// which holds the call and not what it returned: a dot in the muted ink,
	// claiming neither the positive nor the negative one.
	StepCalled
)

// ToolStep is one tool call an agent made: the verb, what it acted on, and
// what came back.
type ToolStep struct {
	Verb, Target, Result string
	State                StepState
}

// ToolStep is s in at most w cells: its mark, the verb bold and the target
// muted, then its result hanging from a faint elbow where there is one.
func (c Components) ToolStep(s ToolStep, tick, w int) []string {
	r, st := c.scheme.Roles, c.scheme.Status
	var mark string
	result := r.Muted
	switch s.State {
	case StepDone:
		mark = paint(st.Positive.Base, nil).Render("⏺")
	case StepFailed:
		mark, result = paint(st.Negative.Base, nil).Render("✕"), st.Negative.Base
	case StepCalled:
		mark = paint(r.Muted, nil).Render("⏺")
	default:
		mark = c.Sprout(tick)
	}
	verb := Truncate(s.Verb, max(0, w-2))
	line := mark + " " + paint(r.Ink, nil).Bold(true).Render(verb)
	if room := w - 3 - Cells(verb); s.Target != "" && room > 0 {
		line += " " + paint(r.Muted, nil).Render(Truncate(s.Target, room))
	}
	out := []string{line}
	if s.Result != "" {
		out = append(out, paint(r.Faint, nil).Render("  ⎿ ")+paint(result, nil).Render(Truncate(s.Result, max(0, w-4))))
	}
	return out
}
