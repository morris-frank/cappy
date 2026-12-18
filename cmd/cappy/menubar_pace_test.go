package main

import (
	"slices"
	"strings"
	"testing"

	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// The Pace switches read the board row's pacing, and a confirmed press writes
// the worker's loop-set-pace row and nothing else; an unread pacing offers none.
func TestThePaceSwitchesWriteTheLoopSetPaceRow(t *testing.T) {
	f := newFakeWorker(t)
	f.answer("board", map[string]any{surfaceapi.BoardSnapshot: tui.Snapshot{
		LoopStep:   tui.LoopStep{Phase: tui.PhaseIdle},
		LoopPacing: tui.LoopPacing{Boosted: 1},
	}})
	f.answer("loop-set-pace", map[string]any{})
	loop := &deskLoop{boards: newBoardReader(f.worker), w: f.worker}
	bar := func() menubar.Bar { return menubar.For(loop.with(func() menubar.Desk { return menubar.Desk{} })()) }
	pace := func(label string) menubar.Button {
		buttons := bar().Page.Loop.Pace
		i := slices.IndexFunc(buttons, func(b menubar.Button) bool { return b.Label == label })
		if i < 0 {
			t.Fatalf("no %s in %+v", label, buttons)
		}
		return buttons[i]
	}
	loop.refresh(t.Context())
	if got := pace("Boost"); !got.Toggle || !got.On || got.Confirm == nil {
		t.Fatalf("boost %+v, want a confirmed switch, on", got)
	}
	bar().Actions.Run(t.Context(), pace("Hold 1h").Action, "")
	calls := f.calls("loop-set-pace")
	if len(calls) != 1 || strings.TrimSpace(string(calls[0].body)) != `{"change":"hold 60"}` {
		t.Fatalf("loop-set-pace heard %q", calls)
	}
	for _, verb := range []string{"loop-start-batch", "backlog-start", "recording-start"} {
		if len(f.calls(verb)) != 0 {
			t.Errorf("a Pace press reached %s", verb)
		}
	}

	f.answer("board", map[string]any{surfaceapi.BoardSnapshot: tui.Snapshot{
		LoopStep: tui.LoopStep{Phase: tui.PhaseIdle},
		Failed:   map[string]string{"LoopPacing": "no files"},
	}})
	loop.boards.invalidate()
	loop.refresh(t.Context())
	if l := bar().Page.Loop; l.PaceUnread == "" || len(l.Pace) != 0 {
		t.Errorf("unread pacing: %+v, %q", l.Pace, l.PaceUnread)
	}
}
