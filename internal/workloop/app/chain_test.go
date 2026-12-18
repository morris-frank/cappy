package app_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/app"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// loop is every port of the chain at once, recording what each step did.
type loop struct {
	pacing   domain.Pacing
	live     bool
	killedAt time.Time
	claimed  int
	released bool
	waveLog  []string

	ran, detached []domain.Step
	fetchFails    int
	fetches       int
	openPRs       int

	planned      bool
	wave, notify string
	cleared      bool
	notified     []string
	would        int
	left         map[domain.Left]int
	wouldErr     error
	// refills is every refill record the chain wrote.
	refills         []domain.Refilled
	passes          []string
	passErr         error
	slept           []time.Duration
	held, released2 bool
	// writes is the WAVE and NOTIFY the integrator leaves on its way out.
	writes [2]string
	// states is every phase the chain recorded, in order.
	states []domain.ChainState
	// tips is origin/main before and after the integrator, changed what
	// moved between them, and upgrades how often the loop was moved.
	tips       []string
	changed    []string
	upgrades   int
	upgradeErr error
	// snapshots is every time PLAN was copied, snapshotErr a failing copy.
	snapshots   []time.Time
	snapshotErr error
}

func (l *loop) Snapshot(_ context.Context, at time.Time) error {
	l.snapshots = append(l.snapshots, at)
	return l.snapshotErr
}

func (l *loop) Tip(context.Context) (string, error) {
	if len(l.tips) == 0 {
		return "a1", nil
	}
	tip := l.tips[0]
	if len(l.tips) > 1 {
		l.tips = l.tips[1:]
	}
	return tip, nil
}
func (l *loop) Changed(context.Context, string, string) ([]string, error) { return l.changed, nil }
func (l *loop) Upgrade(context.Context) error                             { l.upgrades++; return l.upgradeErr }

func (l *loop) Record(_ context.Context, state domain.ChainState) error {
	l.states = append(l.states, state)
	return nil
}

func (l *loop) phases() []domain.Phase {
	var phases []domain.Phase
	for _, s := range l.states {
		phases = append(phases, s.Phase)
	}
	return phases
}

func (l *loop) Read(context.Context) (domain.Pacing, error) { return l.pacing, nil }
func (l *loop) Update(_ context.Context, change func(domain.Pacing) domain.Pacing) (domain.Pacing, error) {
	l.pacing = change(l.pacing)
	return l.pacing, nil
}
func (l *loop) Live(context.Context) (bool, time.Time, error) { return l.live, l.killedAt, nil }
func (l *loop) Claim(_ context.Context, pid int) error        { l.claimed = pid; return nil }
func (l *loop) Release(context.Context) error                 { l.released = true; return nil }
func (l *loop) Log(_ context.Context, line string) error {
	l.waveLog = append(l.waveLog, line)
	return nil
}

func (l *loop) Run(_ context.Context, step domain.Step) error {
	l.ran = append(l.ran, step)
	return nil
}

func (l *loop) Detach(_ context.Context, step domain.Step) (int, error) {
	l.detached = append(l.detached, step)
	return 4242, nil
}

func (l *loop) Fetch(context.Context) error {
	l.fetches++
	if l.fetches <= l.fetchFails {
		return errors.New("could not resolve hostname github.com")
	}
	return nil
}
func (l *loop) OpenPullRequests(context.Context) (int, error) { return l.openPRs, nil }
func (l *loop) Planned(context.Context) (bool, error)         { return l.planned, nil }
func (l *loop) ClearDecision(context.Context) error {
	l.cleared, l.wave, l.notify = true, "", ""
	return nil
}
func (l *loop) Decision(context.Context) (string, string, error) { return l.wave, l.notify, nil }
func (l *loop) Notify(_ context.Context, message string) error {
	l.notified = append(l.notified, message)
	return nil
}

func (l *loop) Hold(context.Context) func() {
	l.held = true
	return func() { l.released2 = true }
}

