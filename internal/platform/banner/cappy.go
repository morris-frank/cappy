package banner

import "github.com/morris-frank/cappy/internal/platform/theme"

// CappyFrames is the vault's brand/icon/cappy.mascot.toml, its "glance-small"
// version: the top hat in a side-glance, crown bulging back-left, two
// overlapping eyes on the front-right (obsidian rim, bone sclera), brim
// underneath, a pixel grid drawn in half blocks. Its three frames are the
// glance, a blink, and a lid dropped half-way; its tones are
// theme.MarkColoursOf("cappy")'s. Every binary draws it: cappy is the one
// mascot, and the worker and the corpus have no mark of their own.
var CappyFrames = [][]string{
	{"...mmmmmm.......", ".mmmmmmkkk......", "mmmmmmkhhhkkkk..", "mmmmmmkhkhkhhhk.", "mmmmmmkhhhkhkhk.", "mmmmmmmkkkkhhhk.", "ssmmmmmmmmmkkkmm", "...sssssssssssss"},
	{"...mmmmmm.......", ".mmmmmmkkk......", "mmmmmmkmmmkkkk..", "mmmmmmkmmmkmmmk.", "mmmmmmkmmmkmmmk.", "mmmmmmmkkkkmmmk.", "ssmmmmmmmmmkkkmm", "...sssssssssssss"},
	{"...mmmmmm.......", ".mmmmmmkkk......", "mmmmmmkmmmkkkk..", "mmmmmmkhkhkmmmk.", "mmmmmmkhhhkhkhk.", "mmmmmmmkkkkhhhk.", "ssmmmmmmmmmkkkmm", "...sssssssssssss"},
}

// Cappy is the command banner's mark: the glance, still, because a banner is
// a line a person scrolls past.
var Cappy = func() Mask {
	tones := theme.MarkColoursOf("cappy").Tones
	return Mask{
		Rows: CappyFrames[0], Highlight: tones['h'], Mid: tones['m'], Shadow: tones['s'], Outline: tones['k'],
		LightMid: theme.MarkColoursIn("cappy", theme.Light).Tones['m'],
	}
}()
