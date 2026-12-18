package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/morris-frank/cappy/internal/platform/theme"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// menuBar holds the calling goroutine, the main thread's, drawing each bar
// and opening the popover on the mode each key names until ctx ends:
// appkit.Run.
type menuBar func(ctx context.Context, bars <-chan menubar.Bar, keys <-chan menubar.Key) error

var menuPoll = 2 * time.Second

// watchDesk serves the desk, and while cappy runs as Cappy.app's executable
// gives the calling goroutine to the menu bar beside it; a menu bar this build
// cannot draw is one log line. The item is no second daemon: it ends with
// serve. A bar is handed over only when it draws differently, so an open
// popover updates as the desk changes and is left alone while it does not.
func watchDesk(ctx context.Context, exe string, bar menuBar, desk func() menubar.Desk, keys <-chan menubar.Key, serve func(context.Context) error) error {
	if !inBundle(exe) {
		return serve(ctx)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	served := make(chan error, 1)
	go func() {
		served <- serve(ctx)
		cancel()
	}()
	bars := make(chan menubar.Bar)
	go func() {
		var last menubar.Bar
		for first := true; ; first = false {
			if b := menubar.For(desk()); first || !sameBar(b, last) {
				select {
				case bars <- b:
					last = b
				case <-ctx.Done():
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(menuPoll):
			}
		}
	}()
	if err := bar(ctx, bars, keys); err != nil {
		slog.InfoContext(ctx, "desk: no menu bar item", "err", err)
	}
	return <-served
}

// sameBar is whether a and b draw alike: the icon's title and mood, the
// hotkeys, and the page as the web view receives it.
func sameBar(a, b menubar.Bar) bool {
	pa, errA := json.Marshal(a.Page)
	pb, errB := json.Marshal(b.Page)
	if errA != nil || errB != nil || a.Title != b.Title || a.Mood != b.Mood || len(a.Hotkeys) != len(b.Hotkeys) {
		return false
	}
	for k, v := range a.Hotkeys {
		if b.Hotkeys[k] != v {
			return false
		}
	}
	return bytes.Equal(pa, pb)
}

// deskMenu is what the popover is drawn from: the active worker and its
// event stream and the team vault.
func deskMenu(w *worker, vault *vaultSaid, copies *vaultCopies, g theme.Glyphs) func() menubar.Desk {
	return func() menubar.Desk {
		d := menubar.Desk{State: menubar.Idle, Worker: w.workers.active().String(), Reach: w.streamReading(), Vault: vault.read(), Glyphs: g, Mascot: deskMascot, Version: version}
		d.Vault.Copies = copies.list(time.Now())
		return d
	}
}