func (l *loop) Would(context.Context) (domain.Refilled, error) {
	return domain.Refilled{Cap: 4, Started: l.would, Left: l.left}, l.wouldErr
}

// recordedFlights is noFlights keeping the refill records the chain writes.
type recordedFlights struct {
	noFlights
	l *loop
}

func (f recordedFlights) Refilled(_ context.Context, r domain.Refilled) error {
	f.l.refills = append(f.l.refills, r)
	return nil
}

// noFlights is a supervisor with nothing in its ledger and nothing to refill.
type noFlights struct{}

func (noFlights) Flights(context.Context) ([]domain.Flight, error) { return nil, nil }
func (noFlights) Replace(context.Context, []domain.Flight) error   { return nil }
func (noFlights) Ends(context.Context) ([]domain.End, error)       { return nil, nil }
func (noFlights) Pass(context.Context, string) error               { return nil }
func (noFlights) Refill(context.Context, []string) error           { return nil }
func (noFlights) Start(context.Context, string) <-chan error {
	done := make(chan error, 1)
	done <- nil
	return done
}
func (noFlights) LastRefill(context.Context) (domain.Refilled, error) { return domain.Refilled{}, nil }
func (noFlights) Exec() error                                         { return nil }
func (noFlights) Refilled(context.Context, domain.Refilled) error     { return nil }
func (noFlights) RecordSlots(context.Context, domain.Slots) error     { return nil }
func (noFlights) Digests(context.Context) (string, string, error)     { return "", "", nil }

type passRun struct{ l *loop }

// RunPass is the integrator writing WAVE on its way out, which is the one
// thing about a pass the chain reads.
func (p passRun) RunPass(_ context.Context, agent string) error {
	p.l.passes = append(p.l.passes, agent)
	if agent == domain.PassIntegrator && p.l.cleared {
		p.l.wave, p.l.notify = p.l.writes[0], p.l.writes[1]
	}
	return p.l.passErr
}

func chainOf(l *loop, out *bytes.Buffer) app.Chain {
	return app.Chain{
		Pacing: l, State: l, Waves: l, Steps: l, Origin: l, Checkout: l, Plans: l, Notifier: l, Awake: l, Build: l,
		Wave: l, Passes: passRun{l}, Out: out,
		Roll:  app.Roll{Flights: recordedFlights{l: l}, Ends: noFlights{}, Fresh: noFlights{}, Image: noFlights{}, Slots: noFlights{}},
		Sleep: func(_ context.Context, d time.Duration) error { l.slept = append(l.slept, d); return nil },
		Now:   func() time.Time { return noon },
	}
}

var noon = time.Date(2026, 9, 23, 12, 0, 0, 0, time.Local)

func TestAPlanPassSnapshotsPlanAndAFailedCopyFailsNothing(t *testing.T) {
	l := &loop{snapshotErr: errors.New("disk full")}
	var out bytes.Buffer
	if err := chainOf(l, &out).Run(context.Background(), domain.StepPlan); err != nil {
		t.Fatalf("a failed snapshot failed the step: %v", err)
	}
	if !slices.Equal(l.snapshots, []time.Time{noon}) || !slices.Equal(l.passes, []string{domain.PassOrchestrator}) {
		t.Errorf("snapshots = %v after passes %v; want one at noon", l.snapshots, l.passes)
	}
	if !strings.Contains(out.String(), "disk full") || len(l.ran)+len(l.detached) == 0 {
		t.Errorf("out = %q, chained %v %v; want the failure said and the chain going on", out.String(), l.ran, l.detached)
	}

	l = &loop{passErr: errors.New("orchestrator died")}
	_ = chainOf(l, &bytes.Buffer{}).Run(context.Background(), domain.StepPlan)
	if len(l.snapshots) != 0 {
		t.Errorf("a failed pass snapshotted %v", l.snapshots)
	}
}

