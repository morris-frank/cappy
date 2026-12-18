package app

// Key is a global chord as the hotkey store keeps it: one character and the
// modifiers held with it. The zero Key is none.
type Key struct {
	Char                            rune
	Control, Option, Shift, Command bool
}
