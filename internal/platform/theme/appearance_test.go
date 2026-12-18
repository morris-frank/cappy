package theme

import (
	"errors"
	"image/color"
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// noSystem is a machine with no appearance setting to read.
func noSystem() (Variant, bool) { return 0, false }

// systemSays is a machine whose setting reads v.
func systemSays(v Variant) SystemQuery { return func() (Variant, bool) { return v, true } }

// TestCappyThemeWinsOverWhatTheTerminalWouldSay: the override is the operator
// knowing better than a terminal that answers wrongly, so a query is never
// even sent where it names a variant.
func TestCappyThemeWinsOverWhatTheTerminalWouldSay(t *testing.T) {
	t.Parallel()
	asked := false
	black := func() (color.Color, error) { asked = true; return color.Black, nil }
	system := func() (Variant, bool) { asked = true; return Dark, true }

	for _, tt := range []struct {
		env  string
		want Variant
	}{{"light", Light}, {"dark", Dark}, {" Light ", Light}} {
		got := ResolveAppearance(tt.env, black, system)
		if got.Variant != tt.want || got.Source != Pinned {
			t.Errorf("CAPPY_THEME=%q resolved %+v, want %v pinned", tt.env, got, tt.want)
		}
	}
	if asked {
		t.Error("the terminal or the system was asked although CAPPY_THEME named the variant")
	}

	// A value that names neither — "auto" included — is no override: it falls
	// through to the terminal rather than being guessed at.
	for _, env := range []string{"sepia", "auto", ""} {
		if got := ResolveAppearance(env, func() (color.Color, error) { return color.White, nil }, noSystem); got != (Appearance{Light, Terminal}) {
			t.Errorf("CAPPY_THEME=%q resolved %+v, want the terminal's light answer", env, got)
		}
	}
}

// TestATerminalThatAnswersPicksTheVariantOfItsBackground, whatever the system
// setting says: the ground a line is read on is the terminal's.
func TestATerminalThatAnswersPicksTheVariantOfItsBackground(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		bg   color.Color
		want Variant
	}{{color.White, Light}, {color.Black, Dark}} {
		got := ResolveAppearance("", func() (color.Color, error) { return tt.bg, nil }, systemSays(1-tt.want))
		if got != (Appearance{tt.want, Terminal}) {
			t.Errorf("background %v resolved %+v, want %v from the terminal", tt.bg, got, tt.want)
		}
	}
}

// TestATerminalThatDoesNotAnswerFallsBackToTheSystemSetting: OSC 11 where it
// is answered, else the machine's own light or dark.
func TestATerminalThatDoesNotAnswerFallsBackToTheSystemSetting(t *testing.T) {
	t.Parallel()
	silent := func() (color.Color, error) { return nil, errors.New("timeout") }
	for _, v := range []Variant{Light, Dark} {
		for name, query := range map[string]BackgroundQuery{"timed out": silent, "never asked": nil} {
			if got := ResolveAppearance("", query, systemSays(v)); got != (Appearance{v, System}) {
				t.Errorf("%s with the system at %v resolved %+v", name, v, got)
			}
		}
	}
}

// TestNothingAnsweringIsDarkAndNotMeasured: a query that timed out, or
// answered nothing, on a machine with no setting to read, is the default and
// says it was not measured, so a program that can still ask is free to.
func TestNothingAnsweringIsDarkAndNotMeasured(t *testing.T) {
	t.Parallel()
	for name, query := range map[string]BackgroundQuery{
		"timed out":        func() (color.Color, error) { return nil, errors.New("timeout") },
		"answered nothing": func() (color.Color, error) { return nil, nil },
		"never asked":      nil,
	} {
		got := ResolveAppearance("", query, noSystem)
		if got != (Appearance{Variant: NotMeasured}) || got.Settled() || NotMeasured != Dark {
			t.Errorf("%s resolved %+v, want dark and unsettled", name, got)
		}
	}
	if got := ResolveAppearance("", nil, nil); got != (Appearance{Variant: NotMeasured}) {
		t.Errorf("no system query resolved %+v", got)
	}
}

// TestAPipeIsNeverSentAQuery: the query is an escape sequence, and written
// into a pipe it is bytes in whatever reads the other end.
func TestAPipeIsNeverSentAQuery(t *testing.T) {
	t.Parallel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })

	if TerminalQuery(r, w) != nil {
		t.Error("a pipe was offered a background query")
	}
	if TerminalQuery(os.Stdin, nil) != nil {
		t.Error("a writer that is no file was offered a background query")
	}
}

