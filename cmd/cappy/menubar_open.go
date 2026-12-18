package main

import (
	"context"
	"log/slog"
	"os"

	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// deskOpens is what the menu bar's Open entry presses, this cappy's `launch`
// in a pane the focus adapter opens as the board's `e` does, and what the
// settings and content entries open with: browse, openAudio's opener, and the
// same pane. A failure is a log line: a menu has nowhere else to say it.
type deskOpens struct {
	browse func(ctx context.Context, url string) error
	pane   interface {
		OpenLine(ctx context.Context, line string) error
	}
	// binary is deskBinary's, the cappy the desk runs.
	binary string
}

func (o deskOpens) board(ctx context.Context) {
	if err := o.pane.OpenLine(ctx, quote(o.binary)+" launch"); err != nil {
		slog.WarnContext(ctx, "desk: open cappy launch", "err", err)
	}
}

// with is desk's menu with the Open entry under it; a focus port with no
// pane to open, a [focus] template, draws none.
func (o deskOpens) with(desk func() menubar.Desk) func() menubar.Desk {
	return func() menubar.Desk {
		d := desk()
		if o.pane != nil {
			d.Opens = menubar.Opens{Board: o.board}
		}
		return d
	}
}

// newDeskOpens opens the board as the desk binary runs it.
func newDeskOpens(exe string) deskOpens {
	home, _ := os.UserHomeDir()
	o := deskOpens{browse: openAudio, binary: deskBinary(exe, bundleLocations(home))}
	if pane, ok := focusAction().(interface {
		OpenLine(ctx context.Context, line string) error
	}); ok {
		o.pane = pane
	}
	return o
}
