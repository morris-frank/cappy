package theme

import (
	"fmt"
	"hash/fnv"
	"image/color"
	"math"
	"strconv"
	"strings"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
)

// RepoName draws an owner/repo name — morris-frank/cappy, ada-example/vault — in
// at most width cells: the owner, and the slash after it, in its ink, bold;
// the name in an ink harmonised from the owner's. Every tab that names a
// repository draws it here, so one repository reads in one colour wherever it
// is named. A name with no owner — a flat root's checkout — is the unbranded
// muted ink, as its heading is; a depth with no colour at all, NO_COLOR's, is
// the words alone. The cut is made before the ink, so it never splits an
// escape, and nothing pads the result.
func (c Components) RepoName(slug string, width int) string {
	text := Truncate(slug, width)
	if c.depth < colorprofile.ANSI {
		return text
	}
	owner, _, found := strings.Cut(slug, "/")
	if !found {
		return c.MutedStyle().Render(text)
	}
	o, n := c.repoInks(owner)
	head, tail, cut := strings.Cut(text, "/")
	if !cut {
		return o.Render(text)
	}
	return o.Render(head+"/") + n.Render(tail)
}

// RepoNameAlone is RepoName's name without its owner, for a line with no room
// for owners: still the name's ink, so its owner's hue says whose it is.
func (c Components) RepoNameAlone(slug string, width int) string {
	owner, name, found := strings.Cut(slug, "/")
	if !found {
		return c.RepoName(slug, width)
	}
	text := Truncate(name, width)
	if c.depth < colorprofile.ANSI {
		return text
	}
	_, n := c.repoInks(owner)
	return n.Render(text)
}

// repoInks are owner's style and its repositories' names'. The owner is its
// [[scopes]] ink where one is listed and this scheme can draw it, and
// otherwise one of its own, as GitHub gives an account with no avatar a colour
// hashed from its name: a hue from the owner, turned off the seed's so nobody
// unlisted wears the binary's brand, at a tone this ground reads. The name
// takes the owner's hue at a low chroma and the variant's ink tone, so it
// reads as text and is still the owner's.
func (c Components) repoInks(owner string) (lipgloss.Style, lipgloss.Style) {
	ink, hex, ok := c.scopeInk(owner)
	if !ok {
		h := fnv.New32a()
		_, _ = h.Write([]byte(strings.ToLower(owner)))
		hue := float64(h.Sum32() % 360)
		if math.Abs(pyMod(hue-c.seed.Hue+180, 360)-180) < 40 {
			hue = pyMod(hue+180, 360)
		}
		tone, slot := 50.0, ansiHueSlot(hue)
		if c.variant == Dark {
			tone, slot = 76, slot+8
		}
		hex = palette{hue, 0.13}.tone(tone, -1)
		ink = inkAt(hex, slot).at(c.depth)
	}
	seed, _ := SeedOf(hex)
	tone, slot := 36.0, 0
	if c.variant == Dark {
		tone, slot = 90, 15
	}
	name := inkAt(palette{seed.Hue, 0.04}.tone(tone, -1), slot).at(c.depth)
	return paint(ink, nil).Bold(true), paint(name, nil)
}

// scopeInk is owner's [[scopes]] ink at this depth and in true colour, as
// six hex digits; ok is false for an owner nobody listed, an empty one, and
// an ink this scheme cannot draw — a peer it has too few of, a name it does
// not know.
func (c Components) scopeInk(owner string) (ink color.Color, hex string, ok bool) {
	for _, s := range c.scopes {
		if owner == "" || !strings.EqualFold(owner, s.Owner) {
			continue
		}
		truecolor := SchemeAt(c.seed, c.variant, colorprofile.TrueColor)
		switch name := strings.ToLower(s.Ink); {
		case name == "accent":
			return c.scheme.Roles.AccentText, hexOf(truecolor.Roles.AccentText), true
		case strings.HasPrefix(name, "peer"):
			if n, err := strconv.Atoi(strings.TrimPrefix(name, "peer")); err == nil && n >= 1 && n <= len(c.scheme.Peers) {
				return c.scheme.Peers[n-1], hexOf(truecolor.Peers[n-1]), true
			}
		}
		return nil, "", false
	}
	return nil, "", false
}

// hexOf is a colour's six hex digits.
func hexOf(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("%02X%02X%02X", r>>8, g>>8, b>>8)
}
