package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	launchpadapp "github.com/morris-frank/cappy/internal/launchpad/app"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// The Burn and Quota cards read the worker's board row: the burn, with the
// readings this desk took, then the caller's entries as seats, their own
// found by owner, a colleague's and an owner-less one left out, codex homes after, and a refused
// row unread again.
func TestTheBurnAndQuotaCardsAreReadFromTheWorkersBoardRow(t *testing.T) {
	window := launchpadapp.WindowReading{Known: true, Remaining: 0.6}
	board := func(ratio float64) map[string]any {
		return map[string]any{
			surfaceapi.BoardSnapshot: tui.Snapshot{},
			surfaceapi.BoardCaller:   "ada@acme.example",
			surfaceapi.BoardDesk: launchpadapp.QuotaStatus{
				Subscriptions: []launchpadapp.SubscriptionReading{
					{Name: "codex", Owner: "ada@acme.example", Agent: "codex", Measured: true, FiveHour: window, SevenDay: window},
					{Name: "work", Owner: "ada@acme.example", State: "unmeasured"},
					{Name: "nobody's", State: "unmeasured"},
					{Name: "ada@acme.example", Owner: "ada@acme.example", Measured: true, FiveHour: window, SevenDay: window},
					{Name: "julia@acme.example", Owner: "julia@acme.example", Measured: true, FiveHour: window, SevenDay: window},
				},
				Burn: launchpadapp.BurnReading{Known: true, Ratio: ratio},
			},
		}
	}
	f := newFakeWorker(t)
	f.answer("board", board(1.2))
	c := newDeskClaude(newBoardReader(f.worker))
	cards := func() []menubar.Card {
		return menubar.For(c.with(func() menubar.Desk { return menubar.Desk{} })()).Page.Cards
	}
	// section is the Burn card's value, then each Quota seat as name, mine
	// and its meters' remaining, or its note.
	section := func() []string {
		b := cards()[2]
		out := []string{"Burn " + b.Value}
		for _, s := range cards()[3].Seats {
			line := s.Name
			if s.Mine {
				line += " (you)"
			}
			for _, m := range s.Meters {
				line += fmt.Sprintf(" %s %.1f", m.Label, m.Remaining)
			}
			out = append(out, strings.TrimSpace(line+" "+s.Note))
		}
		return out
	}
	if got := section(); len(got) != 1 || got[0] != "Burn ?" {
		t.Errorf("before a read: %q", got)
	}
	c.refresh(t.Context())
	want := []string{"Burn 1.2×", "work (you) unmeasured", "ada@acme.example (you) 5h 0.6 7d 0.6", "codex (you) 5h 0.6 7d 0.6"}
	if got := section(); !slices.Equal(got, want) {
		t.Errorf("section = %q, want %q", got, want)
	}

	f = newFakeWorker(t)
	f.answer("board", board(1.5))
	c.boards = newBoardReader(f.worker)
	c.refresh(t.Context())
	if seen := c.held.Burn.Seen; len(seen) != 2 || seen[0] != 1.2 || seen[1] != 1.5 {
		t.Errorf("burn readings = %v, want both, oldest first", seen)
	}

	f = newFakeWorker(t)
	f.refuse("board", 503, "no board")
	c.boards = newBoardReader(f.worker)
	c.refresh(t.Context())
	if got := section(); len(got) != 1 || got[0] != "Burn ?" {
		t.Errorf("a refused board: %q, want unread", got)
	}
}
