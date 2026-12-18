package app_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/app"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// world is the supervisor's ports over one fake clock: a ledger, the run
// log, and a fresh binary whose refill starts queued lanes into free slots.
// Each lane ends when ends says, which is what the run log then holds.
type world struct {
	l       *loop
	now     time.Time
	slots   int
	queue   []string
	endsAt  map[string]time.Duration // branch: how long after it started it ends
	flights []domain.Flight
	runs    []domain.End
	passes  []string
	refills int
	words   []string // the integrator's WAVE, one per pass, the last repeated
	ticks   int
	judged  int
	// saved is a task landing in the library this long in, which plans
	// planned: the plan step owes the plan, and the orchestrator queues it.
	saved   time.Duration
	planned []string
	// planFetches is how often the saved task's plan step fetched origin.
	planFetches int
	// slots is every slot reading the supervisor recorded, refilled the last
	// refill's decision.
	readings []domain.Slots
	refilled domain.Refilled
	// image is the build this process is and onDisk the one at its path,
	// which a merge's upgrade replaces swapAt in; execs is when the
	// supervisor re-exec'd, after how many passes, with how many running.
	image, onDisk string
	swapAt        time.Duration
	execs         []string
	// lanes is each branch's lane, "A" where none is named; integrateFor is
	// how long an integrator the supervisor starts runs, and integrations
	// each one running, by when it ends.
	lanes        map[string]string
	integrateFor time.Duration
	integrations []integration
	// planFor is how long an orchestrator the supervisor starts runs, and
	// owe each moment a planning pass leaves its plan to the supervisor.
	planFor time.Duration
	owe     []time.Duration
	// tasks is the saved-task library low demand reads.
	tasks []domain.SavedTask
	// endInPlan is a lane that ends while an orchestrator pass runs, and
	// planErr how an orchestrator pass ends.
	endInPlan string
	planErr   error

	// finished is the branches each integration handed Finish.
	finished []string
}

func (w *world) Finish(_ context.Context, branches []string) []string {
	w.finished = append(w.finished, strings.Join(branches, ","))
	return []string{"marked " + strings.Join(branches, ",")}
}

type integration struct {
	agent string
	due   time.Time
	done  chan error
}

func (w *world) Flights(context.Context) ([]domain.Flight, error) {
	return slices.Clone(w.flights), nil
}
func (w *world) Replace(_ context.Context, f []domain.Flight) error     { w.flights = f; return nil }
func (w *world) Ends(context.Context) ([]domain.End, error)             { return slices.Clone(w.runs), nil }
func (w *world) Refilled(_ context.Context, r domain.Refilled) error    { w.refilled = r; return nil }
func (w *world) LastRefill(context.Context) (domain.Refilled, error)    { return w.refilled, nil }
func (w *world) SavedTasks(context.Context) ([]domain.SavedTask, error) { return w.tasks, nil }
func (w *world) RecordSlots(_ context.Context, s domain.Slots) error {
	w.readings = append(w.readings, s)
	return nil
}

func (w *world) Pass(_ context.Context, agent string) error {
	w.passes = append(w.passes, agent+"@"+w.now.Sub(noon).String())
	w.finish(agent)
	if agent == domain.PassOrchestrator {
		return w.planErr
	}
	return nil
}

// finish is what a pass leaves behind when it ends.
func (w *world) finish(agent string) {
	if agent == domain.PassIntegrator {
		w.judged++
		w.l.wave = w.words[min(w.judged, len(w.words))-1]
	}
	if agent == domain.PassOrchestrator {
		w.queue, w.planned = append(w.queue, w.planned...), nil
		for i, f := range w.flights {
			if f.Live && f.Branch == w.endInPlan {
				w.flights[i].Live = false
				w.runs = append(w.runs, domain.End{Branch: f.Branch, StartedAt: f.At.Add(time.Second), FinishedAt: w.now})
			}
		}
	}
}

// Start runs the pass as Pass does, its end arriving once the clock reaches
// integrateFor, or for an orchestrator planFor, later: at once, on the tick it
// started, where that is zero.
func (w *world) Start(ctx context.Context, agent string) <-chan error {
	done := make(chan error, 1)
	takes := w.integrateFor
	if agent == domain.PassOrchestrator {
		takes = w.planFor
	}
	if takes == 0 {
		done <- w.Pass(ctx, agent)
		return done
	}
	w.passes = append(w.passes, agent+"@"+w.now.Sub(noon).String())
	w.integrations = append(w.integrations, integration{agent: agent, due: w.now.Add(takes), done: done})
	return done
}

