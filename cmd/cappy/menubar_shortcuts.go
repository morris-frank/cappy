package main

import (
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	dictatedomain "github.com/morris-frank/cappy/internal/transform/dictate/domain"
)

// deskShortcuts is the stored chords and where their presses go.
type deskShortcuts struct {
	// keys are the stored chords as the menu draws them, and entries what
	// serveHotkey hands every chord's press to, for the menu bar to
	// press the entry drawn with it.
	keys    map[dictatedomain.Target]menubar.Key
	entries chan menubar.Key
}

// newDeskShortcuts reads the stored chords once, as serve does, for the menu
// to draw beside each Capture entry; a cleared or unreadable one draws none.
func newDeskShortcuts() *deskShortcuts {
	s := &deskShortcuts{
		keys:    map[dictatedomain.Target]menubar.Key{},
		entries: make(chan menubar.Key, 1),
	}
	if store, err := newHotkeyStore(); err == nil {
		for _, target := range dictatedomain.Targets() {
			if b, err := store.Binding(target); err == nil && b.Bound {
				s.keys[target] = menuKey(b.Chord)
			}
		}
	}
	return s
}

func menuKey(c dictatedomain.Chord) menubar.Key {
	return menubar.Key{
		Char:    c.Key,
		Control: c.Mods&dictatedomain.Control != 0,
		Option:  c.Mods&dictatedomain.Option != 0,
		Shift:   c.Mods&dictatedomain.Shift != 0,
		Command: c.Mods&dictatedomain.Command != 0,
	}
}
