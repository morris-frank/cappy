package theme

import (
	"fmt"
	"image/color"
	"math"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
)

// hueAndTone is a colour's OKLCH hue and lightness, what the repository inks
// are derived in.
func hueAndTone(t *testing.T, c color.Color) (hue, tone float64) {
	t.Helper()
	if c == nil {
		t.Fatal("no ink")
	}
	r, g, b, _ := c.RGBA()
	l, _, h := toOKLCH(float64(r>>8)/255, float64(g>>8)/255, float64(b>>8)/255)
	return h, l
}

// TestARepositorysOwnerIsItsScopesInkOrItsOwnDefault: a listed owner is drawn
// in its [[scopes]] ink, the one its headings take, without case; an unlisted
// one in a default derived from its name through this scheme — the same for
// one owner in every call, apart for two owners, in both variants.
func TestARepositorysOwnerIsItsScopesInkOrItsOwnDefault(t *testing.T) {
	t.Parallel()
	scopes := []Scope{{Owner: "Acme", Ink: "accent"}, {Owner: "ada-example", Ink: "peer1"}}
	for _, v := range []Variant{Light, Dark} {
		c := ComponentsAt(LimeSeed, Appearance{Variant: v}, colorprofile.TrueColor).WithScopes(scopes)
		owner := func(name string) color.Color { o, _ := c.repoInks(name); return o.GetForeground() }

		for _, name := range []string{"acme", "ada-example"} {
			if got, want := fmt.Sprint(owner(name)), fmt.Sprint(c.ScopeStyle(name).GetForeground()); got != want {
				t.Errorf("%v: %s's owner is %s, not its scope's %s", v, name, got, want)
			}
		}
		acme, globex := fmt.Sprint(owner("acme")), fmt.Sprint(owner("globex"))
		if acme == globex {
			t.Errorf("%v: two unlisted owners share the default %s", v, acme)
		}
		if acme != fmt.Sprint(owner("ACME")) || acme != fmt.Sprint(owner("acme")) {
			t.Errorf("%v: one unlisted owner drew two inks", v)
		}
		if muted := fmt.Sprint(c.MutedStyle().GetForeground()); acme == muted {
			t.Errorf("%v: an unlisted owner is the muted heading, not an ink of its own", v)
		}
		if _, tone := hueAndTone(t, owner("acme")); (v == Dark) != (tone > 0.6) {
			t.Errorf("%v: the default owner ink's tone %.2f is not legible on this ground", v, tone)
		}
	}
	light, dark := ComponentsAt(LimeSeed, Appearance{Variant: Light}, colorprofile.TrueColor),
		ComponentsAt(LimeSeed, Appearance{Variant: Dark}, colorprofile.TrueColor)
	l, _ := light.repoInks("acme")
	d, _ := dark.repoInks("acme")
	if fmt.Sprint(l.GetForeground()) == fmt.Sprint(d.GetForeground()) {
		t.Error("the default owner ink is one colour on both grounds")
	}
}

// TestARepositorysNameIsHarmonisedFromItsOwner: the name is its owner's hue
// drawn quieter, dark on a light ground and light on a dark one, so a list of
// names reads by owner and the owner still leads.
func TestARepositorysNameIsHarmonisedFromItsOwner(t *testing.T) {
	t.Parallel()
	scopes := []Scope{{Owner: "acme", Ink: "accent"}, {Owner: "ada-example", Ink: "peer1"}}
	for _, v := range []Variant{Light, Dark} {
		c := ComponentsAt(LimeSeed, Appearance{Variant: v}, colorprofile.TrueColor).WithScopes(scopes)
		for _, owner := range []string{"acme", "ada-example", "acme"} {
			o, n := c.repoInks(owner)
			if fmt.Sprint(o.GetForeground()) == fmt.Sprint(n.GetForeground()) {
				t.Errorf("%v: %s's name is its owner's ink", v, owner)
			}
			oh, _ := hueAndTone(t, o.GetForeground())
			nh, tone := hueAndTone(t, n.GetForeground())
			if d := math.Abs(pyMod(nh-oh+180, 360) - 180); d > 15 {
				t.Errorf("%v: %s's name is %.0f° from its owner's hue", v, owner, d)
			}
			if (v == Dark) != (tone > 0.75) || (v == Light) != (tone < 0.45) {
				t.Errorf("%v: %s's name tone %.2f is not the variant's ink", v, owner, tone)
			}
			if !o.GetBold() || n.GetBold() {
				t.Errorf("%v: %s: the owner is not the bold half", v, owner)
			}
		}
	}
}

// TestARepositoryNameIsPlainWhereNoColourIsShown: under NO_COLOR, and at a
// depth with no colour at all, the name is its words and no escape.
func TestARepositoryNameIsPlainWhereNoColourIsShown(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("COLORTERM", "truecolor")
	_, c := For("cappy-worker", Appearance{Variant: Dark})
	if got := c.RepoName("morris-frank/cappy", 40); got != "morris-frank/cappy" {
		t.Errorf("under NO_COLOR the name is %q", got)
	}
	for _, depth := range []colorprofile.Profile{colorprofile.NoTTY, colorprofile.ASCII} {
		c := ComponentsAt(LimeSeed, Appearance{Variant: Light}, depth)
		if got := c.RepoName("ada-example/vault", 40); got != "ada-example/vault" {
			t.Errorf("at %v the name is %q", depth, got)
		}
	}
}

// TestARepositoryNameIsMeasuredInCells: the name is cut to the cells it is
// given, wide runes counted as two, with the owner's ink kept on what is left
// of it; nothing pads it.
func TestARepositoryNameIsMeasuredInCells(t *testing.T) {
	t.Parallel()
	for _, depth := range []colorprofile.Profile{colorprofile.TrueColor, colorprofile.ANSI256, colorprofile.ANSI} {
		c := ComponentsAt(LimeSeed, Appearance{Variant: Dark}, depth)
		for _, tc := range []struct {
			slug  string
			width int
		}{
			{"morris-frank/cappy", 40},
			{"morris-frank/cappy", 10},
			{"morris-frank/cappy", 4},
			{"acme/土壌データ", 9},
			{"acme/土壌データ", 40},
			{"flat", 2},
		} {
			got := c.RepoName(tc.slug, tc.width)
			if want := Truncate(tc.slug, tc.width); ansi.Strip(got) != want {
				t.Errorf("%v: %q at %d draws %q, want %q", depth, tc.slug, tc.width, ansi.Strip(got), want)
			}
			if Cells(got) > tc.width {
				t.Errorf("%v: %q at %d is %d cells", depth, tc.slug, tc.width, Cells(got))
			}
		}
		o, n := c.repoInks("acme")
		if got, want := c.RepoName("acme/mario", 40), o.Render("acme/")+n.Render("mario"); got != want {
			t.Errorf("%v: the name is %q, want the owner's ink then the name's: %q", depth, got, want)
		}
		if got, want := c.RepoNameAlone("acme/mario", 40), n.Render("mario"); got != want {
			t.Errorf("%v: the name alone is %q, want the name's ink: %q", depth, got, want)
		}
		if got, want := c.RepoName("acme/mario", 3), o.Render("ac…"); got != want {
			t.Errorf("%v: a name cut inside its owner lost the owner's ink: %q", depth, got)
		}
	}
}