func (w *world) lane(branch string) string {
	if lane, ok := w.lanes[branch]; ok {
		return lane
	}
	return "A"
}

func (w *world) running() int {
	n := 0
	for _, f := range w.flights {
		if f.Live {
			n++
		}
	}
	return n
}

// Refill starts queued lanes into free slots, in order, leaving a lane that
// is waiting, as Service.Refill does by repository.
func (w *world) Refill(_ context.Context, waiting []string) error {
	w.refills++
	w.refilled = domain.Refilled{At: w.now, Cap: w.slots, Left: map[domain.Left]int{}}
	var left []string
	for _, b := range w.queue {
		switch {
		case slices.Contains(waiting, w.lane(b)):
			left = append(left, b)
			w.refilled.Left[domain.LeftWaiting]++
		case w.running() < w.slots:
			w.flights = append(w.flights, domain.Flight{Branch: b, Lane: w.lane(b), PID: len(w.flights) + 100, At: w.now, Live: true})
		default:
			left = append(left, b)
		}
	}
	w.queue = left
	return nil
}

func (w *world) Digests(context.Context) (string, string, error) { return w.image, w.onDisk, nil }

// Exec is the new image taking over the same pid: the loop carries on in the
// test, now as the build at its path.
func (w *world) Exec() error {
	w.execs = append(w.execs, fmt.Sprintf("@%v after %d pass(es), %d running", w.now.Sub(noon), len(w.passes), w.running()))
	w.image = w.onDisk
	return nil
}

// sleep advances the clock and ends every lane whose time has come.
func (w *world) sleep(_ context.Context, d time.Duration) error {
	if w.ticks++; w.ticks > 24*60 {
		return errors.New("the supervisor never finished")
	}
	w.now = w.now.Add(d)
	if w.swapAt > 0 && !w.now.Before(noon.Add(w.swapAt)) {
		w.onDisk = "new"
	}
	if w.saved > 0 && !w.now.Before(noon.Add(w.saved)) {
		w.saved = 0
		defer func(before int) { w.planFetches = w.l.fetches - before }(w.l.fetches)
		if err := rolling(w, &bytes.Buffer{}).Run(context.Background(), domain.StepPlan); err != nil {
			return err
		}
	}
	running := w.integrations[:0]
	for _, in := range w.integrations {
		if w.now.Before(in.due) {
			running = append(running, in)
			continue
		}
		w.finish(in.agent)
		in.done <- nil
	}
	w.integrations = running
	for len(w.owe) > 0 && !w.now.Before(noon.Add(w.owe[0])) {
		w.owe = w.owe[1:]
		w.l.pacing = w.l.pacing.OwePlan(w.now)
	}
	for i, f := range w.flights {
		if f.Live && !w.now.Before(f.At.Add(w.endsAt[f.Branch])) {
			w.flights[i].Live = false
			w.runs = append(w.runs, domain.End{Branch: f.Branch, StartedAt: f.At.Add(time.Second), FinishedAt: w.now})
		}
	}
	return nil
}

func (w *world) startedAt(branch string) (time.Duration, bool) {
	for _, f := range w.flights {
		if f.Branch == branch {
			return f.At.Sub(noon), true
		}
	}
	return 0, false
}

func rolling(w *world, out *bytes.Buffer) app.Chain {
	c := chainOf(w.l, out)
	c.Roll = app.Roll{Flights: w, Ends: w, Fresh: w, Image: w, Slots: w, Tasks: w, Finish: w}
	c.Sleep = w.sleep
	c.Now = func() time.Time { return w.now }
	return c
}

func newWorld(slots int, words []string, queue ...string) *world {
	return &world{l: &loop{}, now: noon, slots: slots, queue: queue, words: words, endsAt: map[string]time.Duration{}}
}

