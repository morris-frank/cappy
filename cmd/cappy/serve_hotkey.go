package main

import (
	"context"
	"errors"
	"log/slog"

	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/transform/dictate/adapter/hotkey"
	dictatedomain "github.com/morris-frank/cappy/internal/transform/dictate/domain"
)

// The desk's hotkeys: each Capture entry's chord is a click on that menu
// entry and nothing more (forwardPresses), so the menu bar being up is what
// says they are bound.
//
// **They are not a surface and not a binding.** A surface advertises what
// cappy can be asked to do and routes it; a chord presses one menu entry.

// pressSource is the half of a hotkey listener this file drives. Declared here,
// beside its consumer: the adapter answers it and the tests replace it.
type pressSource interface {
	Presses() <-chan struct{}
	Run()
	Close() error
}

// serveHotkey binds the stored chords for as long as the daemon is up, and
// returns without taking anything down when it cannot bind them.
//
// A desk with no keyboard to bind is still a desk: a refusal here is one log
// line and notifications run on.
//
// entries is where every chord's press goes: the menu bar, which presses the
// Capture entry drawn with that key as a click would. It is nil where there is
// no menu bar, and then nothing is bound.
func serveHotkey(ctx context.Context, entries chan<- menubar.Key) {
	store, err := newHotkeyStore()
	if err != nil {
		slog.ErrorContext(ctx, "desk: nowhere to read the hotkeys from; the desk is still up", "err", err)
		return
	}
	serveHotkeyWith(ctx, store, openCarbonHotkey, entries)
}

// hotkeyOpener registers one chord. The adapter answers it; the tests replace
// it to see which chord serve asked for.
type hotkeyOpener func(dictatedomain.Chord) (pressSource, error)

func openCarbonHotkey(chord dictatedomain.Chord) (pressSource, error) {
	listener, err := hotkey.Open(chord)
	if err != nil {
		return nil, err
	}
	return listener, nil
}

// serveHotkeyWith registers whatever the store says each target answers to,
// read once here: the store is the single fact, and the board's h is what
// changes it. A chord somebody cleared binds nothing, and one the store cannot
// read binds nothing either rather than the default — a file saying something
// nobody can parse is not a file saying nothing.
func serveHotkeyWith(ctx context.Context, store hotkeyStore, open hotkeyOpener, entries chan<- menubar.Key) {
	if entries == nil {
		return
	}
	for _, target := range dictatedomain.Targets() {
		if keys, chord := bindHotkey(ctx, store, open, target); keys != nil {
			defer func() { _ = keys.Close() }()
			go forwardPresses(ctx, keys.Presses(), menuKey(chord), entries)
		}
	}
	<-ctx.Done()
}

// forwardPresses hands each press to the menu bar as its entry's key. A press
// the menu bar is not there to take is dropped, as a press during a press is.
func forwardPresses(ctx context.Context, presses <-chan struct{}, key menubar.Key, entries chan<- menubar.Key) {
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-presses:
			if !ok {
				return
			}
			select {
			case entries <- key:
			default:
			}
		}
	}
}

// bindHotkey is target's stored chord's listener, running, or nil where it
// bound nothing, said in one log line.
func bindHotkey(ctx context.Context, store hotkeyStore, open hotkeyOpener, target dictatedomain.Target) (pressSource, dictatedomain.Chord) {
	binding, err := store.Binding(target)
	switch {
	case err != nil:
		slog.ErrorContext(ctx, "desk: a stored hotkey could not be read; the desk is still up", "target", target, "err", err)
		return nil, binding.Chord
	case !binding.Bound:
		slog.InfoContext(ctx, "desk: a hotkey is cleared; the desk runs without it", "target", target)
		return nil, binding.Chord
	}
	chord := binding.Chord.String()

	listener, err := open(binding.Chord)
	switch {
	case err == nil:
	case errors.Is(err, hotkey.ErrNoHotkey):
		// Named rather than silent: an
		// operator whose key does nothing needs to be able to tell "mario did
		// not bind it" from "mario bound it and nothing happened".
		slog.InfoContext(ctx, "desk: no hotkey on this desk; the desk runs without it", "target", target, "chord", chord, "err", err)
		return nil, binding.Chord
	default:
		slog.ErrorContext(ctx, "desk: a hotkey did not register; the desk is still up", "target", target, "chord", chord, "err", err)
		return nil, binding.Chord
	}
	go listener.Run()
	slog.InfoContext(ctx, "desk: hotkey bound", "target", target, "chord", chord)
	return listener, binding.Chord
}
