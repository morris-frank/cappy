package main

import (
	"context"
	"testing"

	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

type fakePane struct{ lines []string }

func (p *fakePane) OpenLine(_ context.Context, line string) error {
	p.lines = append(p.lines, line)
	return nil
}

// The settings view's Open Terminal is the desk's board.
func TestThePopoversTerminalIsTheDesksBoard(t *testing.T) {
	pane := &fakePane{}
	o := deskOpens{pane: pane, binary: "/Applications/Cappy.app/Contents/MacOS/cappy"}
	bar := menubar.For(o.with(func() menubar.Desk { return menubar.Desk{} })())
	if !bar.Actions.Run(context.Background(), bar.Page.Terminal, "") {
		t.Fatalf("settings offer no Terminal: %+v", bar.Page.Settings)
	}
	if want := "'/Applications/Cappy.app/Contents/MacOS/cappy' launch"; len(pane.lines) != 1 || pane.lines[0] != want {
		t.Errorf("pane typed %q, want %q once", pane.lines, want)
	}
}
