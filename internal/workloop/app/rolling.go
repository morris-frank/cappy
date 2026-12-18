package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// FlightLog is the supervisor's ledger: every lane a refill started, read
// with whether its process still runs. A refill is its one writer.
type FlightLog interface {
	Flights(ctx context.Context) ([]domain.Flight, error)
	Replace(ctx context.Context, flights []domain.Flight) error
	// Refilled records what the refill started and left, for the board, and
	// LastRefill reads it back.
	Refilled(ctx context.Context, r domain.Refilled) error
	LastRefill(ctx context.Context) (domain.Refilled, error)
}

// Detacher starts the one-lane wave a refill hands an item to, in a process
// of its own that outlives the refill, and answers its pid. That process
// blocks on its agent, so the launch still writes its one run.
type Detacher interface {
	Detach(ctx context.Context, item domain.Item) (int, error)
}

// Refill starts the plan's items that fit beside the flights still running,
// each as a detached one-lane wave, and records them. The decision is Run's,
// dry: the cap, the floor, a boost, the denylist and Resumable all hold, and
// every live flight holds a slot. What it left, and why, is recorded beside
// the ledger; a record that fails is said and the flights are kept.
func (s Service) Refill(ctx context.Context, ledger FlightLog, lanes Detacher) (Wave, error) {
	flights, err := ledger.Flights(ctx)
	if err != nil {
		return Wave{}, err
	}
	now := s.now()
	for _, f := range flights {
		if f.Live {
			s.Occupied = append(s.Occupied, f.Branch)
		}
	}
	kept := domain.Shed(flights, now)
	s.Demand = s.refillDemand(ctx, ledger, flights, now)
	wave, err := s.Run(ctx, true)
	if err != nil {
		return Wave{}, err
	}
	for i, started := range wave.Started {
		pid, err := lanes.Detach(ctx, started.Item)
		if err != nil {
			wave.Started[i].Err = err
			continue
		}
		kept = append(kept, domain.Flight{
			Branch: started.Item.Branch, Lane: started.Item.Lane, PID: pid,
			At: now.Truncate(time.Second), Live: true,
		})
	}
	return wave, errors.Join(ledger.Replace(ctx, kept), ledger.Refilled(ctx, wave.Refilled(now)))
}

// refillDemand is what a refill reads for domain.LowDemandAt; a reading that fails
// is left unread, which is not low.
func (s Service) refillDemand(ctx context.Context, ledger FlightLog, flights []domain.Flight, now time.Time) *domain.DemandFacts {
	f := domain.DemandFacts{Gate: s.Gate, Running: len(s.Occupied), RunningRead: true, CeilingRead: true}
	if tripped, why := domain.Tripped(flights, now); tripped {
		f.Tripped = why
	}
	if r, err := ledger.LastRefill(ctx); err == nil {
		f.Refill = &r
	}
	if s.Tasks != nil {
		if tasks, err := s.Tasks.SavedTasks(ctx); err == nil {
			f.TasksRead = true
			for _, t := range tasks {
				if t.Demands() {
					f.Created = append(f.Created, t.Created)
				}
			}
		}
	}
	return &f
}

func (s Service) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}

// Ends is the run log's side of the ledger: every agent run it holds, by the
// branch it ran on.
type Ends interface {
	Ends(ctx context.Context) ([]domain.End, error)
}

// Fresh is what the supervisor runs as subprocesses of the fresh binary,
// through the door the schedule uses, so each runs the build a merge made.
type Fresh interface {
	// Pass runs one pass to its end on the installed cappy-worker, which the
	// last merge into cappy-worker upgraded.
	Pass(ctx context.Context, agent string) error
	// Start runs one pass as Pass does without waiting for it: its end
	// arrives on the channel, once. The integrator and the orchestrator run
	// this way, so the supervisor keeps ticking through the hours they take.
	Start(ctx context.Context, agent string) <-chan error
	// Refill is Service.Refill in that binary, told the lanes whose exits
	// wait for, or are in, an integration (Service.Waiting).
	Refill(ctx context.Context, waiting []string) error
}