func TestAHeldPlanFetchesNothingAndRunsNoPass(t *testing.T) {
	l := &loop{pacing: domain.Pacing{HoldUntil: noon.Add(30 * time.Minute)}}
	var out bytes.Buffer
	if err := chainOf(l, &out).Run(context.Background(), domain.StepPlan); err != nil {
		t.Fatal(err)
	}
	if l.fetches != 0 || len(l.passes) != 0 || len(l.ran) != 0 {
		t.Fatalf("a held plan fetched %d, ran %v and chained %v", l.fetches, l.passes, l.ran)
	}
	if !strings.Contains(out.String(), "held for 30m") {
		t.Errorf("out = %q, want the hold said", out.String())
	}
	if !l.held || !l.released2 {
		t.Error("every step holds the machine awake and lets it go")
	}
}

func TestAPlanRetriesTheFetchAndGivesUpAsUnreachable(t *testing.T) {
	l := &loop{fetchFails: 2}
	if err := chainOf(l, &bytes.Buffer{}).Run(context.Background(), domain.StepPlan); err != nil {
		t.Fatal(err)
	}
	if l.fetches != 3 || !slices.Equal(l.slept, []time.Duration{domain.FetchBackoff, domain.FetchBackoff}) {
		t.Errorf("fetches = %d, slept %v", l.fetches, l.slept)
	}

	l = &loop{fetchFails: domain.FetchAttempts}
	var out bytes.Buffer
	err := chainOf(l, &out).Run(context.Background(), domain.StepPlan)
	if !errors.Is(err, app.ErrUnreachable) || len(l.passes) != 0 {
		t.Errorf("err = %v, passes %v; want unreachable and no orchestrator", err, l.passes)
	}
	if !strings.Contains(out.String(), "could not resolve hostname github.com") {
		t.Errorf("out = %q; want the fetch's own words", out.String())
	}
	// The schedule is a restart clock with hours between its slots, so an
	// outage that outlasts the fetch must not hand the chain back to it.
	if !slices.Equal(l.detached, []domain.Step{domain.StepPlan}) || l.slept[len(l.slept)-1] != domain.UnreachableRetry {
		t.Errorf("detached %v after sleeping %v; want a plan retried in %v", l.detached, l.slept, domain.UnreachableRetry)
	}
}

func TestAPlanRunsTheOrchestratorThenWorkThroughTheSteps(t *testing.T) {
	l := &loop{}
	if err := chainOf(l, &bytes.Buffer{}).Run(context.Background(), domain.StepPlan); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(l.passes, []string{domain.PassOrchestrator}) || !slices.Equal(l.ran, []domain.Step{domain.StepWork}) {
		t.Errorf("passes %v, ran %v", l.passes, l.ran)
	}

	l = &loop{passErr: errors.New("exit 1")}
	if err := chainOf(l, &bytes.Buffer{}).Run(context.Background(), domain.StepPlan); err == nil || len(l.ran) != 0 {
		t.Errorf("a failed plan returned %v and chained %v", err, l.ran)
	}
}

func TestWorkDetachesTheSupervisorClaimsItAndCountsIt(t *testing.T) {
	l := &loop{planned: true, would: 2, openPRs: 3}
	var out bytes.Buffer
	if err := chainOf(l, &out).Run(context.Background(), domain.StepWork); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(l.detached, []domain.Step{domain.StepSupervise}) || l.claimed != 4242 {
		t.Fatalf("detached %v, claimed %d", l.detached, l.claimed)
	}
	if l.pacing.WavesToday(noon) != 1 {
		t.Errorf("pacing = %+v, want the wave counted", l.pacing)
	}
	if len(l.waveLog) != 1 || !strings.Contains(l.waveLog[0], "2 agent(s) promised") {
		t.Errorf("wave log = %q, want the promise before the supervisor exists", l.waveLog)
	}
}

func TestAnEmptyWorkPassIsCountedAndIntegratesAnOpenPullRequest(t *testing.T) {
	l := &loop{planned: true, openPRs: 1, pacing: domain.Pacing{EmptyWaves: 1}}
	if err := chainOf(l, &bytes.Buffer{}).Run(context.Background(), domain.StepWork); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(l.detached, []domain.Step{domain.StepIntegrate}) || l.claimed != 0 {
		t.Errorf("detached %v, claimed %d; want the integrator and no wave claimed", l.detached, l.claimed)
	}
	if l.pacing.EmptyWaves != 2 {
		t.Errorf("empty waves = %d", l.pacing.EmptyWaves)
	}
}

