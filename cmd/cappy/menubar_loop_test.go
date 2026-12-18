package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

type recordedOpens struct{ ids []string }

func (r *recordedOpens) OpenSession(_ context.Context, s workspacedomain.AgentSession) error {
	r.ids = append(r.ids, s.SessionID)
	return nil
}
func (r *recordedOpens) OpenDir(context.Context, string) error { return nil }

// The Loop section reads the worker's board row: the supervisor's slots, each
// LAUNCH lane's state from its branch's session or launch, and a session's
// open through the board's e, under the digest's finished summary; a refused
// row is unknown, never no lanes.
func TestTheLoopSectionIsReadFromTheWorkersBoardRow(t *testing.T) {
	at := time.Date(2026, 10, 17, 9, 30, 0, 0, time.UTC)
	session := workspacedomain.AgentSession{Identity: agentlog.Identity{SessionID: "s-1"}, Live: workspacedomain.LivenessRunning}
	f := newFakeWorker(t)
	f.answer("board", map[string]any{surfaceapi.BoardSnapshot: tui.Snapshot{
		Digest:   agentrun.DigestRecord{Finished: agentrun.DigestSection{Text: "Merged the loop section.", Tasks: 1}, ComposedAt: at},
		LoopStep: tui.LoopStep{Phase: tui.PhaseSupervising, Slots: tui.LoopSlots{Idle: tui.SlotsIntegrating, Running: 1, Cap: 3}},
		Upcoming: []tui.Upcoming{{Lane: "Ml", Branch: "feat/menubar-loop"}, {Lane: "Ab", Branch: "feat/done"}, {Lane: "Cd", Branch: "feat/next"}},
		Launches: []tui.Launch{{Branch: "feat/done", StartedAt: time.Now(), FinishedAt: time.Now()}, {Branch: "feat/menubar-loop", StartedAt: at.Add(-12 * time.Minute)}},
		Board: workspacedomain.Board{Repos: []workspacedomain.Repo{{Branches: []workspacedomain.Branch{
			{Name: "feat/menubar-loop", Agents: []workspacedomain.AgentSession{session}},
		}}}},
	}})
	opens := &recordedOpens{}
	loop := &deskLoop{boards: newBoardReader(f.worker), opener: opens, now: func() time.Time { return at }}
	bar := func() menubar.Bar { return menubar.For(loop.with(func() menubar.Desk { return menubar.Desk{} })()) }
	if got := bar().Page.Loop; got.Shown {
		t.Errorf("before a read: %+v, want no section", got)
	}
	loop.refresh(t.Context())
	b := bar()
	got := b.Page.Loop
	if got.Title != "Running · 1 of 3 lanes" || got.Detail != "a slot waits on integration" || len(got.Pace) != 2 || got.Pace[0].Label != "Hold 1h" {
		t.Fatalf("section %+v", got)
	}
	if got.Summary != "Merged the loop section." || got.SummaryNote == "" {
		t.Errorf("summary %q (%q), want the digest's words, said as an inference", got.Summary, got.SummaryNote)
	}
	var lanes []string
	for _, l := range got.Lanes {
		lanes = append(lanes, strings.TrimSuffix(l.Title+" · "+l.State+" · "+l.Age, " · "))
	}
	if want := []string{"Ml feat/menubar-loop · running · 12m", "Ab feat/done · finished", "Cd feat/next · waiting"}; !slices.Equal(lanes, want) {
		t.Fatalf("lanes %q, want %q", lanes, want)
	}
	b.Actions.Run(t.Context(), got.Lanes[0].Action, "")
	if !slices.Equal(opens.ids, []string{"s-1"}) {
		t.Errorf("opened %v, want the running lane's session", opens.ids)
	}

	f = newFakeWorker(t)
	f.refuse("board", 503, "no board")
	loop.boards = newBoardReader(f.worker)
	loop.refresh(t.Context())
	if got := bar().Page.Loop; !got.Shown || got.Title != "Loop unknown" {
		t.Errorf("a refused board: %+v, want Loop unknown", got)
	}
}