// A lane that ends is refilled while the slow one still runs: the integrator
// and then the orchestrator run on the debounce, and c starts beside b.
func TestTheSupervisorRefillsOneExitWhileTheOthersRun(t *testing.T) {
	w := newWorld(2, []string{"continue"}, "a", "b", "c")
	w.endsAt = map[string]time.Duration{"a": 20 * time.Minute, "b": 3 * time.Hour, "c": time.Hour}
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	at, ok := w.startedAt("c")
	if !ok || at >= 3*time.Hour {
		t.Fatalf("c started at %v (%v), want before b ended at 3h\n%s", at, ok, out.String())
	}
	if want := 20*time.Minute + domain.Debounce; at != want {
		t.Errorf("c started at %v, want the exit's debounce later, %v", at, want)
	}
	if !strings.HasPrefix(strings.Join(w.passes, " "), "work-integrator@30m0s work-orchestrator@30m0s") {
		t.Errorf("passes = %v, want the integrator then the orchestrator, serially, after the debounce", w.passes)
	}
	if !w.l.released || len(w.l.ran) != 0 || len(w.l.detached) != 0 {
		t.Errorf("released %v, ran %v, detached %v: a supervisor integrates itself and hands the schedule nothing", w.l.released, w.l.ran, w.l.detached)
	}
	if !strings.Contains(out.String(), "nothing running and nothing started") {
		t.Errorf("out = %s", out.String())
	}
}

// Exits minutes apart pay for one integrator, not one each.
func TestExitsInsideTheDebouncePayForOneIntegrator(t *testing.T) {
	w := newWorld(3, []string{"continue"}, "a", "b", "c")
	w.endsAt = map[string]time.Duration{"a": 20 * time.Minute, "b": 25 * time.Minute, "c": 2 * time.Hour}
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "integrating 2 exit(s); 1 agent(s) still running") {
		t.Fatalf("a and b were not batched:\n%s", out.String())
	}
	if got := w.passes[0]; got != "work-integrator@30m0s" {
		t.Errorf("first pass = %s, want the integrator a's debounce after its exit", got)
	}
}

// A stop holds refills and drains nothing: c waits while the hold stands, no
// orchestrator runs on the stop, and b's exit's continue lifts the hold, so c
// starts on that integration and not when the hold would have run out.
func TestAStopHoldsRefillsUntilTheNextContinue(t *testing.T) {
	w := newWorld(2, []string{"stop", "continue"}, "a", "b", "c")
	w.endsAt = map[string]time.Duration{"a": 20 * time.Minute, "b": 40 * time.Minute, "c": time.Hour}
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if at, ok := w.startedAt("c"); !ok || at != 40*time.Minute {
		t.Fatalf("c started at %v (%v), want on b's integration at 40m, long before the hold ran out:\n%s", at, ok, out.String())
	}
	if !strings.HasPrefix(strings.Join(w.passes, " "), "work-integrator@30m0s work-integrator@40m0s work-orchestrator@40m0s") {
		t.Errorf("passes = %v, want no plan on the stop and one on the continue", w.passes)
	}
	if strings.Contains(out.String(), "drain") {
		t.Errorf("a stop drained:\n%s", out.String())
	}
}

// A stop with nothing else running does not end the supervisor: it waits the
// hold out and refills from the last plan, so work is not left to the clock.
func TestAStopWithNothingRunningWaitsTheHoldOut(t *testing.T) {
	w := newWorld(1, []string{"stop"}, "a", "b")
	w.endsAt = map[string]time.Duration{"a": 20 * time.Minute, "b": time.Hour}
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if at, ok := w.startedAt("b"); !ok || at != 20*time.Minute+domain.DefaultHold {
		t.Fatalf("b started at %v (%v), want when the stop's hold ran out:\n%s", at, ok, out.String())
	}
	for _, p := range w.passes {
		if strings.HasPrefix(p, domain.PassOrchestrator) {
			t.Errorf("an orchestrator ran after a stop: %v", w.passes)
		}
	}
}

// A hold is read before a refill, and lanes wait out the hold beside it.
func TestAHoldIsReadBeforeTheRefill(t *testing.T) {
	w := newWorld(2, []string{"hold 90", "continue"}, "a", "b", "c")
	w.endsAt = map[string]time.Duration{"a": 20 * time.Minute, "b": 4 * time.Hour, "c": time.Hour}
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if at, _ := w.startedAt("c"); at < 30*time.Minute+90*time.Minute {
		t.Fatalf("c started at %v, inside the hold:\n%s", at, out.String())
	}
}

// A boost's end runs the compactor once, to tidy what its lanes added to
// AGENTS.md, and clears the boost so the next tick does not run it again.
func TestTheEndOfABoostRunsTheCompactorOnce(t *testing.T) {
	w := newWorld(1, []string{"continue"}, "a")
	w.endsAt = map[string]time.Duration{"a": 2 * time.Hour}
	w.l.pacing = domain.Pacing{BoostUntil: noon.Add(time.Hour), BoostCap: 3}
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	var compactions []string
	for _, p := range w.passes {
		if strings.HasPrefix(p, domain.PassCompactor+"@") {
			compactions = append(compactions, p)
		}
	}
	if len(compactions) != 1 || compactions[0] != domain.PassCompactor+"@1h0m0s" {
		t.Fatalf("compactor passes = %v, want one as the boost ended:\n%s", compactions, out.String())
	}
	if !w.l.pacing.BoostUntil.IsZero() {
		t.Fatalf("the ended boost is still written down: %v", w.l.pacing.BoostUntil)
	}
}

