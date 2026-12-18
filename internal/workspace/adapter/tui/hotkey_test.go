package tui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// stubBinder stands in for the stored bindings: dictate at its default, and a
// record of every write the board asked for.
type stubBinder struct {
	bindings []HotkeyBinding
	writes   []string
}

func (s *stubBinder) Hotkeys() ([]HotkeyBinding, error) { return s.bindings, nil }

func (s *stubBinder) ParseHotkey(text string) (string, error) {
	if text == "ctrl+opt+cmd+k" {
		return "⌃⌥⌘K", nil
	}
	return "", errors.New("not a chord: " + text)
}

func (s *stubBinder) BindHotkey(target, chord string) (string, error) {
	s.writes = append(s.writes, target+"="+chord)
	return target + " bound — serve registers it at its next start", nil
}

func bindable(binder *stubBinder, width int) *Model {
	if binder.bindings == nil {
		binder.bindings = []HotkeyBinding{{Target: "dictate", Chord: "⌃⌥⌘D", Default: true}}
	}
	return New(stubSource{}, onRepos,
		WithBoard(fixture()),
		WithClock(func() time.Time { return now }),
		WithSize(width, 32),
		WithHotkeyBinder(binder),
	)
}

func TestHListsEveryTargetWithTheChordItHasNow(t *testing.T) {
	t.Parallel()
	m := bindable(&stubBinder{}, 100)

	key(m, "b")

	got := frame(m)
	for _, want := range []string{"dictate", "⌃⌥⌘D (default)", "empty clears"} {
		if !strings.Contains(got, want) {
			t.Errorf("the form does not show %q:\n%s", want, got)
		}
	}
}

func TestOnlyYStoresTheChordAndTheBoardSaysSo(t *testing.T) {
	t.Parallel()
	binder := &stubBinder{}
	m := bindable(binder, 100)

	key(m, "b")
	typeText(m, "ctrl+opt+cmd+k")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if len(binder.writes) != 0 {
		t.Fatal("a chord was stored before the question was answered")
	}
	if got := frame(m); !strings.Contains(got, "bind dictate to ⌃⌥⌘K?") {
		t.Errorf("the question does not name the canonical chord:\n%s", got)
	}

	key(m, "y")

	if len(binder.writes) != 1 || binder.writes[0] != "dictate=⌃⌥⌘K" {
		t.Fatalf("writes = %v, want dictate=⌃⌥⌘K once", binder.writes)
	}
	if m.Declined() || m.hotkeys.open {
		t.Errorf("declined = %v, open = %v; want a stored chord and a closed form", m.Declined(), m.hotkeys.open)
	}
	if got := frame(m); !strings.Contains(got, "serve registers it") {
		t.Errorf("the board never said what it stored:\n%s", got)
	}
}

func TestAnEmptyChordAsksToClearAndYClearsIt(t *testing.T) {
	t.Parallel()
	binder := &stubBinder{}
	m := bindable(binder, 100)

	key(m, "b")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := frame(m); !strings.Contains(got, "clear dictate's key?") {
		t.Errorf("an empty chord did not ask to clear:\n%s", got)
	}
	key(m, "y")

	if len(binder.writes) != 1 || binder.writes[0] != "dictate=" {
		t.Errorf("writes = %v, want dictate cleared once", binder.writes)
	}
}

// Declining stores nothing and is the command's outcome, exit 3 through
// Declined, on the board's last-answer rule.
func TestDecliningABindingStoresNothingAndIsTheCommandsOutcome(t *testing.T) {
	t.Parallel()
	binder := &stubBinder{}
	m := bindable(binder, 100)

	key(m, "b")
	typeText(m, "ctrl+opt+cmd+k")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	key(m, "n")

	if len(binder.writes) != 0 {
		t.Fatalf("a declined chord was stored: %v", binder.writes)
	}
	if !m.Declined() {
		t.Error("declining did not reach the command's outcome")
	}
	if !m.hotkeys.open || m.hotkeys.field.Value() != "ctrl+opt+cmd+k" {
		t.Errorf("declining threw the chord away: %+v", m.hotkeys)
	}
}

func TestAChordThatIsNotOneIsSaidAndNothingIsAsked(t *testing.T) {
	t.Parallel()
	m := bindable(&stubBinder{}, 100)

	key(m, "b")
	typeText(m, "k")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if m.confirming.open() {
		t.Error("the board asked about a chord that does not parse")
	}
	if got := frame(m); !strings.Contains(got, "not a chord") {
		t.Errorf("the refusal was not said:\n%s", got)
	}
}

func TestABoardWithNoBinderOffersNoHotkeyForm(t *testing.T) {
	t.Parallel()
	m := New(stubSource{}, onRepos, WithBoard(fixture()), WithClock(func() time.Time { return now }), WithSize(100, 32))

	key(m, "b")

	if m.hotkeys.open {
		t.Error("H opened a form with nowhere to store a chord")
	}
}

func TestEveryHotkeyFormLineFitsTheTerminalItIsReadingOn(t *testing.T) {
	t.Parallel()
	for _, width := range []int{50, 60, 80} {
		for _, step := range []string{"form", "typed", "question", "refused"} {
			m := bindable(&stubBinder{}, width)
			key(m, "b")
			switch step {
			case "typed":
				typeText(m, strings.Repeat("ctrl+opt+cmd+", 8))
			case "question":
				typeText(m, "ctrl+opt+cmd+k")
				m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			case "refused":
				typeText(m, strings.Repeat("nonsense ", 12))
				m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			}

			for i, line := range strings.Split(strings.TrimRight(frame(m), "\n"), "\n") {
				if got := lipgloss.Width(line); got > width {
					t.Errorf("at %d columns, on the %s, line %d is %d cells wide: %q", width, step, i, got, line)
				}
			}
		}
	}
}
