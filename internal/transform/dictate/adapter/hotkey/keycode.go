package hotkey

import "github.com/morris-frank/cappy/internal/transform/dictate/domain"

// keyCodes is Carbon's kVK_ANSI_* for every key a domain.Chord may name, from
// HIToolbox's Events.h. It is untagged so the Linux runner tests it: the cgo
// file that spends it is never compiled there. A key code names a position on
// an ANSI keyboard, not a letter, which is what Carbon registers.
var keyCodes = map[rune]uint32{
	'A': 0x00, 'S': 0x01, 'D': 0x02, 'F': 0x03, 'H': 0x04, 'G': 0x05,
	'Z': 0x06, 'X': 0x07, 'C': 0x08, 'V': 0x09, 'B': 0x0B, 'Q': 0x0C,
	'W': 0x0D, 'E': 0x0E, 'R': 0x0F, 'Y': 0x10, 'T': 0x11, '1': 0x12,
	'2': 0x13, '3': 0x14, '4': 0x15, '6': 0x16, '5': 0x17, '9': 0x19,
	'7': 0x1A, '8': 0x1C, '0': 0x1D, 'O': 0x1F, 'U': 0x20, 'I': 0x22,
	'P': 0x23, 'L': 0x25, 'J': 0x26, 'K': 0x28, 'N': 0x2D, 'M': 0x2E,
}

// keyCode is the Carbon key code for c's key.
func keyCode(c domain.Chord) (uint32, bool) {
	code, ok := keyCodes[c.Key]
	return code, ok
}
