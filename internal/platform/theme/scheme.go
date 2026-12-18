package theme

import (
	"errors"
	"fmt"
	"image/color"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/charmbracelet/colorprofile"
)

// A seeded scheme: one colour in, every role derived. This is a port of the
// vault's <vault>/brand/term/2026-09-25 TUI.py, and the
// script is the authority — the
// .swatches files under testdata/theme are its --swatches output verbatim. The
// approach is Material 3's: a seed's hue and chroma build tonal palettes
// (primary, neutral, neutral-variant, four status palettes harmonised toward
// the seed), and each role is a tone picked from one of them. Tones are OKLCH
// lightness rather than M3's HCT.
//
// **For (components.go) is how anything outside this package reaches one**:
// a binary's scheme grows from its brand, so no TUI names a seed.
//
// Each colour is an ink at three depths, as Profile's are: the scheme's own true
// colour, the xterm 256 index nearest it in OKLab (the 16 terminal-defined
// slots excluded, since nobody knows what they look like), and the 0–15 slot
// of its meaning. Never colorprofile's downsample, for the package comment's
// reason.

// Seed is the one colour a scheme is derived from, as an OKLCH hue in degrees
// and a chroma.
type Seed struct {
	Hue, Chroma float64
}

// LimeSeed is the script's default seed, the one its tone table is calibrated
// on. It is hue 130.6 and chroma 0.19 as the script states them, not
// SeedOf("#8EDE3D") — which reads 132.6 and 0.204 — because the calibration is
// what reproduces DESIGN.md.
var LimeSeed = Seed{Hue: 130.6, Chroma: 0.19}

// errSeed is every seed SeedOf cannot read.
var errSeed = errors.New("a seed is six hex digits")

// SeedOf reads a seed from a hex colour, with or without its #.
func SeedOf(hex string) (Seed, error) {
	h := strings.TrimPrefix(hex, "#")
	if len(h) != 6 {
		return Seed{}, fmt.Errorf("%w: %q", errSeed, hex)
	}
	v, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return Seed{}, fmt.Errorf("%w: %q", errSeed, hex)
	}
	_, c, hue := toOKLCH(float64(v>>16)/255, float64(v>>8&0xFF)/255, float64(v&0xFF)/255)
	return Seed{Hue: hue, Chroma: c}, nil
}

// seedOf is binary's seed: its brand, and Lime for a binary nobody chose one
// for — the scheme that claims no tool.
func seedOf(binary string) Seed {
	if hex, ok := BinaryBrand(binary); ok {
		if s, err := SeedOf(hex); err == nil {
			return s
		}
	}
	return LimeSeed
}

// Variant is which ground a scheme is for.
type Variant int

const (
	// Dark is a scheme for a dark ground, the script's default.
	Dark Variant = iota
	// Light is a scheme for a light one.
	Light
)

// Scheme is every colour one seed gives, at one depth.
type Scheme struct {
	Roles  Roles
	Status Statuses
	// Peers are up to three register-A categorical colours, none within 40°
	// of the seed's hue: a peer never shares the subject's.
	Peers []color.Color
	// Context is the neutral-variant mid tone, for what surrounds the subject.
	Context color.Color
}

// Roles are the scheme's named surfaces and inks, the script's ROLES keys.
type Roles struct {
	Page, Card, Line, Rule, Ink, Muted, Faint, Track, Raised, Field color.Color
	Accent, AccentText, OnAccent, Stroke                            color.Color
	Secondary, OnSecondary, DisabledBg, DisabledFg                  color.Color
	Scrim, UserBubble, Snack, OnSnack                               color.Color
}

// Statuses are the four functional triples, harmonised toward the seed.
type Statuses struct {
	Positive, Warning, Negative, Info StatusTriple
}

// StatusTriple is a status's solid colour, the field it is drawn on, and the
// text that reads on that field.
type StatusTriple struct {
	Base, Field, Text color.Color
}

