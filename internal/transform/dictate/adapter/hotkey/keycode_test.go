package hotkey

import (
	"testing"

	"github.com/morris-frank/cappy/internal/transform/dictate/domain"
)

func TestEveryKeyAChordMayNameHasAKeyCode(t *testing.T) {
	// A chord the domain accepts and the adapter cannot register would be a
	// binding the form saved and the desk silently never bound.
	seen := map[uint32]rune{}
	for _, r := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789" {
		code, ok := keyCode(domain.Chord{Mods: domain.Command, Key: r})
		if !ok {
			t.Errorf("%c has no key code", r)
			continue
		}
		if other, dup := seen[code]; dup {
			t.Errorf("%c and %c share key code %#x", r, other, code)
		}
		seen[code] = r
	}
	if code, _ := keyCode(domain.Chord{Mods: domain.Control | domain.Option | domain.Command, Key: 'D'}); code != 0x02 {
		t.Errorf("D's key is %#x, want kVK_ANSI_D", code)
	}
}