// Image is the binary the supervisor runs: the digest of the build this
// process started as, and of the file at its path now, which the loop's
// upgrade replaces. Exec replaces this process with that file, same pid, and
// returns only on failure.
type Image interface {
	Digests(ctx context.Context) (image, onDisk string, err error)
	Exec() error
}

// SlotRecorder is where the supervisor says why its free slots are empty, on
// every tick and before each pass. A record that fails is said and costs the
// supervisor nothing, as a chain state's does.
type SlotRecorder interface {
	RecordSlots(ctx context.Context, slots domain.Slots) error
}

// Finisher marks the library tasks the lanes on branches finished
// (Service.FinishMerged), answering what it has to say.
type Finisher interface {
	Finish(ctx context.Context, branches []string) []string
}

// TaskFinisher is agentrun's MarkTaskDone, the write `cappy-worker backlog finish`
// makes; ErrDoneElsewhere is a task another pull request already finished.
type TaskFinisher interface {
	FinishTask(ctx context.Context, id, pullRequest string) error
}

// ErrDoneElsewhere is a task already done by another pull request: no error.
var ErrDoneElsewhere = errors.New("workloop: the task is already done by another pull request")

// FinishMerged marks done the library task each plan item on branches cites,
// by the pull request domain.Finished names, once an integration has ended:
// integrators asked to mark them merged without it, and the plan relaunched
// the merged lanes (16 unmarked on 2026-10-14). A task several items cite is
// left for PLAN's `## Finished, not marked`, since one lane merged is not all
// of it; a reading that fails marks nothing and says so, never guesses.
func (s Service) FinishMerged(ctx context.Context, branches []string, finisher TaskFinisher) []string {
	if len(branches) == 0 {
		return nil
	}
	saved := s.saved(ctx)
	if saved == nil || s.PullRequests == nil {
		return []string{"the library or GitHub could not be read, so no task is marked"}
	}
	deny, err := s.denylist(ctx)
	if err != nil {
		return []string{"no task is marked: " + err.Error()}
	}
	items, err := s.Plan.Items(ctx)
	if err != nil {
		return []string{"the plan could not be read, so no task is marked: " + err.Error()}
	}
	lanes, err := s.Lanes.Lanes(ctx)
	if err != nil {
		return []string{"PLAN's lanes could not be read, so no task is marked: " + err.Error()}
	}
	members, err := s.Members.Members(ctx)
	if err != nil {
		return []string{"the workspace could not be walked, so no task is marked: " + err.Error()}
	}
	cites := map[string]int{}
	for _, item := range items {
		cites[item.Task()]++
	}
	var said []string
	for _, item := range items {
		id := item.Task()
		task, known := saved[id]
		if !slices.Contains(branches, item.Branch) || !known || task.IsDone() {
			continue
		}
		if cites[id] > 1 {
			said = append(said, fmt.Sprintf("%s is cited by %d plan items; PLAN's Finished, not marked list has it", id, cites[id]))
			continue
		}
		pullRequest, why := s.finished(ctx, lanes, deny, members, item)
		if pullRequest == "" {
			said = append(said, id+" is not marked: "+why)
			continue
		}
		switch err := finisher.FinishTask(ctx, id, pullRequest); {
		case errors.Is(err, ErrDoneElsewhere):
			said = append(said, id+" is already done by another pull request; left as it is")
		case err != nil:
			said = append(said, id+" could not be marked: "+err.Error())
		default:
			said = append(said, "marked "+id+" done by "+pullRequest)
		}
	}
	return said
}