// A killed supervisor's successor finds what still runs from the ledger and
// the run log, and integrates nothing for an exit its predecessor saw.
func TestARestartedSupervisorRecoversTheRunningAgents(t *testing.T) {
	w := newWorld(2, []string{"continue"})
	earlier := noon.Add(-time.Hour)
	w.flights = []domain.Flight{
		{Branch: "a", PID: 7, At: earlier, Live: true},
		{Branch: "z", PID: 8, At: earlier},
	}
	w.runs = []domain.End{{Branch: "z", StartedAt: earlier.Add(time.Second), FinishedAt: noon.Add(-time.Minute)}}
	w.endsAt = map[string]time.Duration{"a": 2 * time.Hour}
	w.tasks = recentTask // the free slot would otherwise ask for low-demand work
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "recovered 1 running agent(s)") {
		t.Fatalf("out = %s", out.String())
	}
	if strings.Contains(out.String(), "z ended") {
		t.Error("an exit the killed supervisor saw was said again")
	}
	if len(w.passes) == 0 || w.passes[0] != "work-integrator@1h0m0s" {
		t.Errorf("passes = %v, want the first integration when a ends, an hour in", w.passes)
	}
}

// One item started three times in an hour is a fault: refilling stops, the
// operator is told, and what runs finishes.
func TestTheLaunchCeilingStopsRefillingWithANotifyLine(t *testing.T) {
	w := newWorld(2, []string{"continue"}, "y")
	for i := range 3 {
		w.flights = append(w.flights, domain.Flight{Branch: "x", PID: i + 1, At: noon.Add(time.Duration(i-3) * 10 * time.Minute)})
	}
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if w.refills != 0 || len(w.l.notified) != 1 || !strings.Contains(w.l.notified[0], "x started 3 times in an hour") {
		t.Fatalf("refills %d, notified %v", w.refills, w.l.notified)
	}
}

// A merge's upgrade replacing the binary at the supervisor's path is picked
// up at the next tick with no exit waiting, while its lanes run on: they are
// processes of their own, recovered from the ledger by the image it becomes.
// An unchanged binary is never re-exec'd onto.
func TestTheSupervisorReplacesItselfWhenItsBinaryChanges(t *testing.T) {
	w := newWorld(2, []string{"continue"}, "a", "b")
	w.endsAt = map[string]time.Duration{"a": 3 * time.Hour, "b": 3 * time.Hour}
	w.image, w.onDisk, w.swapAt = "old", "old", 30*time.Minute
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if want := []string{"@30m0s after 0 pass(es), 2 running"}; !slices.Equal(w.execs, want) {
		t.Fatalf("execs = %v, want %v\n%s", w.execs, want, out.String())
	}
	if !strings.Contains(out.String(), "old to new") {
		t.Errorf("the re-exec did not say from which build to which:\n%s", out.String())
	}

	same := newWorld(2, []string{"continue"}, "a", "b")
	same.endsAt = w.endsAt
	same.image, same.onDisk = "old", "old"
	if err := rolling(same, &bytes.Buffer{}).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if len(same.execs) != 0 {
		t.Errorf("an unchanged binary was re-exec'd onto: %v", same.execs)
	}
}

// A binary replaced while an exit waits for its integration waits too: the
// exit is only in this process's memory, so the image changes after the
// integrator and the plan it owes, never between them.
func TestTheSupervisorDefersItsReplacementPastAWaitingIntegration(t *testing.T) {
	w := newWorld(2, []string{"continue"}, "a", "b", "c")
	w.endsAt = map[string]time.Duration{"a": 20 * time.Minute, "b": 3 * time.Hour, "c": 3 * time.Hour}
	w.image, w.onDisk, w.swapAt = "old", "old", 21*time.Minute
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if len(w.execs) != 1 || w.execs[0] != "@30m0s after 2 pass(es), 2 running" {
		t.Fatalf("execs = %v, want one at the integration's tick after it and its plan; passes %v\n%s", w.execs, w.passes, out.String())
	}
}