// follow is Follow for a message the caller knows is an appearance's.
func follow(t *testing.T, a Appearance, msg tea.Msg) Appearance {
	t.Helper()
	got, _, handled := a.Follow(msg)
	if !handled {
		t.Fatalf("%T was not taken as an appearance message", msg)
	}
	return got
}

// TestAnOpenTUIFollowsALiveSwitch: while a program runs, the terminal's
// answer and the system's are read again, and the program redraws when the
// variant moves. The terminal outranks the system once it has answered, and
// CAPPY_THEME outranks both.
func TestAnOpenTUIFollowsALiveSwitch(t *testing.T) {
	t.Parallel()
	a := Appearance{Variant: NotMeasured}

	if a = follow(t, a, systemAnswer{Light, true}); a != (Appearance{Light, System}) {
		t.Fatalf("the system's light answer settled %+v", a)
	}
	if a = follow(t, a, tea.BackgroundColorMsg{Color: color.Black}); a != (Appearance{Dark, Terminal}) {
		t.Fatalf("the terminal's dark answer settled %+v", a)
	}
	if a = follow(t, a, systemAnswer{Light, true}); a != (Appearance{Dark, Terminal}) {
		t.Errorf("the system overrode the terminal's answer: %+v", a)
	}
	if a = follow(t, a, tea.BackgroundColorMsg{Color: color.White}); a != (Appearance{Light, Terminal}) {
		t.Errorf("the terminal switching to light left %+v", a)
	}

	pinned := Appearance{Dark, Pinned}
	for _, msg := range []tea.Msg{tea.BackgroundColorMsg{Color: color.White}, systemAnswer{Light, true}} {
		if got := follow(t, pinned, msg); got != pinned {
			t.Errorf("CAPPY_THEME was overridden by %T to %+v", msg, got)
		}
	}
	if pinned.Watch() != nil {
		t.Error("a pinned appearance is still watched")
	}
	if _, _, handled := a.Follow(tea.KeyPressMsg{}); handled {
		t.Error("a key was taken as an appearance message")
	}
}

// TestAWatchedAppearanceKeepsAsking: the poll's tick asks the terminal and the
// system again and schedules the next tick, so a switch made while the TUI is
// open is seen within one interval; a pinned one stops asking.
func TestAWatchedAppearanceKeepsAsking(t *testing.T) {
	t.Parallel()
	a := Appearance{Light, Terminal}
	if a.Watch() == nil {
		t.Fatal("an unpinned appearance is not watched")
	}
	if _, cmd, _ := a.Follow(appearanceTick{}); cmd == nil {
		t.Error("the poll's tick asked nothing and scheduled nothing")
	}
	if _, cmd, _ := (Appearance{Dark, Pinned}).Follow(appearanceTick{}); cmd != nil {
		t.Error("a pinned appearance kept polling")
	}
}

// TestTheSystemSettingIsReadFromDefaults: macOS stores dark as
// AppleInterfaceStyle=Dark and light as the key's absence, which defaults
// reports by exiting 1; a defaults that never ran is "not consulted".
func TestTheSystemSettingIsReadFromDefaults(t *testing.T) {
	t.Parallel()
	if got := parseSystemAppearance("Dark\n", true); got != (systemAnswer{Dark, true}) {
		t.Errorf("AppleInterfaceStyle=Dark read %+v", got)
	}
	if got := parseSystemAppearance("", true); got != (systemAnswer{Light, true}) {
		t.Errorf("an absent AppleInterfaceStyle read %+v", got)
	}
	if got := parseSystemAppearance("", false); got.ok {
		t.Errorf("a defaults that never ran read %+v", got)
	}
}

func TestAppearanceRoundTripsThroughTheContext(t *testing.T) {
	t.Parallel()
	if got := AppearanceFrom(t.Context()); got != (Appearance{Variant: NotMeasured}) {
		t.Errorf("an empty context carries %+v, want the unmeasured default", got)
	}
	want := Appearance{Light, Terminal}
	if got := AppearanceFrom(WithAppearance(t.Context(), want)); got != want {
		t.Errorf("carried %+v, want %+v", got, want)
	}
}