// finished asks every repository of item's lane for the pull requests from
// its branch, open and merged, and hands them to domain.Finished. The
// integrator removed its trees, so an open one is asked of the repository.
func (s Service) finished(ctx context.Context, lanes []domain.Lane, deny domain.Denylist, members []domain.Repository, item domain.Item) (string, string) {
	lane, ok := domain.LaneOf(lanes, item.Lane)
	if !ok {
		return "", "PLAN has no header for lane " + item.Lane
	}
	scope, err := lane.Scope(deny, members)
	if err != nil {
		return "", err.Error()
	}
	standings := make([]domain.Standing, len(scope))
	for i, repo := range scope {
		standings[i].Repo = repo
		if standings[i].Merged, err = s.PullRequests.Merged(ctx, repo, item.Branch); err == nil {
			standings[i].PullRequest, err = s.PullRequests.Open(ctx, domain.Tree{Repo: repo}, item.Branch)
		}
		if err != nil {
			return "", "could not ask " + repo.Name + " about its pull requests: " + err.Error()
		}
	}
	return domain.Finished(item.Branch, standings)
}

// Roll is the supervisor's ports.
type Roll struct {
	Flights FlightLog
	Ends    Ends
	Fresh   Fresh
	Image   Image
	Slots   SlotRecorder
	Tasks   SavedTasks
	Finish  Finisher
}

// roll is the supervisor, and it decides nothing: domain's Fly, Settle,
// Tripped and Reexec do, and the integrator's word does. It recovers what the
// ledger holds against the run log, then ticks until a stop has drained or
// nothing is left running, integrating, or started by a refill.
//
// The integrator runs beside it, one at a time, and its word is applied when
// it ends. Meanwhile the supervisor refills every lane no exit waits in
// (domain.Waiting), and an exit seen while it runs is queued: the integrator
// works ready pull requests until none is left, so it may merge that one too,
// and the next integration takes it at once, with no second debounce. It was
// synchronous until 2026-10-05, and one exit held every slot for the hours an
// integrator took.
//
// The orchestrator runs beside it too, one at a time, whenever a plan is owed
// and the gate is open, beside an exit or an integrator: it writes PLAN and
// LAUNCH, the integrator WAVE and NOTIFY and never PLAN or LAUNCH (its agent
// file), so the two share no written file. A plan made beside an integration
// may miss its merges; the integration's end owes the next plan, which
// corrects it, and a refill skips a done-marked task meanwhile. A plan owed
// while one runs is one more, run when it ends. It waited for every exit and
// integration until 2026-10-19, and starved for hours under load while refills
// read a stale LAUNCH.
//
// A stop is a hold on disk (domain's Stopped), which the next continue lifts.
// A tripped ceiling is held here and not lifted by a later word: the next
// supervisor is started by a planning pass. An exit seen before a restart is
// merged by the next integration.
func (c Chain) roll(ctx context.Context) error {
	st := rollState{seen: map[domain.Flight]bool{}, refillDue: true}
	running, err := c.fly(ctx, st.seen, nil, false)
	if err != nil {
		return err
	}
	if len(running) > 0 {
		c.say("supervisor: recovered %d running agent(s) from the ledger and the run log", len(running))
	}
	// An integrator is never left running unwatched: a supervisor that fails
	// hands the chain to an integration step, and two never run at once; nor
	// is an orchestrator, which the next planning pass would race.
	defer func() {
		if st.in.done != nil {
			<-st.in.done
		}
		if st.planning != nil {
			<-st.planning
		}
	}()
	for {
		now := c.now()
		running, err := c.reap(ctx, &st, now)
		if err != nil {
			return err
		}
		if err := c.settle(ctx, &st, now, len(running)); err != nil {
			return err
		}
		if !st.draining {
			if err := c.pace(ctx, &st, now, len(running)); err != nil {
				return err
			}
			var emptied bool
			if running, emptied, err = c.refillIfDue(ctx, &st, now, running); err != nil || emptied {
				return err
			}
		}
		if st.draining && st.quiet(running) {
			c.say("supervisor: drained")
			return nil
		}
		c.recordIdle(ctx, &st, now, len(running))
		// Here, between ticks, no pass of this supervisor's is in flight but
		// an integrator, whose word only this process applies, and an
		// orchestrator, which only this process knows to wait for.
		c.reexec(ctx, len(st.pending)+len(st.in.exits), st.planOwed || st.draining || st.in.done != nil || st.planning != nil, len(running))
		if err := c.sleep(ctx, domain.RollTick); err != nil {
			return err
		}
	}
}