func TestAWorkPassThatStartsNothingSaysWhyGroupedByReason(t *testing.T) {
	l := &loop{planned: true, left: map[domain.Left]int{domain.LeftOwnerUnmeasured: 13, domain.LeftCapacity: 2, domain.LeftRunning: 1}}
	var out bytes.Buffer
	if err := chainOf(l, &out).Run(context.Background(), domain.StepWork); err != nil {
		t.Fatal(err)
	}
	if want := "work: nothing started: 2 at capacity, 13 owner's subscription unmeasured\n"; out.String() != want {
		t.Errorf("out = %q, want %q", out.String(), want)
	}
	if len(l.refills) != 1 || !l.refills[0].DryRun || l.refills[0].Left[domain.LeftOwnerUnmeasured] != 13 {
		t.Errorf("refills = %+v; want the dry run recorded for the board", l.refills)
	}
	if l.pacing.EmptyWaves != 1 {
		t.Errorf("empty waves = %d; want the pass counted empty", l.pacing.EmptyWaves)
	}
}

func TestAWorkPassWhoseDryRunFailedSaysSoAndIsNeverCountedEmpty(t *testing.T) {
	l := &loop{planned: true, wouldErr: errors.New("PLAN unreadable"), pacing: domain.Pacing{EmptyWaves: 1}}
	var out bytes.Buffer
	if err := chainOf(l, &out).Run(context.Background(), domain.StepWork); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "the dry run failed: PLAN unreadable") || !strings.Contains(out.String(), "because the dry run failed") {
		t.Errorf("out = %q; want the failure said", out.String())
	}
	if l.pacing.EmptyWaves != 1 {
		t.Errorf("empty waves = %d; a failed dry run is not an empty pass", l.pacing.EmptyWaves)
	}
	if len(l.refills) != 1 || l.refills[0].DryRun || len(l.refills[0].Left) != 0 {
		t.Errorf("refills = %+v; want a record that draws nothing", l.refills)
	}
}

func TestAKilledSupervisorIsSaidToTheStepAndToItsOwnLog(t *testing.T) {
	l := &loop{planned: true, killedAt: noon.Add(-time.Hour)}
	var out bytes.Buffer
	if err := chainOf(l, &out).Run(context.Background(), domain.StepWork); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "was killed") || len(l.waveLog) != 1 || !strings.Contains(l.waveLog[0], "was killed") {
		t.Errorf("out = %q, wave log %q", out.String(), l.waveLog)
	}
}

func TestASupervisorWithNothingToRunReleasesItselfAndHandsToTheSchedule(t *testing.T) {
	l := &loop{}
	var out bytes.Buffer
	if err := chainOf(l, &out).Run(context.Background(), domain.StepSupervise); err != nil {
		t.Fatal(err)
	}
	if !l.released || len(l.ran)+len(l.detached) != 0 || !slices.Equal(l.waveLog, []string{"supervisor ended"}) {
		t.Errorf("released %v, ran %v, detached %v, log %q", l.released, l.ran, l.detached, l.waveLog)
	}
	if !strings.Contains(out.String(), "supervisor: nothing running and nothing started") {
		t.Errorf("out = %q", out.String())
	}
}

