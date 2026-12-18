package theme_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// Icons the samples hand in, as a caller holding a resolved Glyphs would.
const (
	iconPlay                          = ""
	iconOK, iconWarn, iconErr, iconIn = "", "", "", ""
)

// controlSample is one control drawn, and which shape it must be.
type controlSample struct {
	name  string
	piece theme.Piece
	pill  bool
}

var (
	statusKinds = []theme.Status{theme.StatusPositive, theme.StatusWarning, theme.StatusNegative, theme.StatusInfo}
	statusIcons = []string{iconOK, iconWarn, iconErr, iconIn}
	states      = []theme.ControlState{theme.ControlNormal, theme.ControlFocus, theme.ControlDisabled}
)

// controlSamples is every badge, button and switch state, in the
// showcase's --only badges,buttons,switch sample data.
func controlSamples(c theme.Components) []controlSample {
	var out []controlSample
	add := func(name string, p theme.Piece, pill bool) {
		out = append(out, controlSample{name: name, piece: p, pill: pill})
	}

	for i, s := range statusKinds {
		add("badge/dot/"+s.String(), c.StatusDot([]string{"QC passed", "Low reads", "Failed", "Sequencing"}[i], s), false)
		add("badge/icon/"+s.String(), c.IconBadge(statusIcons[i], s, theme.FillNone), false)
		add("badge/icon/subtle/"+s.String(), c.IconBadge(statusIcons[i], s, theme.FillSubtle), true)
		add("badge/icon/solid/"+s.String(), c.IconBadge(statusIcons[i], s, theme.FillSolid), true)
	}
	add("badge/counter/alert", c.Counter(3, theme.CounterAlert), true)
	add("badge/counter/alert/capped", c.Counter(1204, theme.CounterAlert), true)
	add("badge/counter/accent", c.Counter(12, theme.CounterAccent), true)
	add("badge/counter/neutral", c.Counter(128, theme.CounterNeutral), true)
	for i, s := range statusKinds {
		add("badge/shield/"+s.String(), c.Shield(
			[]string{"build", "coverage", "tests", "indicators"}[i],
			[]string{"passing", "71%", "3 failed", "beta"}[i], s), true)
	}

	kinds := []theme.ButtonKind{theme.ButtonFilled, theme.ButtonText, theme.ButtonLink}
	tones := []theme.Tone{theme.TonePrimary, theme.ToneSecondary, theme.ToneDanger}
	for _, k := range kinds {
		for _, tone := range tones {
			for _, st := range states {
				name := "button/" + k.String() + "/" + tone.String() + "/" + st.String()
				add(name, c.Button(theme.Button{Label: "Run analysis", Kind: k, Tone: tone, State: st}), false)
				add(name+"/icon", c.Button(theme.Button{Label: "Run", Icon: iconPlay, Kind: k, Tone: tone, State: st}), false)
				add(name+"/icon-only", c.Button(theme.Button{Icon: iconPlay, Kind: k, Tone: tone, State: st}), false)
			}
		}
	}

	for _, on := range []bool{true, false} {
		for _, st := range states {
			add(fmt.Sprintf("switch/%s/%s", map[bool]string{true: "on", false: "off"}[on], st), c.Switch(on, st), true)
			add(fmt.Sprintf("radio/%s/%s", map[bool]string{true: "on", false: "off"}[on], st), c.Radio("the bucket", on, st), false)
		}
	}
	return out
}

func controlsAt(v theme.Variant, depth colorprofile.Profile) theme.Components {
	return theme.ComponentsAt(theme.LimeSeed, theme.Appearance{Variant: v, Source: theme.Terminal}, depth).WithGlyphs(theme.NerdFont())
}

// TestEveryControlReportsItsOwnWidthAndFits: the width a control reports is
// the cells it draws — what a hit layer wrapping it is sized by — it is one
// line, and it fits at 50, 60 and 80 columns.
func TestEveryControlReportsItsOwnWidthAndFits(t *testing.T) {
	t.Parallel()
	for _, v := range variants {
		for _, s := range controlSamples(controlsAt(v, colorprofile.TrueColor)) {
			if strings.Contains(s.piece.View, "\n") {
				t.Errorf("%s/%s is more than one line", variantName(v), s.name)
			}
			if got := theme.Cells(s.piece.View); got != s.piece.Width || got == 0 {
				t.Errorf("%s/%s reports %d cells and draws %d", variantName(v), s.name, s.piece.Width, got)
			}
			for _, w := range []int{50, 60, 80} {
				if s.piece.Width > w {
					t.Errorf("%s/%s at %d: %d cells", variantName(v), s.name, w, s.piece.Width)
				}
			}
		}
	}
}