// rollState is what roll carries from one tick to the next.
type rollState struct {
	seen               map[domain.Flight]bool
	pending            []domain.Exit
	in                 integration
	planning           <-chan error
	draining, planOwed bool
	refillDue          bool
	lastRefill         time.Time
	tripped            string
	gate               domain.Gate
	waiting            int
}

// quiet is nothing running, waiting to integrate, integrating or planning.
func (st *rollState) quiet(running []domain.Flight) bool {
	return len(running) == 0 && len(st.pending) == 0 && st.in.done == nil && st.planning == nil
}

// reap reads the lanes still running, queueing the exits of those that
// ended, and takes the end of an integrator or orchestrator that has ended.
func (c Chain) reap(ctx context.Context, st *rollState, now time.Time) ([]domain.Flight, error) {
	exits := len(st.pending)
	running, err := c.fly(ctx, st.seen, &st.pending, st.in.done != nil)
	if err != nil {
		return nil, err
	}
	// A lane that ended freed a slot another repository may take now.
	st.refillDue = st.refillDue || len(st.pending) > exits
	if err := c.ended(ctx, st, now, len(running)); err != nil {
		return nil, err
	}
	c.planned(st)
	return running, nil
}

// settle hands the pending exits to an integrator once they have settled
// and none runs.
func (c Chain) settle(ctx context.Context, st *rollState, now time.Time, running int) error {
	if st.in.done != nil || !domain.Settle(st.pending, running, now) {
		return nil
	}
	var err error
	if st.in, err = c.startIntegration(ctx, st.pending, running); err != nil {
		return err
	}
	st.pending = nil
	return c.ended(ctx, st, now, running)
}

// ended applies the word of an integrator that has ended, if one has.
func (c Chain) ended(ctx context.Context, st *rollState, now time.Time, running int) error {
	had, owed, err := c.applyWord(ctx, &st.in, st.draining, now, running)
	if had {
		st.planOwed, st.refillDue = owed, true
	}
	return err
}

// planned takes the end of an orchestrator that has ended, if one has; a
// refill after it is due, to read its LAUNCH.
func (c Chain) planned(st *rollState) {
	if st.planning == nil {
		return
	}
	select {
	case err := <-st.planning:
		st.planning, st.refillDue = nil, true
		if err != nil {
			c.say("supervisor: the orchestrator ended badly: %v", err)
		}
	default:
	}
}

// pace reads the gate and starts the orchestrator when a plan is owed.
func (c Chain) pace(ctx context.Context, st *rollState, now time.Time, running int) error {
	var (
		owed bool
		err  error
	)
	if st.gate, owed, err = c.paced(ctx, now); err != nil {
		return err
	}
	st.planOwed = st.planOwed || owed
	// Beside an exit or an integrator too, and never beside another
	// plan: one owed meanwhile stays owed until this one ends (roll's doc).
	if st.gate.Open() && st.planOwed && st.planning == nil {
		c.slots(ctx, domain.Slots{Idle: domain.IdlePlanning, Running: running, At: now})
		st.planning, st.planOwed = c.Roll.Fresh.Start(ctx, domain.PassOrchestrator), false
		c.planned(st)
	}
	return nil
}

// refillIfDue refills when the gate is open and a refill is due or retried,
// answering the lanes running after it and whether the loop has emptied, said
// and done.
func (c Chain) refillIfDue(ctx context.Context, st *rollState, now time.Time, running []domain.Flight) ([]domain.Flight, bool, error) {
	// Beside a waiting exit too: the refill leaves only its lane's items.
	if !st.gate.Open() || !st.refillDue && now.Sub(st.lastRefill) < domain.RefillRetry {
		return running, false, nil
	}
	var err error
	if running, st.tripped, st.waiting, err = c.refill(ctx, st.seen, &st.pending, st.in); err != nil {
		return running, false, err
	}
	st.draining = st.tripped != ""
	st.lastRefill, st.refillDue = now, false
	if !st.draining && st.quiet(running) {
		c.emptied(ctx)
		return running, true, nil
	}
	return running, false, nil
}

