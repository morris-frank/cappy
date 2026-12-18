package main

import (
	"context"
	"log/slog"

	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// paceOf is the Pace switches as the board row carries workloop's Pacing; a
// pacing the worker could not read is unread, never the clock.
func paceOf(s tui.Snapshot) menubar.Pace {
	if why, failed := s.Failed["LoopPacing"]; failed {
		return menubar.Pace{Unread: "Pacing unreadable: " + why}
	}
	p := s.LoopPacing
	return menubar.Pace{Read: true, Held: p.Held > 0, Boosted: p.Boosted > 0, HoldReason: p.HoldReason}
}

// paceChanges spells each menu press as the loop-set-pace row reads it.
var paceChanges = map[menubar.PaceChange]surfaceapi.PacingChange{
	menubar.PaceUnboost:  surfaceapi.PacingUnboost,
	menubar.PaceLift:     surfaceapi.PacingLift,
	menubar.PaceHoldHour: surfaceapi.PacingHold + " 60",
	menubar.PaceBoost:    surfaceapi.PacingBoost,
}

// paced is a confirmed Pace press: the worker's loop-set-pace row, then the
// board read again so the menu checks the window it now says.
func (l *deskLoop) paced(ctx context.Context, change menubar.PaceChange) {
	a, err := l.w.write(ctx, "loop-set-pace", string(paceChanges[change]))
	if err != nil {
		slog.WarnContext(ctx, "desk: menu sets the loop's pace", "change", paceChanges[change], "err", err)
		return
	}
	slog.InfoContext(ctx, "desk: menu set the loop's pace", "said", a.Summary)
	l.boards.invalidate()
	l.refresh(ctx)
}