func TestTheIntegratorsHoldIsRecordedSleptAndThenPlans(t *testing.T) {
	l := &loop{
		wave: "continue from a pass that died", notify: "stale",
		writes: [2]string{"hold 45 the operator is here", "two merged"},
	}
	var out bytes.Buffer
	if err := chainOf(l, &out).Run(context.Background(), domain.StepIntegrate); err != nil {
		t.Fatal(err)
	}
	if !l.cleared || !slices.Equal(l.notified, []string{"two merged"}) {
		t.Errorf("cleared %v, notified %q; want the last pass's files gone and this one's sent", l.cleared, l.notified)
	}
	if !l.pacing.HoldUntil.Equal(noon.Add(45 * time.Minute)) {
		t.Errorf("hold until %v", l.pacing.HoldUntil)
	}
	if !slices.Equal(l.slept, []time.Duration{45 * time.Minute}) || !slices.Equal(l.ran, []domain.Step{domain.StepPlan}) {
		t.Errorf("slept %v, ran %v", l.slept, l.ran)
	}
	if !strings.Contains(out.String(), "decided hold") {
		t.Errorf("out = %q, want the decision said", out.String())
	}
}

// The integrator is the only actor that merges, so the step after it is the
// step after a merge: a merge that changed cappy-worker's sources moves the loop
// onto a new build before anything is chained, and one that did not, or no
// merge at all, spends no build.
func TestAMergeThatTouchedWorkerUpgradesTheLoopBeforeItChains(t *testing.T) {
	for _, c := range []struct {
		name     string
		tips     []string
		changed  []string
		upgrades int
	}{
		{"a merge into cappy-worker", []string{"a1", "b2"}, []string{"internal/workloop/app/chain.go"}, 1},
		{"a merge of prose", []string{"a1", "b2"}, []string{"AGENTS.md"}, 0},
		{"no merge", []string{"a1", "a1"}, []string{"internal/workloop/app/chain.go"}, 0},
	} {
		l := &loop{tips: c.tips, changed: c.changed, writes: [2]string{"continue", ""}}
		var out bytes.Buffer
		if err := chainOf(l, &out).Run(context.Background(), domain.StepIntegrate); err != nil {
			t.Fatal(err)
		}
		if l.upgrades != c.upgrades {
			t.Errorf("%s: upgraded %d times, want %d", c.name, l.upgrades, c.upgrades)
		}
		if l.fetches != 2 {
			t.Errorf("%s: fetched %d times; want once before the integrator and once after its merges", c.name, l.fetches)
		}
	}

	// A refused upgrade is said and is not a failed step: the integrator's
	// word still decides what runs next, on the build that is here.
	l := &loop{tips: []string{"a1", "b2"}, changed: []string{"go.mod"}, upgradeErr: errors.New("exit status 5"), writes: [2]string{"continue", ""}}
	var out bytes.Buffer
	if err := chainOf(l, &out).Run(context.Background(), domain.StepIntegrate); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "upgrade") || !slices.Equal(l.ran, []domain.Step{domain.StepPlan}) {
		t.Errorf("out = %q, ran %v; want the refusal said and the plan chained", out.String(), l.ran)
	}
}

func TestAnIntegratorThatWroteNothingIsAStop(t *testing.T) {
	l := &loop{}
	if err := chainOf(l, &bytes.Buffer{}).Run(context.Background(), domain.StepIntegrate); err != nil {
		t.Fatal(err)
	}
	if len(l.ran)+len(l.detached)+len(l.slept) != 0 || len(l.notified) != 0 {
		t.Errorf("a stop chained %v %v after %v and notified %q", l.ran, l.detached, l.slept, l.notified)
	}
	if !l.pacing.HoldUntil.IsZero() {
		t.Error("a stop must not mute the schedule it hands to")
	}
}

