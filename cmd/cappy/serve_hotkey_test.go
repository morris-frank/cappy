package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	dictatedomain "github.com/morris-frank/cappy/internal/transform/dictate/domain"
)

// fakePresses is the listener the adapter is on the other side of, so the
// tests need no Carbon.
type fakePresses struct {
	ch     chan struct{}
	closed bool
}

func (f *fakePresses) Presses() <-chan struct{} { return f.ch }
func (f *fakePresses) Run()                     {}
func (f *fakePresses) Close() error             { f.closed = true; return nil }

// capturedLog points the default logger at a buffer for the duration of a test.
func capturedLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

func TestTheHotkeyOffersNoOperationOfItsOwn(t *testing.T) {
	// The rule this whole file is built on: a press clicks a menu entry and
	// nothing else. A row of its own would put one capability in
	// two places and make Conformance right about a verb nobody can type — and
	// there is no surface to bind it to, because a key is not a surface.
	for _, op := range console.Default().Operations() {
		if strings.Contains(op.Name, "hotkey") || strings.Contains(op.Name, "dictation") {
			t.Errorf("the catalogue names %q; the hotkey offers nothing of its own", op.Name)
		}
	}
}

// openedChords is the opener serve is handed in place of Carbon: it records the
// chord it was asked to register and answers with a listener that never fires.
func openedChords(asked *[]string) hotkeyOpener {
	return func(c dictatedomain.Chord) (pressSource, error) {
		*asked = append(*asked, c.String())
		return &fakePresses{ch: make(chan struct{})}, nil
	}
}

func serveOnce(t *testing.T, store hotkeyStore) []string {
	t.Helper()
	var asked []string
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	serveHotkeyWith(ctx, store, openedChords(&asked), make(chan menubar.Key, 1))
	return asked
}

func TestServeRegistersTheStoredChord(t *testing.T) {
	// The store is the one fact: what the board's h wrote is what serve binds.
	t.Setenv(datadir.EnvRoot, t.TempDir())
	capturedLog(t)
	store, err := newHotkeyStore()
	if err != nil {
		t.Fatal(err)
	}
	k, _ := dictatedomain.ParseChord("ctrl+opt+cmd+k")
	if err := store.Set(dictatedomain.Task, &k); err != nil {
		t.Fatalf("Set: %v", err)
	}

	if got := serveOnce(t, store); len(got) != len(dictatedomain.Targets()) || got[0] != "⌃⌥⌘K" {
		t.Errorf("serve registered %v, want the stored ⌃⌥⌘K", got)
	}
}

func TestServeRegistersTheDefaultWhenNothingIsStored(t *testing.T) {
	t.Setenv(datadir.EnvRoot, t.TempDir())
	capturedLog(t)
	store, _ := newHotkeyStore()

	want := []string{"⌃⌥⌘N", "⌃⌥⇧⌘N"}
	if got := serveOnce(t, store); !slices.Equal(got, want) {
		t.Errorf("serve registered %v, want %v", got, want)
	}
}

func TestServeBindsNothingWithoutAMenuBar(t *testing.T) {
	// Every chord is a click on a menu entry, so the menu bar being up is
	// what says they are bound: with none, none is.
	t.Setenv(datadir.EnvRoot, t.TempDir())
	capturedLog(t)
	store, _ := newHotkeyStore()
	var asked []string
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	serveHotkeyWith(ctx, store, openedChords(&asked), nil)
	if len(asked) != 0 {
		t.Errorf("serve registered %v with no menu bar", asked)
	}
}

func TestAnEntrysChordPressesItsMenuKey(t *testing.T) {
	presses, entries := make(chan struct{}), make(chan menubar.Key, 1)
	key := menuKey(dictatedomain.Chord{Mods: dictatedomain.Control | dictatedomain.Option | dictatedomain.Command, Key: 'N'})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go forwardPresses(ctx, presses, key, entries)
	presses <- struct{}{}
	if got := <-entries; got != key {
		t.Errorf("pressed %+v, want %+v", got, key)
	}
}

func TestServeBindsNothingForAClearedOrUnreadableChord(t *testing.T) {
	root := t.TempDir()
	t.Setenv(datadir.EnvRoot, root)
	log := capturedLog(t)
	store, _ := newHotkeyStore()
	if err := store.Set(dictatedomain.Task, nil); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got := serveOnce(t, store); slices.Contains(got, "⌃⌥⌘N") {
		t.Errorf("a cleared key registered %v", got)
	}
	if !strings.Contains(log.String(), "cleared") {
		t.Errorf("log = %q, want the cleared key said", log.String())
	}

	// A stored chord nobody can read is not the default: it binds nothing.
	if err := os.WriteFile(filepath.Join(root, "hotkeys.json"), []byte(`{"task":"k"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := serveOnce(t, store); slices.Contains(got, "⌃⌥⌘N") {
		t.Errorf("an unreadable chord registered %v", got)
	}
}

var storedChord = dictatedomain.Chord{Mods: dictatedomain.Control | dictatedomain.Option | dictatedomain.Command, Key: 'E'}

func TestSettingAChordKeepsTheOtherTargetsAndOnlyBindableOnesAreStored(t *testing.T) {
	root := t.TempDir()
	t.Setenv(datadir.EnvRoot, root)
	store, _ := newHotkeyStore()

	if err := store.Set("dictate-dispatch", &storedChord); err == nil {
		t.Error("a chord was stored for a target that could start an agent")
	}
	if err := store.Set(dictatedomain.Task, &storedChord); err != nil {
		t.Fatalf("Set: %v", err)
	}
	b, err := store.Binding(dictatedomain.Task)
	if err != nil || !b.Bound || b.Default || b.Chord != storedChord {
		t.Errorf("Binding = %+v, %v; want the stored chord, not the default", b, err)
	}
	if info, err := os.Stat(filepath.Join(root, "hotkeys.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("hotkeys.json = %v, %v; want it written 0600", info, err)
	}
}

func TestTheBoardsKeyFormWritesWhatServeRegisters(t *testing.T) {
	// The form and the daemon cannot disagree because they read one store.
	t.Setenv(datadir.EnvRoot, t.TempDir())
	capturedLog(t)
	store, _ := newHotkeyStore()
	binder := boardHotkeyBinder{store: store}

	rows, err := binder.Hotkeys()
	if err != nil || len(rows) != len(dictatedomain.Targets()) || rows[0].Target != "task" || rows[0].Chord != "⌃⌥⌘N" || !rows[0].Default {
		t.Fatalf("Hotkeys() = %+v, %v; want every target, task first at its default", rows, err)
	}
	if _, err := binder.BindHotkey("task", "ctrl+shift+cmd+9"); err != nil {
		t.Fatalf("BindHotkey: %v", err)
	}
	if got := serveOnce(t, store); len(got) == 0 || got[0] != "⌃⇧⌘9" {
		t.Errorf("serve registered %v, want what the form stored", got)
	}
	if _, err := binder.BindHotkey("task", ""); err != nil {
		t.Fatalf("BindHotkey(clear): %v", err)
	}
	if rows, _ := binder.Hotkeys(); rows[0].Chord != "" || rows[0].Default {
		t.Errorf("after clearing, Hotkeys() = %+v, want task unbound", rows)
	}
}