// An integrator in flight defers the replacement as a waiting exit does: its
// decision is applied by the process that started it.
func TestTheSupervisorDefersItsReplacementPastARunningIntegrator(t *testing.T) {
	w := newWorld(2, []string{"continue"}, "a", "b", "c")
	w.endsAt = map[string]time.Duration{"a": 20 * time.Minute, "b": 3 * time.Hour, "c": 3 * time.Hour}
	w.image, w.onDisk, w.swapAt = "old", "old", 31*time.Minute
	w.integrateFor = 30 * time.Minute
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if len(w.execs) != 1 || w.execs[0] != "@1h0m0s after 2 pass(es), 2 running" {
		t.Fatalf("execs = %v, want one once the integrator ended and its plan ran; passes %v\n%s", w.execs, w.passes, out.String())
	}
}

// The integrator runs beside the supervisor, which keeps refilling every
// repository no exit waits in, and an exit seen while it runs is the next
// integration's at once, with no second debounce.
func TestTheSupervisorRefillsWhileTheIntegratorRuns(t *testing.T) {
	w := newWorld(2, []string{"continue"}, "a", "b", "c", "d")
	w.lanes = map[string]string{"b": "B", "c": "C"}
	w.endsAt = map[string]time.Duration{"a": 20 * time.Minute, "b": 3 * time.Hour, "c": 20 * time.Minute, "d": time.Hour}
	w.integrateFor = 90 * time.Minute
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if at, _ := w.startedAt("c"); at != 20*time.Minute {
		t.Errorf("c started at %v, want beside a's waiting exit at 20m, since its repository waits for nothing", at)
	}
	if at, _ := w.startedAt("d"); at != 2*time.Hour {
		t.Errorf("d started at %v, want when a's integration ended at 2h, and not before: a's repository waited", at)
	}
	if !strings.HasPrefix(strings.Join(w.passes, " "), "work-integrator@30m0s work-integrator@2h0m0s") {
		t.Errorf("passes = %v, want c's exit, seen at 40m mid-integration, integrated as the first ended", w.passes)
	}
	var waited bool
	for _, s := range w.readings {
		waited = waited || s.Idle == domain.IdleIntegrating && s.Waiting == 1 && s.Until.IsZero() && s.At.Equal(noon.Add(time.Hour))
	}
	if !waited {
		t.Errorf("no reading at 1h said d waits on an integration in flight: %+v", w.readings)
	}
}

// A task saved while the supervisor runs is planned by it, not
// left for the lane that ends next: the plan step owes it and runs nothing,
// and the supervisor plans and refills the free slot on its next tick.
// An orchestrator that ends badly is said, and the refill after it still
// reads the LAUNCH it left.
func TestAnOrchestratorThatEndsBadlyIsSaidAndRefilledAfter(t *testing.T) {
	w := newWorld(2, []string{"continue"}, "a")
	w.endsAt = map[string]time.Duration{"a": 3 * time.Hour, "c": time.Hour}
	w.saved, w.planned = 20*time.Minute, []string{"c"}
	w.l.live, w.tasks = true, recentTask
	w.planErr = errors.New("agent exited 1")
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if want := "supervisor: the orchestrator ended badly: agent exited 1"; !strings.Contains(out.String(), want) {
		t.Errorf("output lacks %q:\n%s", want, out.String())
	}
	if at, ok := w.startedAt("c"); !ok || at != 20*time.Minute {
		t.Errorf("c started at %v (%v), want on the tick the orchestrator ended", at, ok)
	}
}

func TestATaskSavedBesideTheSupervisorIsPlannedIntoAFreeSlot(t *testing.T) {
	w := newWorld(2, []string{"continue"}, "a")
	w.endsAt = map[string]time.Duration{"a": 3 * time.Hour, "c": time.Hour}
	w.saved, w.planned = 20*time.Minute, []string{"c"}
	w.l.live, w.tasks = true, recentTask
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if at, ok := w.startedAt("c"); !ok || at != 20*time.Minute {
		t.Fatalf("c started at %v (%v), want on the tick the task was saved\n%s", at, ok, out.String())
	}
	if len(w.passes) == 0 || w.passes[0] != "work-orchestrator@20m0s" {
		t.Errorf("passes = %v, want the supervisor's orchestrator first, at 20m", w.passes)
	}
	if w.planFetches != 0 || len(w.l.ran)+len(w.l.detached) != 0 {
		t.Errorf("fetched %d, ran %v, detached %v: an owed plan chains no second supervisor", w.planFetches, w.l.ran, w.l.detached)
	}
	if !w.l.pacing.PlanOwed.IsZero() {
		t.Errorf("the plan is still owed after the supervisor paid it: %v", w.l.pacing.PlanOwed)
	}
}