// recordIdle records why the free slots are empty and, when the plan is
// what they wait for, asks for one on low demand.
func (c Chain) recordIdle(ctx context.Context, st *rollState, now time.Time, running int) {
	reading := domain.SlotsAt(domain.SlotFacts{
		Running: running, Exits: append(slices.Clone(st.in.exits), st.pending...), Integrating: st.in.done != nil,
		Waiting: st.waiting, Tripped: st.tripped, Gate: st.gate, LastRefill: st.lastRefill,
	}, now)
	c.slots(ctx, reading)
	// Never beside an integrator or an exit, whose integration owes a plan
	// anyway, nor beside a plan, which two orchestrators would race over.
	if !st.draining && reading.Idle == domain.IdlePlan && len(st.pending) == 0 && st.in.done == nil && st.planning == nil &&
		c.askLow(ctx, st.gate, st.tripped, running, now) {
		st.refillDue = true
	}
}

// integration is the integrator in flight: its end, origin/main's tip before
// it for the upgrade after, and the exits it was handed.
type integration struct {
	done   <-chan error
	before string
	exits  []domain.Exit
}

// startIntegration starts the integrator over the exits pending, with
// origin/main's tip before it for the upgrade after.
func (c Chain) startIntegration(ctx context.Context, pending []domain.Exit, running int) (integration, error) {
	c.say("supervisor: integrating %d exit(s); %d agent(s) still running", len(pending), running)
	before, err := c.beforeJudging(ctx)
	if err != nil {
		return integration{}, err
	}
	return integration{done: c.Roll.Fresh.Start(ctx, domain.PassIntegrator), before: before, exits: pending}, nil
}

// applyWord applies the word of an integrator that has ended, if one has, and
// clears in: it answers whether one had and, if so, whether a plan is owed. A
// stop while not draining is a hold on disk (roll's doc).
func (c Chain) applyWord(ctx context.Context, in *integration, draining bool, now time.Time, running int) (bool, bool, error) {
	if in.done == nil {
		return false, false, nil
	}
	var passErr error
	select {
	case passErr = <-in.done:
	default:
		return false, false, nil
	}
	// Whatever the integrator's word or end: what merged is GitHub's.
	branches := make([]string, 0, len(in.exits))
	for _, e := range in.exits {
		branches = append(branches, e.Branch)
	}
	for _, line := range c.Roll.Finish.Finish(ctx, branches) {
		c.say("integrate: %s", line)
	}
	decision, err := c.judged(ctx, in.before, passErr)
	*in = integration{}
	if err != nil {
		return false, false, err
	}
	stopped := decision.Action == domain.Stop
	if stopped && !draining {
		if _, err := c.Pacing.Update(ctx, func(p domain.Pacing) domain.Pacing { return p.Stopped(now) }); err != nil {
			return true, false, err
		}
		c.say("supervisor: stopped; refills held %dm, %d agent(s) still running", minutesUp(domain.DefaultHold), running)
	}
	return true, !draining && !stopped, nil
}

// paced reads the pacing state once a tick: it pays for a boost that ended
// with one compactor pass, takes a plan a planning pass left owed here, and
// answers the gate now and whether that plan is owed.
func (c Chain) paced(ctx context.Context, now time.Time) (domain.Gate, bool, error) {
	state, err := c.Pacing.Read(ctx)
	if err != nil {
		return domain.Gate{}, false, err
	}
	// A boost's lanes add most to AGENTS.md, so its end runs the compactor
	// once, here, to tidy what they left; clearing it first is the once.
	if state.BoostEnded(now) {
		if _, err := c.Pacing.Update(ctx, domain.Pacing.Unboost); err != nil {
			return domain.Gate{}, false, err
		}
		c.say("supervisor: the boost ended; the compactor runs once")
		if err := c.Roll.Fresh.Pass(ctx, domain.PassCompactor); err != nil {
			c.say("supervisor: the compactor ended badly: %v", err)
		}
	}
	// A planning pass that found this supervisor live left its plan here.
	owed := !state.PlanOwed.IsZero()
	if owed {
		if _, err := c.Pacing.Update(ctx, domain.Pacing.PlanPaid); err != nil {
			return domain.Gate{}, false, err
		}
		c.say("supervisor: a planning pass found the supervisor running; planning beside it")
	}
	return state.GateAt(now), owed, nil
}

