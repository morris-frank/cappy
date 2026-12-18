package main

import (
	"context"
	"sync"
	"time"

	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// claudeEvery is how often the menu's Claude section reads the board row: a
// board read asks each rotation entry's usage
// endpoint, so the menu's own poll never reads it.
const claudeEvery = time.Minute

// burnSeenCap is how many burn readings the sparkline keeps, as `cappy
// launch`'s cockpit keeps them.
const burnSeenCap = 24

// deskClaude is the menu's Claude section: the active worker's board row,
// whose rotation names each stored token's owner and whose answer names the
// caller the worker identified, so the menu marks the dev's own seat without
// knowing who signed in. A refused read is unread again, never the last
// reading. The sparkline is the burn readings this desk took, and nothing
// older: no port keeps a history.
type deskClaude struct {
	boards *boardReader

	mu   sync.Mutex
	held menubar.Claude
	seen []float64
}

func newDeskClaude(boards *boardReader) *deskClaude {
	return &deskClaude{boards: boards, held: menubar.Claude{Unread: true}}
}

func (s *deskClaude) with(desk func() menubar.Desk) func() menubar.Desk {
	return func() menubar.Desk {
		d := desk()
		s.mu.Lock()
		d.Claude = s.held
		s.mu.Unlock()
		return d
	}
}

func (s *deskClaude) refresh(ctx context.Context) {
	b, err := s.boards.read(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.held = menubar.Claude{Unread: true}
		return
	}
	c := menubar.Claude{Caller: b.Caller, Entries: []menubar.Entry{}}
	for _, sub := range b.Desk.Subscriptions {
		c.Entries = append(c.Entries, menubar.Entry{
			Name: sub.Name, Owner: sub.Owner, Codex: sub.Agent == "codex", Measured: sub.Measured, State: sub.State,
			FiveHour: menubar.Window{Known: sub.FiveHour.Known, Remaining: sub.FiveHour.Remaining},
			SevenDay: menubar.Window{Known: sub.SevenDay.Known, Remaining: sub.SevenDay.Remaining},
		})
	}
	if burn := b.Desk.Burn; burn.Known {
		s.seen = append(s.seen, burn.Ratio)
		if len(s.seen) > burnSeenCap {
			s.seen = s.seen[len(s.seen)-burnSeenCap:]
		}
		c.Burn = menubar.Burn{Known: true, Ratio: burn.Ratio, Seen: append([]float64(nil), s.seen...)}
	}
	s.held = c
}