// A plan owed while an integrator runs starts at once beside it: the
// integrator writes WAVE and NOTIFY, the orchestrator PLAN and LAUNCH, and a
// plan that starved behind integrations held stale lanes for hours.
func TestAPlanOwedWhileTheIntegratorRunsStartsBesideIt(t *testing.T) {
	w := newWorld(2, []string{"continue"}, "a", "b")
	w.lanes = map[string]string{"b": "B", "c": "C"}
	w.endsAt = map[string]time.Duration{"a": 20 * time.Minute, "b": 3 * time.Hour, "c": time.Hour}
	w.integrateFor = 90 * time.Minute
	w.saved, w.planned = 40*time.Minute, []string{"c"}
	w.l.live = true
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(strings.Join(w.passes, " "), "work-integrator@30m0s work-orchestrator@40m0s") {
		t.Fatalf("passes = %v, want the owed plan at 40m, inside the integration ending at 2h\n%s", w.passes, out.String())
	}
	if at, ok := w.startedAt("c"); !ok || at != 40*time.Minute {
		t.Errorf("c started at %v (%v), want on the refill after its plan, at 40m", at, ok)
	}
}

// Plans owed while one runs are one more, run when it ends, not one each
// and not beside it.
func TestPlansOwedWhileOneRunsCoalesceIntoOneAfter(t *testing.T) {
	w := newWorld(2, []string{"continue"}, "a")
	w.endsAt = map[string]time.Duration{"a": 3 * time.Hour}
	w.planFor = 30 * time.Minute
	w.owe = []time.Duration{20 * time.Minute, 30 * time.Minute, 35 * time.Minute}
	w.tasks = recentTask
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	var plans []string
	for _, p := range w.passes {
		if strings.HasPrefix(p, domain.PassOrchestrator) {
			plans = append(plans, p)
		}
	}
	if want := []string{"work-orchestrator@20m0s", "work-orchestrator@50m0s"}; !slices.Equal(plans[:min(2, len(plans))], want) || slices.Contains(plans, "work-orchestrator@1h20m0s") {
		t.Fatalf("plans = %v, want %v and no third\n%s", plans, want, out.String())
	}
}

// A lane that ends while the orchestrator plans is an exit to the refill
// right after it, which leaves its lane waiting: on 2026-10-18 a lane ended
// inside the supervisor's planning pass, the refill read only that its pid
// was gone, and started the finished branch again.
func TestALaneThatEndsDuringAPlanWaitsAtTheRefillAfterIt(t *testing.T) {
	w := newWorld(2, []string{"continue"}, "a")
	w.endsAt = map[string]time.Duration{"a": 3 * time.Hour}
	w.saved, w.planned, w.endInPlan = 20*time.Minute, []string{"a"}, "a"
	w.l.live = true
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	for _, f := range w.flights {
		if f.Branch == "a" && f.At.Sub(noon) == 20*time.Minute {
			t.Fatalf("a started again at 20m, the refill after the plan it ended in\n%s", out.String())
		}
	}
	if !strings.Contains(out.String(), "supervisor: a ended") {
		t.Errorf("a's exit was never said\n%s", out.String())
	}
}

// The lanes an integration was handed are marked once its integrator ends,
// whatever its word.
func TestAnIntegrationMarksTheLanesItWasHanded(t *testing.T) {
	w := newWorld(3, []string{"stop"}, "a", "b")
	w.endsAt = map[string]time.Duration{"a": 20 * time.Minute, "b": 25 * time.Minute}
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(w.finished, " "); got != "a,b" {
		t.Fatalf("finished %q, want a and b once, after their integration\n%s", got, out.String())
	}
	if !strings.Contains(out.String(), "integrate: marked a,b") {
		t.Errorf("what the marking said was not said:\n%s", out.String())
	}
}

// recentTask keeps demand from being low at noon, for a test about something else.
var recentTask = []domain.SavedTask{{Created: noon}}

// asks is the orchestrator passes the supervisor ran before its first
// integrator, which owes a plan of its own.
func (w *world) asks() []string {
	var asks []string
	for _, p := range w.passes {
		if strings.HasPrefix(p, domain.PassIntegrator) {
			break
		}
		if strings.HasPrefix(p, domain.PassOrchestrator) {
			asks = append(asks, p)
		}
	}
	return asks
}