// emptied counts a refill that left nothing running and started nothing, as
// the supervisor ends and hands the loop to its schedule.
func (c Chain) emptied(ctx context.Context) {
	if _, err := c.Pacing.Update(ctx, domain.Pacing.Empty); err != nil {
		c.say("supervisor: the empty refill could not be counted: %v", err)
	}
	c.say("supervisor: nothing running and nothing started; the schedule has it from here")
}

// lanes are the lanes whose exits it was handed or wait beside it, once each.
func (in integration) lanes(pending []domain.Exit) []string {
	var lanes []string
	for _, e := range append(slices.Clone(in.exits), pending...) {
		if !slices.Contains(lanes, e.Lane) {
			lanes = append(lanes, e.Lane)
		}
	}
	return lanes
}

// refill checks the fault ceiling, then has the fresh binary fill the free
// slots beside the lanes waiting for in (integration.lanes) and counts a refill
// that started anything as a started wave. It answers what runs after it, why
// refilling is over, empty while it is not, and how many items it left for the
// waiting lanes.
func (c Chain) refill(ctx context.Context, seen map[domain.Flight]bool, pending *[]domain.Exit, in integration) ([]domain.Flight, string, int, error) {
	r := c.Roll
	now := c.now()
	queued := in.done != nil
	before, err := r.Flights.Flights(ctx)
	if err != nil {
		return nil, "", 0, err
	}
	if tripped, why := domain.Tripped(before, now); tripped {
		message := "supervisor: " + why + "; refilling stopped, running agents finish"
		c.say("supervisor: %s", message)
		if err := c.Notifier.Notify(ctx, message); err != nil {
			c.say("supervisor: notify failed: %v", err)
		}
		running, err := c.fly(ctx, seen, pending, queued)
		return running, why, 0, err
	}
	// A lane that ended since this tick read the ledger, inside a pass the
	// tick ran, waits as any exit does: the refill sees only that its pid is
	// gone, and on 2026-10-18 started the finished branch again.
	if _, err := c.fly(ctx, seen, pending, queued); err != nil {
		return nil, "", 0, err
	}
	if err := r.Fresh.Refill(ctx, in.lanes(*pending)); err != nil {
		c.say("supervisor: the refill ended badly: %v", err)
	}
	after, err := r.Flights.Flights(ctx)
	if err != nil {
		return nil, "", 0, err
	}
	started := 0
	for _, f := range after {
		// Live is read, not kept: a flight is who started it and when.
		if !slices.ContainsFunc(before, func(b domain.Flight) bool { return b.Branch == f.Branch && b.PID == f.PID && b.At.Equal(f.At) }) {
			started++
		}
	}
	if started > 0 {
		c.say("supervisor: refilled %d slot(s)", started)
		if _, err := c.Pacing.Update(ctx, func(p domain.Pacing) domain.Pacing { return p.Started(now) }); err != nil {
			c.say("supervisor: the refill could not be counted: %v", err)
		}
	}
	left := 0
	if refilled, err := r.Flights.LastRefill(ctx); err == nil {
		left = refilled.Left[domain.LeftWaiting]
	}
	running, err := c.fly(ctx, seen, pending, queued)
	return running, "", left, err
}

