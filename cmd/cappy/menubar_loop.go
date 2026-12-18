package main

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// deskLoop is the menu's Loop section: the active worker's board row, read on
// the seat's cadence, its chain step, its LAUNCH lanes and the sessions on
// their branches, each opened through the board's e (boardSessionOpener), and
// its digest's finished summary; no model is asked here, the summary being
// the one the worker's watch already composed.
// Its Pace presses the worker's loop-set-pace row (menubar_pace.go), and
// nothing here starts an agent. A refused read is unknown again, never the
// last reading and never no lanes.
type deskLoop struct {
	boards *boardReader
	opener tui.SessionOpener
	// w is where a Pace press writes; nil offers none.
	w *worker
	// now dates a lane's age; nil is the clock.
	now func() time.Time

	mu   sync.Mutex
	held menubar.Loop
}

func (l *deskLoop) with(desk func() menubar.Desk) func() menubar.Desk {
	return func() menubar.Desk {
		d := desk()
		l.mu.Lock()
		d.Loop = l.held
		l.mu.Unlock()
		if l.w != nil && d.Loop.Pace.Read {
			d.Loop.Pace.Set = l.paced
		}
		return d
	}
}

func (l *deskLoop) refresh(ctx context.Context) {
	b, err := l.boards.read(ctx)
	loop := menubar.Loop{Unread: "Board unreadable"}
	if err == nil {
		loop = l.loopOf(b.Snapshot)
	}
	l.mu.Lock()
	l.held = loop
	l.mu.Unlock()
}

func (l *deskLoop) loopOf(s tui.Snapshot) menubar.Loop {
	step := s.LoopStep
	loop := menubar.Loop{Read: true, Phase: string(step.Phase), Next: step.Until, Pace: paceOf(s)}
	if step.Phase == tui.PhaseSupervising {
		sl := step.Slots
		loop.Running, loop.Cap, loop.Idle, loop.Detail, loop.Next = sl.Running, sl.Cap, string(sl.Idle), sl.Detail, sl.Until
	}
	if why, failed := s.Failed["Digest"]; failed {
		loop.SummaryUnread = why
	} else if !s.Digest.ComposedAt.IsZero() {
		loop.Summary, loop.Composed = s.Digest.Finished.Text, s.Digest.ComposedAt.Local().Format("15:04")
	}
	if why, failed := s.Failed["Upcoming"]; failed {
		loop.LanesUnread = "Lanes unreadable: " + why
		return loop
	}
	for _, item := range s.Upcoming {
		lane := menubar.Lane{Title: strings.TrimSpace(item.Lane + " " + item.Branch), State: "waiting"}
		if launch, ok := latestLaunch(s.Launches, item.Branch); ok {
			lane.State = "started"
			if launch.FinishedAt.IsZero() && !launch.Failed {
				lane.Age = agentrundomain.Ago(l.clock().Sub(launch.StartedAt))
			}
			switch {
			case launch.Failed:
				lane.State = "failed"
			case !launch.FinishedAt.IsZero():
				lane.State = "finished"
			}
		}
		if agent, ok := branchAgent(s.Board, item.Branch); ok {
			switch {
			case agent.Live == workspacedomain.LivenessRunning:
				lane.State = "running"
			case agent.Live == workspacedomain.LivenessUnknown && lane.State == "waiting":
				lane.State = "unknown"
			}
			if agent.SessionID != "" && l.opener != nil {
				lane.Open = func(ctx context.Context) {
					if err := l.opener.OpenSession(ctx, agent); err != nil {
						slog.WarnContext(ctx, "desk: open a lane's session", "err", err)
					}
				}
			}
		}
		loop.Lanes = append(loop.Lanes, lane)
	}
	return loop
}

func (l *deskLoop) clock() time.Time {
	if l.now == nil {
		return time.Now()
	}
	return l.now()
}

// latestLaunch is the last launch on branch; a detached one joins nothing.
func latestLaunch(launches []tui.Launch, branch string) (tui.Launch, bool) {
	var latest tui.Launch
	found := false
	for _, l := range launches {
		if branch != "" && l.Branch == branch && (!found || l.StartedAt.After(latest.StartedAt)) {
			latest, found = l, true
		}
	}
	return latest, found
}

// branchAgent is the latest session on branch in any repository on the board.
func branchAgent(board workspacedomain.Board, branch string) (workspacedomain.AgentSession, bool) {
	var latest workspacedomain.AgentSession
	found := false
	for _, repo := range board.Repos {
		for _, b := range repo.Branches {
			if branch == "" || b.Name != branch {
				continue
			}
			if a, ok := b.LatestAgent(); ok && (!found || a.LastWrite.After(latest.LastWrite)) {
				latest, found = a, true
			}
		}
	}
	return latest, found
}

// serveEvery runs each refresh, in order, every interval until ctx ends; the
// board reader's hold makes the second of one round the first's request.
func serveEvery(ctx context.Context, every time.Duration, refresh ...func(context.Context)) {
	for {
		for _, r := range refresh {
			r(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