func TestEachTransitionRecordsThePhaseTheChainIsIn(t *testing.T) {
	for _, tc := range []struct {
		name string
		l    *loop
		step domain.Step
		want []domain.Phase
	}{
		{
			"a held plan hands to the schedule", &loop{pacing: domain.Pacing{HoldUntil: noon.Add(time.Hour)}}, domain.StepPlan,
			[]domain.Phase{domain.PhasePlanning, domain.PhaseIdle},
		},
		{
			"a failed plan hands to the schedule", &loop{passErr: errors.New("exit 1")}, domain.StepPlan,
			[]domain.Phase{domain.PhasePlanning, domain.PhaseIdle},
		},
		// The work step it chains records its own phase, in its own process.
		{"a plan that planned", &loop{}, domain.StepPlan, []domain.Phase{domain.PhasePlanning}},
		{"work that started the supervisor", &loop{planned: true, would: 1}, domain.StepWork, []domain.Phase{domain.PhaseWorking}},
		{
			"work with nothing to do", &loop{planned: true}, domain.StepWork,
			[]domain.Phase{domain.PhaseWorking, domain.PhaseIdle},
		},
		// Beside a live supervisor the record stays the supervisor's, or the
		// board draws the loop idle with lanes running.
		{"a plan owed to a live supervisor", &loop{live: true}, domain.StepPlan, nil},
		{"work beside a live supervisor", &loop{planned: true, live: true}, domain.StepWork, nil},
		{
			"a supervisor with nothing to run", &loop{}, domain.StepSupervise,
			[]domain.Phase{domain.PhaseSupervising, domain.PhaseIdle},
		},
		{
			"an integrator that stopped", &loop{}, domain.StepIntegrate,
			[]domain.Phase{domain.PhaseIntegrating, domain.PhaseIdle},
		},
		{
			"an integrator that continued", &loop{writes: [2]string{"continue", ""}}, domain.StepIntegrate,
			[]domain.Phase{domain.PhaseIntegrating, domain.PhaseSleeping},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := chainOf(tc.l, &bytes.Buffer{}).Run(context.Background(), tc.step); err != nil && tc.l.passErr == nil {
				t.Fatal(err)
			}
			if got := tc.l.phases(); !slices.Equal(got, tc.want) {
				t.Errorf("phases = %v, want %v", got, tc.want)
			}
			for _, s := range tc.l.states {
				if !s.At.Equal(noon) {
					t.Errorf("%s recorded at %v, want the chain's clock", s.Phase, s.At)
				}
			}
		})
	}
}

func TestASleepRecordsWhenTheHoldEnds(t *testing.T) {
	l := &loop{writes: [2]string{"hold 45 the operator is here", ""}}
	if err := chainOf(l, &bytes.Buffer{}).Run(context.Background(), domain.StepIntegrate); err != nil {
		t.Fatal(err)
	}
	last := l.states[len(l.states)-1]
	if last.Phase != domain.PhaseSleeping || !last.Until.Equal(noon.Add(45*time.Minute)) {
		t.Errorf("last state = %+v, want sleeping until the hold ends", last)
	}
}

// stateReader is a recorded state and the processes that are running.
type stateReader struct {
	state   domain.ChainState
	err     error
	running map[int]bool
}

func (r stateReader) Read(context.Context) (domain.ChainState, error) { return r.state, r.err }
func (r stateReader) Running(pid int) bool                            { return r.running[pid] }

func TestAStepNobodyCanStandBehindIsUnknownAndNeverIdle(t *testing.T) {
	ctx := context.Background()
	wave := domain.ChainState{Phase: domain.PhaseSupervising, PID: 7, At: noon}
	if got := app.ChainStep(ctx, stateReader{state: wave, running: map[int]bool{7: true}}); got != wave {
		t.Fatalf("a running wave read as %+v", got)
	}
	idle := domain.ChainState{Phase: domain.PhaseIdle, PID: 7, At: noon}
	if got := app.ChainStep(ctx, stateReader{state: idle}); got != idle {
		t.Errorf("idle is the one phase meant to outlive its writer; read %+v", got)
	}
	for name, r := range map[string]stateReader{
		"nothing wrote it":        {},
		"it could not be read":    {state: wave, err: errors.New("permission denied"), running: map[int]bool{7: true}},
		"its process is gone":     {state: wave},
		"a phase nobody writes":   {state: domain.ChainState{Phase: "resting", PID: 7}, running: map[int]bool{7: true}},
		"a sleep nobody is doing": {state: domain.ChainState{Phase: domain.PhaseSleeping, PID: 7, Until: noon.Add(time.Hour)}},
	} {
		if got := app.ChainStep(ctx, r); got != (domain.ChainState{}) {
			t.Errorf("%s: read %+v, want unknown", name, got)
		}
	}
}