// With demand low in the afternoon, a slot free and the plan's work running,
// the supervisor asks the orchestrator once, on the first tick, and records
// when it may ask next; every later tick of the half hour asks nothing.
func TestLowDemandAsksTheOrchestratorOnceAnHour(t *testing.T) {
	w := newWorld(2, []string{"continue"}, "a")
	w.endsAt = map[string]time.Duration{"a": 30 * time.Minute}
	w.now = noon.Add(3 * time.Hour)
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if asks := w.asks(); !slices.Equal(asks, []string{"work-orchestrator@3h0m0s"}) {
		t.Fatalf("asks = %v, want one at 15:00\n%s", asks, out.String())
	}
	if want := noon.Add(3*time.Hour + domain.AskLowEvery); !w.l.pacing.AskedLow.Equal(want) {
		t.Errorf("next ask at %v, want %v", w.l.pacing.AskedLow, want)
	}
}

// Demand that is not low and an ask within the hour by a supervisor before
// this one ask nothing; a live hold asks nothing until it ends.
func TestNoLowDemandAsksNothing(t *testing.T) {
	night := noon.Add(11 * time.Hour)
	for name, tc := range map[string]struct {
		at     time.Time
		pacing domain.Pacing
		tasks  []domain.SavedTask
		want   []string
	}{
		"a task saved":  {at: night, tasks: []domain.SavedTask{{Created: night.Add(-time.Hour)}}},
		"held":          {at: night, pacing: domain.Pacing{HoldUntil: night.Add(9 * time.Hour)}, want: []string{"work-orchestrator@20h0m0s"}},
		"already asked": {at: night, pacing: domain.Pacing{AskedLow: night.Add(time.Hour)}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(2, []string{"continue"}, "a")
			w.endsAt = map[string]time.Duration{"a": 30 * time.Minute}
			w.now, w.l.pacing, w.tasks = tc.at, tc.pacing, tc.tasks
			var out bytes.Buffer
			if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
				t.Fatal(err)
			}
			if asks := w.asks(); !slices.Equal(asks, tc.want) {
				t.Errorf("asks = %v, want %v\n%s", asks, tc.want, out.String())
			}
		})
	}
}

// A refill is the wave's own decision, dry: live flights hold their slots and
// are not started again, and the quota floor blocks it outright.
func TestARefillFillsOnlyTheFreeSlots(t *testing.T) {
	ledger := &world{flights: []domain.Flight{{Branch: "a", PID: 9, At: noon, Live: true}}}
	var lanes detacher
	s := service(plan{item("a"), item("b"), item("c")}, &trees{}, &agents{}, rotation{{Name: "one"}, {Name: "two"}})
	wave, err := s.Refill(context.Background(), ledger, &lanes)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(lanes.started, []string{"b"}) || len(wave.Started) != 1 {
		t.Fatalf("started %v, want b beside the running a in a cap of two", lanes.started)
	}
	if len(ledger.flights) != 2 || ledger.flights[1].Branch != "b" || ledger.flights[1].PID != 4242 {
		t.Errorf("ledger = %+v", ledger.flights)
	}
	r := ledger.refilled
	if r.Cap != 2 || r.Started != 1 || r.Left[domain.LeftRunning] != 1 || r.Left[domain.LeftCapacity] != 1 {
		t.Errorf("refilled = %+v, want b started, a running and c at capacity in a cap of two", r)
	}
}

// While an exit waits out the debounce the slots say so, until when; after
// the integration and refill, the plan is what is left.
func TestTheSupervisorSaysWhyItsSlotsAreEmpty(t *testing.T) {
	w := newWorld(2, []string{"continue"}, "a", "b", "c")
	w.endsAt = map[string]time.Duration{"a": 20 * time.Minute, "b": 3 * time.Hour, "c": time.Hour}
	w.integrateFor = 5 * time.Minute
	var out bytes.Buffer
	if err := rolling(w, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	var waited, integrated, planned, plan bool
	for _, s := range w.readings {
		switch {
		case s.Idle == domain.IdleIntegrating && s.Until.Equal(noon.Add(20*time.Minute+domain.Debounce)):
			waited = waited || s.Exits == 1 && s.Running == 1 && s.Waiting == 1
		case s.Idle == domain.IdleIntegrating && s.Until.IsZero():
			integrated = true
		case s.Idle == domain.IdlePlanning:
			planned = true
		case s.Idle == domain.IdlePlan:
			plan = !s.Until.IsZero()
		}
	}
	if !waited || !integrated || !planned || !plan {
		t.Errorf("waited %v, integrated %v, planned %v, plan %v in %+v", waited, integrated, planned, plan, w.readings)
	}
}

// The next item of a lane whose finished item waits for integration waits
// too; another lane starts beside the integrator, in the same repository.
func TestARefillSkipsOnlyTheLaneAnExitWaitsIn(t *testing.T) {
	ledger := &world{}
	var d detacher
	s := service(plan{item("a"), {Branch: "b", Lane: "B", Request: "do b"}}, &trees{}, &agents{}, rotation{{Name: "one"}, {Name: "two"}})
	s.Lanes = append(s.Lanes.(lanes), domain.Lane{ID: "B", Repos: []string{project.Name}})
	s.Waiting = []string{"A"}
	if _, err := s.Refill(context.Background(), ledger, &d); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.started, []string{"b"}) || ledger.refilled.Left[domain.LeftWaiting] != 1 {
		t.Fatalf("started %v, refilled %+v; want b beside the integration and a waiting for it", d.started, ledger.refilled)
	}
}