// SchemeAt is seed's scheme for variant, with every ink at depth.
func SchemeAt(seed Seed, variant Variant, depth colorprofile.Profile) Scheme {
	c := seed.Chroma
	pals := [...]palette{
		pP:  {seed.Hue, math.Max(c, 0.04)},
		pPC: {seed.Hue, math.Min(c, 0.05)}, // primary container: a tint
		pPT: {seed.Hue, math.Min(c, 0.10)}, // the seed hue that carries text or a fine rule
		pN:  {seed.Hue, math.Min(c*0.04, 0.007)},
		pNV: {seed.Hue, math.Min(c*0.05, 0.010)},
	}
	hueSlot := ansiHueSlot(seed.Hue)
	role := func(r roleTone) color.Color {
		slot := r.slot
		switch slot {
		case slotSeed:
			slot = hueSlot
		case slotSeedBright:
			slot = hueSlot + 8
		}
		return inkAt(pals[r.pal].tone(r.tone, -1), slot).at(depth)
	}
	t := roleTables[variant]

	var st Statuses
	triples := [...]*StatusTriple{&st.Positive, &st.Warning, &st.Negative, &st.Info}
	for i, s := range statuses {
		base, field, text := s.tones[0], s.tones[1], s.tones[2]
		fieldSlot, textSlot := 7, s.slot
		if variant == Dark {
			field, text = 32, 84
			fieldSlot, textSlot = 0, s.slot+8
		}
		p := palette{harmonise(s.hue, seed.Hue, 0.5, 5), s.chroma} // a small cap: red must stay red
		*triples[i] = StatusTriple{
			Base:  inkAt(p.tone(base, -1), s.slot).at(depth),
			Field: inkAt(p.tone(field, math.Min(s.chroma, 0.03)), fieldSlot).at(depth),
			Text:  inkAt(p.tone(text, math.Min(s.chroma, 0.13)), textSlot).at(depth),
		}
	}

	var peers []color.Color
	for _, p := range peerHues {
		if math.Abs(pyMod(p.hue-seed.Hue+180, 360)-180) > 40 && len(peers) < 3 {
			peers = append(peers, inkAt(palette{p.hue, p.chroma}.tone(67, -1), p.slot).at(depth))
		}
	}

	return Scheme{
		Roles: Roles{
			Page: role(t.page), Card: role(t.card), Line: role(t.line), Rule: role(t.rule),
			Ink: role(t.ink), Muted: role(t.muted), Faint: role(t.faint), Track: role(t.track),
			Raised: role(t.raised), Field: role(t.field),
			Accent: role(t.accent), AccentText: role(t.accentText), OnAccent: role(t.onAccent), Stroke: role(t.stroke),
			Secondary: role(t.secondary), OnSecondary: role(t.onSecondary),
			DisabledBg: role(t.disabledBg), DisabledFg: role(t.disabledFg),
			Scrim: role(t.scrim), UserBubble: role(t.userBubble), Snack: role(t.snack), OnSnack: role(t.onSnack),
		},
		Status:  st,
		Peers:   peers,
		Context: inkAt(pals[pNV].tone(54.5, -1), 8).at(depth),
	}
}

// The palettes a role picks from.
const (
	pP  = iota // primary: the seed at its own chroma
	pPC        // primary container
	pPT        // primary text
	pN         // neutral
	pNV        // neutral variant
)

// A role's 0–15 slot is a fixed one for a neutral — grounds black or white,
// text grey or white by the variant — and the seed's hue for a primary, bright
// where it sits on a dark ground.
const (
	slotSeed       = -1
	slotSeedBright = -2
)

type roleTone struct {
	pal  int
	tone float64
	slot int
}

type roleTable struct {
	page, card, line, rule, ink, muted, faint, track, raised, field roleTone
	accent, accentText, onAccent, stroke                            roleTone
	secondary, onSecondary, disabledBg, disabledFg                  roleTone
	scrim, userBubble, snack, onSnack                               roleTone
}

func rt(pal int, tone float64, slot int) roleTone { return roleTone{pal, tone, slot} }

