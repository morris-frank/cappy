package domain

import (
	"errors"
	"slices"
	"testing"
)

func TestAChordReadsTheSameTypedInWordsOrGlyphs(t *testing.T) {
	for _, text := range []string{"⌃⌥⌘D", "ctrl+opt+cmd+d", "Control-Option-Command-D", "cmd alt ctrl d", " ⌘⌃⌥d "} {
		c, err := ParseChord(text)
		if err != nil {
			t.Errorf("ParseChord(%q): %v", text, err)
			continue
		}
		if c != (Chord{Mods: Control | Option | Command, Key: 'D'}) || c.String() != "⌃⌥⌘D" {
			t.Errorf("ParseChord(%q) = %s, want ⌃⌥⌘D", text, c)
		}
	}
}

func TestAChordThatWouldTakeAKeyFromEveryAppIsRefused(t *testing.T) {
	for _, text := range []string{"d", "shift+d", "ctrl+", "ctrl+dd", "ctrl+é", "ctrl+f1", ""} {
		if _, err := ParseChord(text); !errors.Is(err, ErrInvalidChord) {
			t.Errorf("ParseChord(%q) = %v, want ErrInvalidChord", text, err)
		}
	}
}

func TestNothingStoredIsTheDefaultAndEmptyIsCleared(t *testing.T) {
	got, err := Resolve(Task, nil)
	if err != nil || !got.Bound || !got.Default || got.Chord.String() != "⌃⌥⌘N" {
		t.Errorf("Resolve(nothing stored) = %+v, %v; want the default, bound", got, err)
	}
	got, err = Resolve(Task, map[Target]string{Task: ""})
	if err != nil || got.Bound || got.Default {
		t.Errorf("Resolve(cleared) = %+v, %v; want unbound and not the default", got, err)
	}
	got, err = Resolve(Task, map[Target]string{Task: "⌃⌥⌘K"})
	if err != nil || !got.Bound || got.Default || got.Chord.String() != "⌃⌥⌘K" {
		t.Errorf("Resolve(stored) = %+v, %v; want ⌃⌥⌘K", got, err)
	}
	if _, err := Resolve(Task, map[Target]string{Task: "k"}); err == nil {
		t.Error("a stored chord nobody can read resolved to something")
	}
}

func TestOnlyTheCaptureEntriesAreBindableEachToItsOwnChord(t *testing.T) {
	// A chord is a press nobody confirms: nothing that starts an agent may be
	// one. Another entry here is a decision about what a desk does.
	want := []Target{Task, SharedTask}
	if got := Targets(); !slices.Equal(got, want) {
		t.Errorf("Targets() = %v, want %v", got, want)
	}
	seen := map[Chord]Target{}
	for _, target := range want {
		b, err := Resolve(target, nil)
		if err != nil || !b.Default || b.Chord.Mods&(Control|Option|Command) != Control|Option|Command {
			t.Errorf("%s's default = %+v, %v; want a ⌃⌥⌘ chord", target, b, err)
		}
		if other, dup := seen[b.Chord]; dup {
			t.Errorf("%s and %s share %s", target, other, b.Chord)
		}
		seen[b.Chord] = target
	}
	for _, t2 := range []Target{"dictate-dispatch", "dictate-route", "run", "review"} {
		if Bindable(t2) {
			t.Errorf("%s is bindable", t2)
		}
	}
}
