package theme_test

import (
	"bytes"
	"image/color"
	"math"
	"reflect"
	"strings"
	"testing"

	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// styles is every lipgloss.Style field of Profile in both variants, walked
// rather than listed, so a style added to it is pinned the day it
// exists.
func styles(depth colorprofile.Profile) [][2]any {
	var out [][2]any
	for _, v := range []struct {
		name string
		a    theme.Appearance
	}{{"dark", theme.Appearance{Variant: theme.Dark}}, {"light", theme.Appearance{Variant: theme.Light}}} {
		for _, p := range []struct {
			prefix string
			v      any
		}{{"Profile", theme.DefaultAt(v.a, depth)}} {
			rv := reflect.ValueOf(p.v)
			for i := range rv.NumField() {
				if s, ok := rv.Field(i).Interface().(lipgloss.Style); ok {
					out = append(out, [2]any{p.prefix + "." + v.name + "." + rv.Type().Field(i).Name, s})
				}
			}
		}
	}
	return out
}

// TestEveryStyleIsItsTextAloneWhereNobodyIsWatching: written through
// colorprofile's own writer at NoTTY, which is what NewWriter is for a pipe,
// every style renders its text and nothing else.
func TestEveryStyleIsItsTextAloneWhereNobodyIsWatching(t *testing.T) {
	t.Parallel()
	for _, named := range styles(colorprofile.NoTTY) {
		name, style := named[0].(string), named[1].(lipgloss.Style)
		var buf bytes.Buffer
		if _, err := (&colorprofile.Writer{Forward: &buf, Profile: colorprofile.NoTTY}).WriteString(style.Render("x")); err != nil {
			t.Fatal(err)
		}
		if buf.String() != "x" {
			t.Errorf("%s carries escapes where nobody is watching: %q", name, buf.String())
		}
	}
}

// warningWords are the styles that draw a warning's words.
var warningWords = map[string]bool{"Warn": true, "Modified": true, "BandAct": true}

// TestEveryTreatmentReadsOnADarkGroundAndALightOne is the mid-tone rule: a
// foreground alone must clear 2.5:1 against black and against white, since
// nothing here can ask which ground the terminal has, and a pill's text must
// clear 4.5:1 against its own ground. A warning's words are the exception:
// warning yellow is never text, so they take the warning text of the variant
// they were built for, and are held to 4.5:1 on that variant's ground.
func TestEveryTreatmentReadsOnADarkGroundAndALightOne(t *testing.T) {
	t.Parallel()
	black, white := color.Black, color.White
	unset := lipgloss.NewStyle().GetBackground()
	checked := 0
	for _, named := range styles(colorprofile.TrueColor) {
		name, style := named[0].(string), named[1].(lipgloss.Style)
		fg := style.GetForeground()
		if fg == (lipgloss.NewStyle().GetForeground()) {
			continue
		}
		checked++
		if bg := style.GetBackground(); bg != unset {
			if r := contrast(fg, bg); r < 4.5 {
				t.Errorf("%s: its text is %.2f:1 on its own ground, want 4.5", name, r)
			}
			continue
		}
		if field := name[strings.LastIndex(name, ".")+1:]; warningWords[field] {
			ground := color.Color(black)
			if strings.Contains(name, ".light.") {
				ground = white
			}
			if r := contrast(fg, ground); r < 4.5 {
				t.Errorf("%s: %.2f:1 on its variant's ground, want 4.5", name, r)
			}
			continue
		}
		if r := math.Min(contrast(fg, black), contrast(fg, white)); r < 2.5 {
			t.Errorf("%s: %.2f:1 on the worse of black and white, want 2.5", name, r)
		}
	}
	if checked == 0 {
		t.Fatal("no style carried a colour to measure")
	}
	// A seeded scheme knows its ground, so it is held to the pair it draws:
	// text 4.5:1 on the surface it sits on, a stroke 3:1 as a non-text mark.
	// Faint and the disabled pair are deliberately quiet and not measured.
	for _, c := range schemeCases(t) {
		s := theme.SchemeAt(c.seed, c.variant, colorprofile.TrueColor)
		r := s.Roles
		pairs := []struct {
			name     string
			fg, bg   color.Color
			minRatio float64
		}{
			{"ink on page", r.Ink, r.Page, 4.5},
			{"ink on card", r.Ink, r.Card, 4.5},
			{"muted on card", r.Muted, r.Card, 4.5},
			{"accent text on card", r.AccentText, r.Card, 4.5},
			{"on-accent on accent", r.OnAccent, r.Accent, 4.5},
			{"on-secondary on secondary", r.OnSecondary, r.Secondary, 4.5},
			{"on-snack on snack", r.OnSnack, r.Snack, 4.5},
			{"ink on user bubble", r.Ink, r.UserBubble, 4.5},
			{"positive text on its field", s.Status.Positive.Text, s.Status.Positive.Field, 4.5},
			{"warning text on its field", s.Status.Warning.Text, s.Status.Warning.Field, 4.5},
			{"negative text on its field", s.Status.Negative.Text, s.Status.Negative.Field, 4.5},
			{"info text on its field", s.Status.Info.Text, s.Status.Info.Field, 4.5},
			{"stroke on card", r.Stroke, r.Card, 3},
		}
		for _, p := range pairs {
			if got := contrast(p.fg, p.bg); got < p.minRatio {
				t.Errorf("%s: %s is %.2f:1, want %.1f", c.name, p.name, got, p.minRatio)
			}
		}
	}
}

func contrast(a, b color.Color) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func luminance(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	lin := func(v uint32) float64 {
		s := float64(v) / 0xFFFF
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}