// roleTables is the script's ROLES: role → palette and tone per variant,
// calibrated on the Lime seed against DESIGN.md, and the slot beside each.
var roleTables = map[Variant]roleTable{
	Light: {
		page: rt(pN, 97.3, 15), card: rt(pN, 100, 15), line: rt(pNV, 85, 7), rule: rt(pN, 92, 7), ink: rt(pN, 30.5, 0),
		muted: rt(pNV, 54.5, 8), faint: rt(pNV, 72.5, 7), track: rt(pN, 90.6, 7), raised: rt(pN, 97.3, 15), field: rt(pN, 30.5, 0),
		accent: rt(pP, 82, slotSeedBright), accentText: rt(pPT, 39, slotSeed), onAccent: rt(pN, 30.5, 0), stroke: rt(pPT, 64, slotSeed),
		secondary: rt(pN, 30.5, 0), onSecondary: rt(pN, 100, 15), disabledBg: rt(pN, 97.3, 15), disabledFg: rt(pNV, 72.5, 7),
		scrim: rt(pN, 83, 7), userBubble: rt(pPC, 97.5, 15), snack: rt(pN, 30.5, 0), onSnack: rt(pN, 100, 15),
	},
	Dark: {
		page: rt(pN, 21, 0), card: rt(pN, 23, 0), line: rt(pNV, 42, 8), rule: rt(pNV, 32, 8), ink: rt(pN, 100, 15),
		muted: rt(pNV, 85, 7), faint: rt(pNV, 54.5, 8), track: rt(pNV, 38, 8), raised: rt(pN, 30.5, 0), field: rt(pNV, 54.5, 8),
		accent: rt(pP, 82, slotSeedBright), accentText: rt(pP, 82, slotSeedBright), onAccent: rt(pN, 30.5, 0), stroke: rt(pP, 82, slotSeedBright),
		secondary: rt(pNV, 42, 8), onSecondary: rt(pN, 100, 15), disabledBg: rt(pN, 30.5, 0), disabledFg: rt(pNV, 54.5, 8),
		scrim: rt(pN, 16, 0), userBubble: rt(pPC, 36, 0), snack: rt(pNV, 42, 8), onSnack: rt(pN, 100, 15),
	},
}

// statuses is the script's STATUS — hue, chroma and light-variant tones (base,
// field, text) read off DESIGN.md's functional triples — in Statuses' order,
// with each one's slot fixed by meaning, so a harmonised warning is still 3.
var statuses = [...]struct {
	hue, chroma float64
	tones       [3]float64
	slot        int
}{
	{127, 0.148, [3]float64{65, 92.5, 38.6}, 2},
	{72, 0.103, [3]float64{64, 94.7, 49.5}, 3},
	{29.5, 0.195, [3]float64{57, 93.6, 36}, 1},
	{216, 0.096, [3]float64{67.7, 92.8, 25}, 6},
}

// peerHues is the script's PEER_HUES in its order — gold, azure, rose, teal,
// ember — each with the slot of its hue.
var peerHues = [...]struct {
	hue, chroma float64
	slot        int
}{
	{72, 0.15, 3}, {247, 0.15, 4}, {339, 0.15, 5}, {175, 0.15, 6}, {25, 0.15, 1},
}

// ansiHueSlot is the 0–7 slot whose hue is nearest h: the OKLCH hues of the
// sRGB primaries and secondaries, which is what those six slots name.
func ansiHueSlot(h float64) int {
	anchors := [...]struct {
		hue  float64
		slot int
	}{{29.2, 1}, {110, 3}, {142.5, 2}, {194.8, 6}, {264.1, 4}, {328.4, 5}}
	best, dist := 0, math.Inf(1)
	for _, a := range anchors {
		if d := math.Abs(pyMod(h-a.hue+180, 360) - 180); d < dist {
			best, dist = a.slot, d
		}
	}
	return best
}

// inkAt is an ink from a scheme's hex, the nearest 256 index and slot.
func inkAt(hex string, slot int) ink {
	return inkOf("#"+hex, nearest256(hex), slot)
}

// nearest256 is the xterm cube or grey step nearest hex in OKLab.
func nearest256(hex string) int {
	v, _ := strconv.ParseUint(hex, 16, 32)
	l0, a0, b0 := toOKLab(float64(v>>16)/255, float64(v>>8&0xFF)/255, float64(v&0xFF)/255)
	best, dist := 16, math.Inf(1)
	for i, c := range xtermOKLab() {
		if d := (c[0]-l0)*(c[0]-l0) + (c[1]-a0)*(c[1]-a0) + (c[2]-b0)*(c[2]-b0); d < dist {
			best, dist = i+16, d
		}
	}
	return best
}

// xtermOKLab is indices 16–255 in OKLab, computed once: converting all 240 on
// every nearest256 was a third of every test binary's CPU that draws a scheme.
var xtermOKLab = sync.OnceValue(func() (lab [240][3]float64) {
	levels := [...]float64{0, 95, 135, 175, 215, 255}
	for i := 16; i < 256; i++ {
		var r, g, b float64
		if i < 232 {
			n := i - 16
			r, g, b = levels[n/36], levels[n/6%6], levels[n%6]
		} else {
			r = float64(8 + 10*(i-232))
			g, b = r, r
		}
		l, a, bb := toOKLab(r/255, g/255, b/255)
		lab[i-16] = [3]float64{l, a, bb}
	}
	return lab
})

