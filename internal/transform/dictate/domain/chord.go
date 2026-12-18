// Package domain holds what a desk hotkey is: a chord, and the targets one may
// be bound to.
//
// **The bindable targets are an enumeration: the menu bar's Capture entries.** A chord is a press nobody confirms, so whatever it
// reaches is reached with no question asked. Each of these asks for
// words first and saves a task that starts nothing; a
// chord that could launch, dispatch or route would be an agent started by a
// hand brushing a keyboard. Another target is an entry here and a decision
// about what a desk does, not a setting.
package domain

import (
	"errors"
	"fmt"
	"strings"
)

// Target is what a chord is bound to: a Capture entry of the menu bar.
type Target string

const (
	Task       Target = "task"
	SharedTask Target = "shared-task"
)

// Targets is every target a chord may be bound to, in the order a form lists
// them.
func Targets() []Target { return []Target{Task, SharedTask} }

// Bindable reports whether t is one of Targets.
func Bindable(t Target) bool {
	for _, known := range Targets() {
		if t == known {
			return true
		}
	}
	return false
}

// Modifiers is the set of modifier keys a chord holds down.
type Modifiers uint8

const (
	Control Modifiers = 1 << iota
	Option
	Shift
	Command
)

// Chord is a modifier set and one key: an ASCII capital letter or a digit.
// Nothing wider, because every key it may name has to map onto a key code the
// adapter registers, and a chord this type holds must be one the desk can bind.
type Chord struct {
	Mods Modifiers
	Key  rune
}

// defaults is what each target answers to when nothing is stored: ⌃⌥⌘ and the
// entry's initial, a shared task the task's chord with ⇧, as the menu draws it
// as New task's alternate. ⌃⌥⌘ because no application on a Mac claims it.
var defaults = map[Target]Chord{
	Task:       {Mods: Control | Option | Command, Key: 'N'},
	SharedTask: {Mods: Control | Option | Shift | Command, Key: 'N'},
}

// ErrInvalidChord is every reason a chord's text is not a chord.
var ErrInvalidChord = errors.New("not a chord")

// glyphs is the modifier order a macOS menu draws them in.
var glyphs = []struct {
	mod   Modifiers
	glyph string
	words []string
}{
	{Control, "⌃", []string{"ctrl", "control"}},
	{Option, "⌥", []string{"opt", "option", "alt"}},
	{Shift, "⇧", []string{"shift"}},
	{Command, "⌘", []string{"cmd", "command"}},
}

// String is the chord as a macOS operator reads it: ⌃⌥⌘D.
func (c Chord) String() string {
	var b strings.Builder
	for _, g := range glyphs {
		if c.Mods&g.mod != 0 {
			b.WriteString(g.glyph)
		}
	}
	b.WriteRune(c.Key)
	return b.String()
}

// ParseChord reads a chord as typed into a terminal — which cannot deliver ⌘ as
// a keystroke — so both "ctrl+opt+cmd+d" and "⌃⌥⌘D" are the same chord.
//
// It needs ⌃, ⌥ or ⌘ held: a bare key or a shifted one is typing, and binding
// one globally would take a letter away from every application on the desk.
func ParseChord(text string) (Chord, error) {
	s := strings.ToLower(strings.TrimSpace(text))
	var c Chord
	for {
		matched := false
		for _, g := range glyphs {
			if rest, ok := strings.CutPrefix(s, g.glyph); ok {
				c.Mods, s, matched = c.Mods|g.mod, rest, true
			}
			for _, w := range g.words {
				for _, sep := range []string{"+", "-", " "} {
					if rest, ok := strings.CutPrefix(s, w+sep); ok {
						c.Mods, s, matched = c.Mods|g.mod, strings.TrimLeft(rest, " "), true
					}
				}
			}
		}
		if !matched {
			break
		}
	}

	r := []rune(s)
	if len(r) != 1 || ((r[0] < 'a' || r[0] > 'z') && (r[0] < '0' || r[0] > '9')) {
		return Chord{}, fmt.Errorf("%w: %q needs one letter or digit after its modifiers", ErrInvalidChord, text)
	}
	if c.Mods&(Control|Option|Command) == 0 {
		return Chord{}, fmt.Errorf("%w: %q holds none of ⌃ ⌥ ⌘, so it would take a key from every app", ErrInvalidChord, text)
	}
	c.Key = []rune(strings.ToUpper(string(r[0])))[0]
	return c, nil
}

// Binding is what one target answers to. Bound false is a key somebody
// cleared, which is not the same answer as nothing stored: that is Default.
type Binding struct {
	Target  Target
	Chord   Chord
	Bound   bool
	Default bool
}

// Resolve reads one target's stored text into its binding. Absent is the
// default chord; present and empty is cleared; anything else must parse,
// because a stored chord nobody can read is not the same fact as no chord.
func Resolve(t Target, stored map[Target]string) (Binding, error) {
	text, ok := stored[t]
	switch {
	case !ok:
		return Binding{Target: t, Chord: defaults[t], Bound: true, Default: true}, nil
	case text == "":
		return Binding{Target: t}, nil
	}
	c, err := ParseChord(text)
	if err != nil {
		return Binding{}, fmt.Errorf("the stored chord for %s: %w", t, err)
	}
	return Binding{Target: t, Chord: c, Bound: true}, nil
}
