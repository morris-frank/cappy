package main

import (
	"context"
	"os"
	"sync"
	"time"

	launchpadapp "github.com/morris-frank/cappy/internal/launchpad/app"
	"github.com/morris-frank/cappy/internal/platform/steptrace"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// Board is everything a desk's board draws, read here through the board
// adapters this binary has always read through, so cappy draws what the
// worker's disk says and reads none of it itself. A reading that will not
// resolve is named in Failed with its reason, and the rest still answer.
func (w apiWorker) Board(ctx context.Context) (surfaceapi.Answer, error) {
	if w.board == nil {
		return w.readBoard(ctx), nil
	}
	return w.board.read(ctx)
}

func (w apiWorker) readBoard(ctx context.Context) surfaceapi.Answer {
	// The readings are no older than this; a kept rotation's may be (keptQuota).
	at := time.Now().UTC()
	// Read once: the pacing, the header, the quota tab and the pads all draw it.
	endBurn := steptrace.Step(ctx, "burn")
	burn := burnRowsFrom(ctx, os.Getenv, w.burns)
	endBurn()
	// And the rotation, which the quota tab and the pads both draw.
	endQuota := steptrace.Step(ctx, "quota")
	rows := w.quota.rows(ctx)
	endQuota()
	snapshot := deskSnapshot(ctx, burn, rows, w.kept)
	snapshot.Chat = w.chat.reading()
	return surfaceapi.Answer{
		Summary: "the board, as the worker reads it",
		Data:    map[string]any{surfaceapi.BoardSnapshot: snapshot, surfaceapi.BoardDesk: deskQuota(burn, rows), surfaceapi.BoardAt: at},
	}
}

// quotaRefreshAfter is how old a kept rotation reading may be before a board
// read starts the next one behind it.
const quotaRefreshAfter = time.Minute

// keptQuota is the rotation as last read, kept across board reads. Reading it
// asks the usage endpoint an account at a time, each bounded only by its own
// timeout, so an endpoint that never answers one account held every board
// read for that long; once one reading exists a board read draws it at once,
// and one older than quotaRefreshAfter starts a single refresh in the
// background. Each row still states its own reading's age.
type keptQuota struct {
	read func(context.Context) []subscriptionQuota
	now  func() time.Time

	mu         sync.Mutex
	last       []subscriptionQuota
	at         time.Time
	refreshing bool
}

// rows is the last reading, read now where there is none; nil k reads afresh.
func (k *keptQuota) rows(ctx context.Context) []subscriptionQuota {
	if k == nil {
		return subscriptionQuotaRows(ctx)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.last == nil {
		steptrace.Count(ctx, "quota.miss")
		k.last, k.at = k.read(ctx), k.now()
		return k.last
	}
	if k.now().Sub(k.at) <= quotaRefreshAfter {
		steptrace.Count(ctx, "quota.hit")
		return k.last
	}
	steptrace.Count(ctx, "quota.stale")
	if !k.refreshing {
		k.refreshing = true
		go func() {
			rows := k.read(context.WithoutCancel(ctx))
			k.mu.Lock()
			k.last, k.at, k.refreshing = rows, k.now(), false
			k.mu.Unlock()
		}()
	}
	return k.last
}

// boardShare runs one board read at a time and lets every request arriving
// during it share the next, so a desk's watch, its open board and a phone
// asking together cost two reads rather than one each, contending for the
// same disk. A request is never answered by a read that started
// before it arrived — a client reading again after a write must see the
// write — which is why nothing is kept once a read is answered.
type boardShare struct {
	readBoard func(context.Context) surfaceapi.Answer

	mu      sync.Mutex
	running *boardRead
	next    *boardRead
}

type boardRead struct {
	// ctx is the request's that asked for the read first, uncancelled, so
	// the read's stages are that request's.
	ctx    context.Context
	done   chan struct{}
	answer surfaceapi.Answer
}

func (s *boardShare) read(ctx context.Context) (surfaceapi.Answer, error) {
	s.mu.Lock()
	var r *boardRead
	switch {
	case s.running == nil:
		steptrace.Count(ctx, "board.read")
		// The read outlives a caller that gives up: others may be sharing it.
		r = &boardRead{ctx: context.WithoutCancel(ctx), done: make(chan struct{})}
		s.running = r
		go s.run(r)
	case s.next == nil:
		steptrace.Count(ctx, "board.queued")
		s.next = &boardRead{ctx: context.WithoutCancel(ctx), done: make(chan struct{})}
		r = s.next
	default:
		steptrace.Count(ctx, "board.shared")
		r = s.next
	}
	s.mu.Unlock()
	// A request that joined a read sees its wait here, the stages being the
	// request's that started the read.
	defer steptrace.Step(ctx, "board")()
	select {
	case <-r.done:
		return r.answer, nil
	case <-ctx.Done():
		return surfaceapi.Answer{}, ctx.Err()
	}
}

func (s *boardShare) run(r *boardRead) {
	r.answer = s.readBoard(r.ctx)
	s.mu.Lock()
	s.running, s.next = s.next, nil
	if s.running != nil {
		go s.run(s.running)
	}
	s.mu.Unlock()
	close(r.done)
}

// deskSnapshot is everything a desk's board draws, read part by part. A part
// that will not resolve is named in Failed with its reason, and the rest
// still answer. burn and rows are read once by the caller and drawn by every
// part that draws them.
func deskSnapshot(ctx context.Context, burn burnReading, rows []subscriptionQuota, kept boardKept) tui.Snapshot {
	s := tui.Snapshot{Failed: map[string]string{}}
	held := func(context.Context) []subscriptionQuota { return rows }
	snapshotBoard(ctx, &s, kept)
	snapshotTasks(ctx, &s, kept)
	snapshotLaunches(ctx, &s)
	snapshotBurn(ctx, &s, burn, held)
	snapshotLoop(ctx, &s)
	snapshotPlan(ctx, &s)
	snapshotQuota(ctx, &s, burn, held)
	return s
}

// snapshotFailed names field in s.Failed with err's words where there is one, and
// says whether there was.
func snapshotFailed(s *tui.Snapshot, field string, err error) bool {
	if err != nil {
		s.Failed[field] = err.Error()
	}
	return err != nil
}

// snapshotBoard is the repositories Collect reads and the sessions it attached.
func snapshotBoard(ctx context.Context, s *tui.Snapshot, kept boardKept) {
	endCollect := steptrace.Step(ctx, "collect")
	board, err := newBoardSource(kept).Collect(ctx)
	endCollect()
	if snapshotFailed(s, "Board", err) {
		return
	}
	s.Board = board
	s.Agents, err = boardAgents(board)
	snapshotFailed(s, "Agents", err)
}

// snapshotTasks is the tasks tab: the library's states, its schedules, the
// open questions and the digest, all under the agent-run directories.
func snapshotTasks(ctx context.Context, s *tui.Snapshot, kept boardKept) {
	dirs, err := agentRunDirs()
	if err != nil {
		for _, field := range []string{"Tasks", "Schedules", "Questions", "Digest"} {
			snapshotFailed(s, field, err)
		}
		return
	}
	queue, err := launchQueue(dirs)
	if err != nil {
		queue = adapter.Queue{Dir: dirs.queueDir}
	}
	library := taskLibrary(dirs.dataDir)
	endTasks := steptrace.Step(ctx, "tasks")
	s.Tasks, err = kept.tasks.states(ctx, boardTaskStates{library: library, queue: queue}, library.Dir, queue.Dir, runLogDir(dirs.dataDir))
	endTasks()
	snapshotFailed(s, "Tasks", err)
	s.Schedules, err = boardTaskSchedules{library: taskLibrary(dirs.dataDir), store: taskSchedules(dirs.dataDir), now: time.Now}.TaskSchedules(ctx)
	snapshotFailed(s, "Schedules", err)
	s.Questions, err = newBoardQuestions(dirs.dataDir, nil, nil).OpenQuestions(ctx)
	snapshotFailed(s, "Questions", err)
	s.Digest, err = boardDigest(dirs.dataDir)
	snapshotFailed(s, "Digest", err)
}

// snapshotLaunches is the agent launches the runs tab lists.
func snapshotLaunches(ctx context.Context, s *tui.Snapshot) {
	defer steptrace.Step(ctx, "launches")()
	launches, err := newWaveLaunches()
	if snapshotFailed(s, "Launches", err) {
		return
	}
	s.Launches, err = launches.AgentLaunches(ctx)
	snapshotFailed(s, "Launches", err)
}

// snapshotBurn is the wave's pacing and the header's burn, both drawn from
// the burn and rotation handed.
func snapshotBurn(ctx context.Context, s *tui.Snapshot, burn burnReading, held func(context.Context) []subscriptionQuota) {
	var err error
	s.Pacing, err = wavePace{burn: heldBurn{burn}, rotation: storedSubscriptions{rows: held}}.Pacing(ctx)
	snapshotFailed(s, "Pacing", err)
	s.Burn, err = boardBurn{read: func(context.Context) burnReading { return burn }}.Burn(ctx)
	snapshotFailed(s, "Burn", err)
}

// snapshotLoop is the work loop's pacing, its step and whether its schedule
// is installed.
func snapshotLoop(ctx context.Context, s *tui.Snapshot) {
	var err error
	loop := newWaveLoop()
	s.LoopPacing, err = loop.LoopPacing(ctx)
	snapshotFailed(s, "LoopPacing", err)
	s.LoopStep = loop.LoopStep(ctx)
	endSchedule := steptrace.Step(ctx, "loopSchedule")
	s.Schedule, err = newBoardLoopSchedule().ScheduleState(ctx)
	endSchedule()
	snapshotFailed(s, "Schedule", err)
}

// snapshotPlan is the plan tab: PLAN, what is upcoming and the merge order,
// read from the loop's files.
func snapshotPlan(ctx context.Context, s *tui.Snapshot) {
	root, err := loopRoot()
	if err != nil {
		for _, field := range []string{"Plan", "Upcoming", "PlanOrder"} {
			snapshotFailed(s, field, err)
		}
		return
	}
	files := boardLoopFiles{root: root}
	s.Plan, err = files.Plan(ctx)
	snapshotFailed(s, "Plan", err)
	s.Upcoming, err = files.Upcoming(ctx)
	snapshotFailed(s, "Upcoming", err)
	s.PlanOrder, err = files.PlanOrder(ctx)
	snapshotFailed(s, "PlanOrder", err)
}

// snapshotQuota is the quota tab, drawn from the burn and rotation handed.
func snapshotQuota(ctx context.Context, s *tui.Snapshot, burn burnReading, held func(context.Context) []subscriptionQuota) {
	var err error
	s.Quota, err = boardQuota{read: heldQuota(burn, held)}.QuotaBoard(ctx)
	snapshotFailed(s, "Quota", err)
}

// boardAgents is the sessions Collect attached to the board's worktrees,
// keyed by root as Agents answers, so a board read asks for them once. A
// source that failed fails here too; one not attached answers none.
func boardAgents(board workspacedomain.Board) (map[string][]workspacedomain.AgentSession, error) {
	for _, source := range board.Sources {
		if source.Name == workspacedomain.SourceAgents && source.Err != nil {
			return nil, source.Err
		}
	}
	var agents map[string][]workspacedomain.AgentSession
	for _, repo := range board.Repos {
		for _, branch := range repo.Branches {
			if branch.Worktree != nil && len(branch.Agents) > 0 {
				if agents == nil {
					agents = map[string][]workspacedomain.AgentSession{}
				}
				agents[branch.Worktree.Path] = branch.Agents
			}
		}
	}
	return agents, nil
}

// deskQuota is the Launchpad's view of `quota`'s subscriptions and burn
// blocks, read by the same two functions that command draws them from. A
// reading's error is reduced to Measured being false and rotationLines' state
// word, never copied: the port has no field its text would fit in, so no
// vendor body echoing a token can reach a pad, here or on the wire to cappy.
func deskQuota(burn burnReading, rows []subscriptionQuota) launchpadapp.QuotaStatus {
	var status launchpadapp.QuotaStatus
	lines := rotationLines(rows)
	for i, row := range rows {
		sub := launchpadapp.SubscriptionReading{Name: row.Name, Owner: row.Holder, Agent: row.Agent}
		if lines[i].Warn {
			sub.State = lines[i].State
		}
		if row.Err == nil && row.Quota.Known() {
			fiveHour, sevenDay := chatWindows(row.Quota)
			sub.Measured, sub.Spent = true, row.out()
			sub.FiveHour, sub.SevenDay = boardWindow(fiveHour), boardWindow(sevenDay)
		}
		status.Subscriptions = append(status.Subscriptions, sub)
	}
	if burn.known() {
		status.Burn = launchpadapp.BurnReading{
			Known:           true,
			LastFiveHours:   burn.Burn.LastFiveHours,
			MedianFiveHours: burn.Burn.MedianFiveHours,
			Ratio:           round2(burn.Burn.Ratio),
		}
	}
	return status
}

// boardWindow is chat's reading of one window as a pad draws it: the same
// five-hour and seven-day windows /quota answers, read by chatWindows rather
// than chosen twice.
func boardWindow(r windowReading) launchpadapp.WindowReading {
	if !r.Known {
		return launchpadapp.WindowReading{}
	}
	return launchpadapp.WindowReading{Known: true, Remaining: max(0, min(1, 1-r.Used))}
}
