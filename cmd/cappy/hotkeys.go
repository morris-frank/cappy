package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	dictatedomain "github.com/morris-frank/cappy/internal/transform/dictate/domain"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// hotkeyStore is the one stored fact about which chord each desk target
// answers to: `<data root>/hotkeys.json`, a map from target to chord text. The
// board's h writes it and `serve` reads it once at start, so the form and the
// daemon cannot disagree — they are reading one file. A target absent from it
// is the default chord; one stored as "" is a key somebody cleared.
//
// It is read at start and not watched: a binding changed while the daemon is
// up is registered by the next `serve`, and the form says so rather than
// implying the key moved already.
type hotkeyStore struct{ path string }

func newHotkeyStore() (hotkeyStore, error) {
	path, err := datadir.Path("hotkeys.json")
	if err != nil {
		return hotkeyStore{}, err
	}
	return hotkeyStore{path: path}, nil
}

func (s hotkeyStore) read() (map[dictatedomain.Target]string, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[dictatedomain.Target]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("hotkeys: read %s: %w", s.path, err)
	}
	stored := map[dictatedomain.Target]string{}
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("hotkeys: %s: %w", s.path, err)
	}
	return stored, nil
}

// Binding is what target answers to now.
func (s hotkeyStore) Binding(target dictatedomain.Target) (dictatedomain.Binding, error) {
	stored, err := s.read()
	if err != nil {
		return dictatedomain.Binding{}, err
	}
	return dictatedomain.Resolve(target, stored)
}

// Set stores chord for target, or clears it when chord is nil. It replaces the
// file through atomicfile, so a reader sees the old bindings or the new ones
// and never half of either.
func (s hotkeyStore) Set(target dictatedomain.Target, chord *dictatedomain.Chord) error {
	if !dictatedomain.Bindable(target) {
		return fmt.Errorf("hotkeys: %s cannot be bound to a key", target)
	}
	stored, err := s.read()
	if err != nil {
		return err
	}
	stored[target] = ""
	if chord != nil {
		stored[target] = chord.String()
	}
	data, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("hotkeys: %w", err)
	}
	return atomicfile.Replace(s.path, append(data, '\n'), 0o600)
}

// boardHotkeyBinder is the board's h: the stored bindings, as text. It lists
// domain.Targets and nothing else, so a form can never offer a key that
// starts an agent.
type boardHotkeyBinder struct{ store hotkeyStore }

func (b boardHotkeyBinder) Hotkeys() ([]tui.HotkeyBinding, error) {
	var out []tui.HotkeyBinding
	for _, target := range dictatedomain.Targets() {
		binding, err := b.store.Binding(target)
		if err != nil {
			return nil, err
		}
		row := tui.HotkeyBinding{Target: string(target), Default: binding.Default}
		if binding.Bound {
			row.Chord = binding.Chord.String()
		}
		out = append(out, row)
	}
	return out, nil
}

func (boardHotkeyBinder) ParseHotkey(text string) (string, error) {
	chord, err := dictatedomain.ParseChord(text)
	if err != nil {
		return "", err
	}
	return chord.String(), nil
}

// BindHotkey says the daemon registers it at its next start, because that is
// when serve reads the store: a line implying the key moved already would be
// a claim nothing made true.
func (b boardHotkeyBinder) BindHotkey(target, text string) (string, error) {
	if text == "" {
		if err := b.store.Set(dictatedomain.Target(target), nil); err != nil {
			return "", err
		}
		return target + "'s key cleared — serve binds nothing at its next start", nil
	}
	chord, err := dictatedomain.ParseChord(text)
	if err != nil {
		return "", err
	}
	if err := b.store.Set(dictatedomain.Target(target), &chord); err != nil {
		return "", err
	}
	return target + " is " + chord.String() + " — serve registers it at its next start", nil
}