// TestAControlsWidthIsWhatAScreenHitLayerWraps: a button placed as the
// screen's status badge is hit across exactly the cells it reports.
func TestAControlsWidthIsWhatAScreenHitLayerWraps(t *testing.T) {
	t.Parallel()
	c := controlsAt(theme.Dark, colorprofile.TrueColor)
	btn := c.Button(theme.Button{Label: "Run", Icon: iconPlay, State: theme.ControlFocus})
	const width = 60
	f := theme.Screen{Binary: "cappy-worker", Title: "cappy-worker", Status: []string{btn.View}}.Render(c, width, 12)
	for x := width - btn.Width; x < width; x++ {
		if hit := f.Hit(x, 0); hit.Region != theme.RegionStatus || hit.Index != 0 {
			t.Errorf("cell %d of the button hit %+v", x, hit)
		}
	}
	if hit := f.Hit(width-btn.Width-1, 0); hit.Index == 0 && hit.Region == theme.RegionStatus {
		t.Errorf("the cell left of the button is still the button: %+v", hit)
	}
}

// TestShapeCarriesMeaning: a button is a rectangle and a
// badge or a switch a pill, under the font — and a pill still reads as one
// with the font taken back.
func TestShapeCarriesMeaning(t *testing.T) {
	t.Parallel()
	const left, right = "", ""
	for _, s := range controlSamples(controlsAt(theme.Dark, colorprofile.TrueColor)) {
		plain := ansi.Strip(s.piece.View)
		body := strings.Trim(plain, " ▐▌") // the focus ring is round the shape, not part of it
		rounded := strings.HasPrefix(body, left) && strings.HasSuffix(body, right)
		if s.pill != rounded {
			t.Errorf("%s: pill is %v, drawn %q", s.name, s.pill, plain)
		}
		if !s.pill && strings.ContainsAny(plain, left+right) {
			t.Errorf("%s is not a pill and carries a pill's cap: %q", s.name, plain)
		}
	}
	plain := theme.ComponentsAt(theme.LimeSeed, theme.Appearance{}, colorprofile.TrueColor)
	for _, p := range []theme.Piece{plain.Counter(3, theme.CounterAlert), plain.Switch(true, theme.ControlNormal)} {
		if got := ansi.Strip(p.View); strings.ContainsAny(got, left+right) || !strings.Contains(got, "(") || !strings.Contains(got, ")") {
			t.Errorf("a pill with no font resolved is not drawn in words: %q", got)
		}
	}
}

// TestAStateReadsWithColourStripped: focus and disabled are not colour alone.
// Focus draws a ring, and a switch's knob moves.
func TestAStateReadsWithColourStripped(t *testing.T) {
	t.Parallel()
	c := controlsAt(theme.Light, colorprofile.TrueColor)
	for _, k := range []theme.ButtonKind{theme.ButtonFilled, theme.ButtonText, theme.ButtonLink} {
		normal := ansi.Strip(c.Button(theme.Button{Label: "Save", Kind: k}).View)
		focus := ansi.Strip(c.Button(theme.Button{Label: "Save", Kind: k, State: theme.ControlFocus}).View)
		if normal == focus {
			t.Errorf("%s: focus draws what normal does: %q", k, focus)
		}
	}
	on, off := ansi.Strip(c.Switch(true, theme.ControlNormal).View), ansi.Strip(c.Switch(false, theme.ControlNormal).View)
	if on == off {
		t.Errorf("on and off draw the same: %q", on)
	}
	chosen, other := ansi.Strip(c.Radio("SQLite", true, theme.ControlNormal).View), ansi.Strip(c.Radio("SQLite", false, theme.ControlNormal).View)
	if chosen == other {
		t.Errorf("a chosen radio draws what an unchosen one does: %q", chosen)
	}
	if focus := ansi.Strip(c.Radio("SQLite", false, theme.ControlFocus).View); focus == other {
		t.Errorf("a focused radio draws what a resting one does: %q", focus)
	}
}

// TestNoColorAndAPipeGetNoANSIFromAnyControl writes every control through
// NewWriter into a buffer, which is a pipe, with and without NO_COLOR.
func TestNoColorAndAPipeGetNoANSIFromAnyControl(t *testing.T) {
	for _, noColor := range []string{"", "1"} {
		t.Setenv("NO_COLOR", noColor)
		for _, v := range variants {
			for _, s := range controlSamples(controlsAt(v, colorprofile.TrueColor)) {
				var buf bytes.Buffer
				if _, err := theme.NewWriter(&buf).Write([]byte(s.piece.View)); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(buf.String(), "\x1b") {
					t.Errorf("NO_COLOR=%q %s/%s reached a pipe styled: %q", noColor, variantName(v), s.name, buf.String())
				}
			}
		}
	}
}