// An item whose pull request merged, its branch and tree deleted by the
// integrator, stays in LAUNCH until the next plan: every refill leaves it as
// merged and starts nothing for the fault ceiling to count (2026-10-16, when
// it was relaunched three times an hour until Tripped stopped the loop).
func TestAMergedItemLeftInThePlanIsNeverRelaunched(t *testing.T) {
	ledger := &world{}
	var d detacher
	s := service(plan{item("a"), item("b")}, &trees{}, &agents{}, rotation{{Name: "one"}, {Name: "two"}})
	s.PullRequests, s.Sessions = landed{"a": "https://github.com/morris-frank/cappy/pull/1091"}, occupancy(domain.Vacant)
	for range 4 {
		if _, err := s.Refill(context.Background(), ledger, &d); err != nil {
			t.Fatal(err)
		}
		if ledger.refilled.Left[domain.LeftMerged] != 1 {
			t.Fatalf("refilled %+v, want a left as merged", ledger.refilled)
		}
	}
	if slices.Contains(d.started, "a") {
		t.Fatalf("started %v, want a never relaunched", d.started)
	}
	if tripped, why := domain.Tripped(ledger.flights, time.Now()); tripped {
		t.Errorf("tripped: %s", why)
	}
}

func TestTheQuotaFloorBlocksARefill(t *testing.T) {
	ledger := &world{}
	var lanes detacher
	s := service(plan{item("a")}, &trees{}, &agents{}, rotation{{Name: "one", SessionKnown: true, SessionLeft: 0.05}})
	wave, err := s.Refill(context.Background(), ledger, &lanes)
	if err != nil {
		t.Fatal(err)
	}
	if len(lanes.started) != 0 || len(ledger.flights) != 0 || !strings.Contains(wave.Capacity.Reason, "below the 10% floor") {
		t.Fatalf("started %v under the floor (%q)", lanes.started, wave.Capacity.Reason)
	}
}

type detacher struct{ started []string }

func (d *detacher) Detach(_ context.Context, item domain.Item) (int, error) {
	d.started = append(d.started, item.Branch)
	return 4242, nil
}

// A refill reads demand itself: with the gate open and no task
// saved recently, a refactor item fills the free slot; a task saved an hour
// ago leaves it for low demand only, and an idle one saved an hour ago does
// not, being no demand itself.
func TestARefillStartsARefactorItemOnlyWhileDemandIsLow(t *testing.T) {
	for _, c := range []struct {
		name   string
		saved  time.Time
		starts bool
	}{
		{"quiet", night.Add(-5 * time.Hour), true},
		{"a task saved an hour ago", night.Add(-time.Hour), false},
		{"an idle task saved an hour ago", night.Add(-time.Hour), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			ledger := &world{}
			var lanes detacher
			s := service(plan{item("refactor/tidy")}, &trees{}, &agents{}, nil)
			s.Tasks = library{tasks: []domain.SavedTask{{ID: "t", Created: c.saved, Idle: strings.HasPrefix(c.name, "an idle")}}}
			s.Gate, s.Now = &domain.Gate{}, func() time.Time { return night }
			if _, err := s.Refill(context.Background(), ledger, &lanes); err != nil {
				t.Fatal(err)
			}
			if started := len(lanes.started) == 1; started != c.starts {
				t.Fatalf("started %v, want started %v (refilled %+v)", lanes.started, c.starts, ledger.refilled)
			}
			if !c.starts && ledger.refilled.Left[domain.LeftLowDemand] != 1 {
				t.Errorf("refilled = %+v, want the item left for low demand only", ledger.refilled)
			}
		})
	}
}
