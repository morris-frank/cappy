package theme

import (
	"image/color"

	lipgloss "charm.land/lipgloss/v2"
)

// brands is one brand colour per binary this repository builds, keyed by the
// name cli.Binary already carries, and the one place a binary's colour is
// chosen: its name's ink (BinaryInk), the seed its scheme grows from (For),
// and cappy's mark's brim (MarkColoursOf) all read this table. The estate is
// parallel tools rather than one toolbox wearing one name, and a colleague
// reading a terminal that has both in it is reading two tools: the name is the
// one word on the line that says which, so it is the word worth colouring.
//
// The source is the design system's categorical palette, each value that
// entry's fill
// — mid tone, so it reads on a dark terminal and a light one alike.
// cappy-worker is cat-teal and cappy-corpus cat-ember: every binary draws
// cappy's mark, so the name's ink is what tells the three apart. cappy is
// cat-azure, its brim's: the hat is white, and white is no ink on a
// light terminal. A change of brand is a change to DESIGN.md first and to this
// table second.
//
// A binary nobody has chosen a colour for is drawn unstyled and seeded Lime —
// Brand's rule, for the same reason: a third tool wearing cappy-worker's teal is
// two tools that look like one, and the fallback that claims nothing is the
// only honest one. Adding a binary and choosing its colour is then one review.
//
// Not a hash of the name. A hue computed from the letters would cover a third
// binary for free and would be free to land on the red a failure is already
// spending, or on a colour the wordmark contradicts — an identity is a thing
// somebody picks, not a thing somebody's string lands on.
var brands = map[string]string{
	"cappy-worker": "#00AA8E", // cat-teal
	"cappy-corpus": "#EA6B65", // cat-ember
	"cappy":        "#2998ED", // cat-azure
}

// capWhite is cappy's top hat on a dark ground.
const capWhite = "#E4E6E3"

// BinaryBrand is name's brand colour as hex, and false for a binary nobody chose
// one for.
func BinaryBrand(name string) (string, bool) {
	hex, ok := brands[name]
	return hex, ok
}

// BrandInks are where a page draws the brand itself rather than the scheme
// grown from it: Text, the brand's hue dark enough to read as text and a
// rule on a card; Tint, a ground barely the brand's; and On, the ink that
// reads on the brand's own fill. Not the script's ROLES, whose accent is a
// tone of its own and whose text caps chroma at 0.10: these keep the brand's
// chroma, so cappy's Text and Tint are the corpus design's darker azure and
// pale ground, #1A6FB0 and #E6F3FD, within a few steps of each channel,
// derived rather than copied. Only Text and Tint differ by v.
type BrandInks struct {
	Text, Tint, On color.Color
}

// BrandInksIn is name's BrandInks on v's ground, and false for a binary
// nobody chose a brand for.
func BrandInksIn(name string, v Variant) (BrandInks, bool) {
	hex, ok := brands[name]
	if !ok {
		return BrandInks{}, false
	}
	s, err := SeedOf(hex)
	if err != nil {
		return BrandInks{}, false
	}
	text, tint := palette{s.Hue, min(s.Chroma, 0.13)}.tone(52.5, -1), palette{s.Hue, min(s.Chroma, 0.02)}.tone(95.7, -1)
	if v == Dark {
		text, tint = palette{s.Hue, min(s.Chroma, 0.10)}.tone(82, -1), palette{s.Hue, min(s.Chroma, 0.04)}.tone(30, -1)
	}
	return BrandInks{
		Text: lipgloss.Color("#" + text),
		Tint: lipgloss.Color("#" + tint),
		On:   lipgloss.Color("#" + palette{s.Hue, 0.007}.tone(18, -1)),
	}, true
}

// brandInk is name's brand as an absolute colour — the mark's reason, not an
// ink chosen at three depths: a tool whose 16-colour name is whatever the
// terminal calls blue is not a brand.
func brandInk(name string) (color.Color, bool) {
	hex, ok := brands[name]
	if !ok {
		return nil, false
	}
	return lipgloss.Color(hex), true
}

// BinaryInk is the style name is drawn in wherever cappy names it.
//
// A package-level function rather than a Profile field for Brand's reason: it
// is keyed by a binary rather than named for a meaning, and Profile holds the
// fixed set of styles a command picks from.
func BinaryInk(name string) lipgloss.Style {
	if ink, ok := brandInk(name); ok {
		return lipgloss.NewStyle().Foreground(ink)
	}
	return lipgloss.NewStyle()
}

// MarkColours is what a binary's sprite is drawn in, the still mark and its
// idle loop alike, so no file under cmd/ has to construct a colour to draw its
// own wordmark. The drawing itself — the glyphs and the loop's grammar — stays
// beside each binary's main, because it is what that binary is; the colours
// are here because every colour is.
type MarkColours struct {
	// Palette colours the glyphs it names on the still mark and every frame.
	Palette map[rune]color.Color
	// Default is every other glyph's ink.
	Default color.Color
	// Ramp is the idle loop's one moving glyph, one colour per frame.
	Ramp []color.Color
	// Trail is a second moving glyph's colour per frame, beside Ramp's; nil
	// where there is none.
	Trail []color.Color
	// Accent is a glyph only the idle loop draws; nil where there is none.
	Accent color.Color
	// Compact is the palette of the smaller drawing a header with no room for
	// the mark draws instead, Default inking the rest; nil where there is none.
	Compact map[rune]color.Color
	// Tones is a pixel mark's: each grid byte's colour. Nil for a mark drawn
	// in glyphs.
	Tones map[byte]color.Color
}

// MarkColoursOf is name's sprite colours on a dark ground: MarkColoursIn's
// Dark.
func MarkColoursOf(name string) MarkColours { return MarkColoursIn(name, Dark) }

// MarkColoursIn is name's sprite colours on v's ground, the zero value for a
// binary nobody drew a mark for. Each call builds its own maps and slices, so
// a caller that edits one edits nobody else's. Every value is the platform
// DESIGN.md token named beside it, except where the comment says not, and
// Default is the binary's brand. Only a colour that would vanish into a light
// ground differs by v.
func MarkColoursIn(name string, v Variant) MarkColours {
	if name == "cappy" {
		return cappyMark(v)
	}
	return MarkColours{}
}

// cappyMark is cappy's sprite colours on v's ground.
func cappyMark(v Variant) MarkColours {
	// Not DESIGN.md tokens, save the brim's brand: the vault's
	// brand/icon/cappy.mascot.toml's own palette.
	capInk := lipgloss.Color(capWhite)
	if v == Light {
		// The white cap is no shape on a light page, so it is the cap's
		// own hue and chroma at the light table's stroke tone, where a
		// fine rule on that page is drawn.
		s, _ := SeedOf(capWhite)
		capInk = lipgloss.Color("#" + palette{s.Hue, s.Chroma}.tone(roleTables[Light].stroke.tone, -1))
	}
	return MarkColours{
		Default: lipgloss.Color(brands["cappy"]),
		Tones: map[byte]color.Color{
			'h': lipgloss.Color("#F0EEE1"),       // the eyes
			'm': capInk,                          // the top hat
			's': lipgloss.Color(brands["cappy"]), // the brim
			'k': lipgloss.Color("#29332E"),       // the eyes' rim, obsidian
		},
	}
}