// askLow runs one orchestrator pass while demand is low, the first tick the
// slots read the plan's, and answers whether it did. The next ask's time is
// written before the pass, so neither a second tick nor a restarted supervisor
// asks again within AskLowEvery; a fact unread is not low (LowDemandAt).
func (c Chain) askLow(ctx context.Context, gate domain.Gate, tripped string, running int, now time.Time) bool {
	facts := domain.DemandFacts{Gate: &gate, Tripped: tripped, CeilingRead: true, Running: running, RunningRead: true}
	if tasks, err := c.Roll.Tasks.SavedTasks(ctx); err == nil {
		facts.TasksRead = true
		for _, t := range tasks {
			if t.Demands() {
				facts.Created = append(facts.Created, t.Created)
			}
		}
	}
	if refilled, err := c.Roll.Flights.LastRefill(ctx); err == nil {
		facts.Refill, facts.Cap = &refilled, refilled.Cap
	}
	demand := domain.LowDemandAt(facts, now)
	if !demand.Low {
		return false
	}
	asked := false
	if _, err := c.Pacing.Update(ctx, func(p domain.Pacing) domain.Pacing {
		p, asked = p.AskLow(demand, now)
		return p
	}); err != nil {
		c.say("supervisor: the next low-demand ask could not be recorded, so nothing is asked: %v", err)
		return false
	}
	if !asked {
		return false
	}
	c.say("supervisor: demand is low; asking the orchestrator for work, at most once an hour")
	c.slots(ctx, domain.Slots{Idle: domain.IdlePlanning, Running: running, At: now})
	if err := c.Roll.Fresh.Pass(ctx, domain.PassOrchestrator); err != nil {
		c.say("supervisor: the orchestrator ended badly: %v", err)
	}
	return true
}

// slots records why the free slots are empty.
func (c Chain) slots(ctx context.Context, s domain.Slots) {
	if err := c.Roll.Slots.RecordSlots(ctx, s); err != nil {
		c.say("supervisor: why the slots are empty could not be recorded: %v", err)
	}
}

// fly reads the ledger against the run log and answers what still runs. An
// exit not seen before is said once and, where it ended with a run, owed an
// integration, queued where one is running; a nil pending is the recovery
// read, which owes none.
func (c Chain) fly(ctx context.Context, seen map[domain.Flight]bool, pending *[]domain.Exit, queued bool) ([]domain.Flight, error) {
	flights, err := c.Roll.Flights.Flights(ctx)
	if err != nil {
		return nil, err
	}
	ends, err := c.Roll.Ends.Ends(ctx)
	if err != nil {
		return nil, err
	}
	running, ended, vanished := domain.Fly(flights, ends)
	for _, f := range append(ended, vanished...) {
		f.Live = false
		if seen[f] {
			continue
		}
		seen[f] = true
		if pending == nil {
			continue
		}
		if endedBy(f, ended) {
			*pending = append(*pending, domain.Exit{Branch: f.Branch, Lane: f.Lane, At: c.now(), Queued: queued})
			c.say("supervisor: %s ended", f.Branch)
		} else {
			c.say("supervisor: %s ended without a run; Resumable decides it at the next refill", f.Branch)
		}
	}
	return running, nil
}

func endedBy(f domain.Flight, ended []domain.Flight) bool {
	for _, e := range ended {
		if e.Branch == f.Branch && e.At.Equal(f.At) {
			return true
		}
	}
	return false
}

// reexec replaces the supervisor with the build now at its path, as
// domain.Reexec decides: the same pid, so wave.pid and the chain state still
// name it, and its lanes run on.
func (c Chain) reexec(ctx context.Context, exits int, owed bool, running int) {
	image, onDisk, err := c.Roll.Image.Digests(ctx)
	if err != nil || !domain.Reexec(exits, owed, image, onDisk) {
		return
	}
	c.say("supervisor: cappy-worker at its path changed, %s to %s; replacing myself, %d agent(s) running on", image, onDisk, running)
	if err := c.Roll.Image.Exec(); err != nil {
		c.say("supervisor: re-exec failed; carrying on as this build: %v", err)
	}
}