// palette is one hue and chroma; tone(t) is the colour at OKLCH lightness
// t/100, at a chroma of its own where c is not negative.
type palette struct{ hue, chroma float64 }

func (p palette) tone(t, c float64) string {
	if c < 0 {
		c = p.chroma
	}
	return oklchHex(t/100, c, p.hue)
}

// harmonise rotates a fixed hue part-way toward the seed, at most capDeg
// degrees — M3's harmonise.
func harmonise(hue, seed, amount, capDeg float64) float64 {
	d := pyMod(seed-hue+180, 360) - 180
	return pyMod(hue+math.Max(-capDeg, math.Min(capDeg, d*amount)), 360)
}

// pyMod is a modulo whose sign follows the divisor, as the script's % does;
// math.Mod follows the dividend.
func pyMod(a, b float64) float64 {
	return a - b*math.Floor(a/b)
}

// The conversions keep the script's arithmetic, math.Pow where it wrote **,
// so the two agree to the byte after rounding.

func linear(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func gamma(c float64) float64 {
	if c <= 0.0031308 {
		return 12.92 * c
	}
	return 1.055*math.Pow(c, 1/2.4) - 0.055
}

func toOKLab(r, g, b float64) (float64, float64, float64) {
	r, g, b = linear(r), linear(g), linear(b)
	l := math.Pow(0.4122214708*r+0.5363325363*g+0.0514459929*b, 1.0/3)
	m := math.Pow(0.2119034982*r+0.6806995451*g+0.1073969566*b, 1.0/3)
	s := math.Pow(0.0883024619*r+0.2817188376*g+0.6299787005*b, 1.0/3)
	return 0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s
}

func toOKLCH(r, g, b float64) (float64, float64, float64) {
	l, a, bb := toOKLab(r, g, b)
	return l, math.Hypot(a, bb), pyMod(math.Atan2(bb, a)*180/math.Pi, 360)
}

func oklchToLinear(l, c, h float64) (float64, float64, float64) {
	a, b := c*math.Cos(h*math.Pi/180), c*math.Sin(h*math.Pi/180)
	ll := (l + 0.3963377774*a + 0.2158037573*b) * (l + 0.3963377774*a + 0.2158037573*b) * (l + 0.3963377774*a + 0.2158037573*b)
	mm := (l - 0.1055613458*a - 0.0638541728*b) * (l - 0.1055613458*a - 0.0638541728*b) * (l - 0.1055613458*a - 0.0638541728*b)
	ss := (l - 0.0894841775*a - 1.2914855480*b) * (l - 0.0894841775*a - 1.2914855480*b) * (l - 0.0894841775*a - 1.2914855480*b)
	return 4.0767416621*ll - 3.3077115913*mm + 0.2309699292*ss,
		-1.2684380046*ll + 2.6097574011*mm - 0.3413193965*ss,
		-0.0041960863*ll - 0.7034186147*mm + 1.7076147010*ss
}

func inGamut(l, c, h float64) bool {
	r, g, b := oklchToLinear(l, c, h)
	for _, v := range [...]float64{r, g, b} {
		if v < -1e-4 || v > 1+1e-4 {
			return false
		}
	}
	return true
}

// oklchHex is the hex for l, c, h, the chroma bisected down until the colour
// fits sRGB.
func oklchHex(l, c, h float64) string {
	if !inGamut(l, c, h) {
		lo, hi := 0.0, c
		for range 24 {
			mid := (lo + hi) / 2
			if inGamut(l, mid, h) {
				lo = mid
			} else {
				hi = mid
			}
		}
		c = lo
	}
	r, g, b := oklchToLinear(l, c, h)
	channel := func(v float64) int {
		// The script's round() is half-to-even.
		return int(math.RoundToEven(clamp01(gamma(clamp01(v))) * 255))
	}
	return fmt.Sprintf("%02X%02X%02X", channel(r), channel(g), channel(b))
}

func clamp01(v float64) float64 { return math.Min(1, math.Max(0, v)) }
