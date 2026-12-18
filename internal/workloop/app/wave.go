// Package app is the work loop's application API: one use case, which runs one
// wave of implementing agents.
//
// It declares the ports its callers fill and imports no other context. That is
// deliberate rather than incidental: the thing that actually launches an agent
// is agentrun's, the thing that reads a subscription's quota is agentrun's,
// and the thing that reads LAUNCH is a file. A wave is the decision about how
// many of them run and which, and a package that imported the launcher would
// make that decision untestable without starting a process. Its ports
// include plan (Plan), readings (Rotation), burn (Pace), worktrees (Worktrees)
// and one that starts an agent (Agents).
//
// Nothing outside cappy launches an agent. This context holds what one wave
// is — how wide it may be, which planned items fit, the prompt each is handed
// — and what one pass is: which of the four agent definitions the schedule
// may run, each allowlist, and what it is told. `cappy-worker loop start batch` and
// `cappy-worker loop step` launch through agentrun's Service.Launch, so each
// writes its own `mario agent` run. This replaced `record-launch`, which was a report about a
// launch and not a launch, and so recorded nothing for a pass that never
// started or whose shell was killed. The orchestrator's prompt also carries
// the saved-task library, read-only (SavedTasks); the supervisor marks each
// library task a merged lane finished (FinishMerged).
package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// Plan is where the wave's items come from — `.claude/agents/work-orchestrator.md`
// writes them and this reads them. An absent plan is no items and not an
// error: a pass that decided nothing should start says so by writing an empty
// file, and a loop that has never planned has none.
type Plan interface {
	Items(ctx context.Context) ([]domain.Item, error)
}

// Rotation reports what the subscription readings said. A caller that cannot
// read them returns no rows rather than an error, because the cap's answer for
// "nothing was read" is the workstation default and not a refusal.
type Rotation interface {
	Subscriptions(ctx context.Context) ([]domain.Subscription, error)
}

// Pace reports how fast this machine has been spending.
type Pace interface {
	Burn(ctx context.Context) (domain.Burn, error)
}

// Memory reports the bytes this machine has free for a new lane, and false
// where nothing could read them: see domain.MemoryFloored.
type Memory interface {
	Available(ctx context.Context) (uint64, bool)
}

// Deny reads the operator's denylist. Required by every launch: a Service
// with none, or one whose read fails, refuses rather than launching as if the
// list were empty.
type Deny interface {
	Denylist(ctx context.Context) (domain.Denylist, error)
}

// ErrDenylistUnread is a launch refused because the denylist could not be
// read, as distinct from one the denylist refused.
var ErrDenylistUnread = errors.New("the loop's denylist could not be read")

// Lanes reads PLAN's lane headers, which say where each lane's work happens.
// LAUNCH names a lane and nothing else, so an item is scoped by its lane's
// header or not launched at all.
type Lanes interface {
	Lanes(ctx context.Context) ([]domain.Lane, error)
}

// Members is the workspace walk: every repository discovery finds under the
// root, which is what a lane's set is validated against.
type Members interface {
	Members(ctx context.Context) ([]domain.Repository, error)
}

// Worktrees cuts the checkouts one agent works in, one per repository in its
// lane's set. Exists is asked first and separately, per repository: a branch
// that is already there is either a stalled lane to resume or a skip with a
// reason — domain.Resumable decides which — and never a failed wave.
type Worktrees interface {
	Exists(ctx context.Context, repo domain.Repository, branch string) (bool, error)
	// Create cuts every tree or none, and answers where the agent starts —
	// the one tree, or the directory holding several — beside the trees.
	Create(ctx context.Context, branch string, repos []domain.Repository) (string, []domain.Tree, error)
	// Fenced answers the trees an earlier wave fenced for branch — one per
	// repository that still has its own, checked out on the branch — and
	// where an agent resuming them starts, as Create does. It cuts nothing.
	Fenced(ctx context.Context, branch string, repos []domain.Repository) (string, []domain.Tree, error)
}

// PullRequests answers the address of a pull request open from branch in a
// tree's repository, or "" for none, and Merged of one merged from it in a
// repository, which has no tree once the integrator cleaned up. An error is a
// question nobody could ask, and a lane nobody could ask about is not started.
type PullRequests interface {
	Open(ctx context.Context, tree domain.Tree, branch string) (string, error)
	Merged(ctx context.Context, repo domain.Repository, branch string) (string, error)
}

// Sessions measures the agent sessions in one directory. Unmeasured is an
// answer and not an error; a lane whose tree reads it is not resumed.
type Sessions interface {
	Occupancy(ctx context.Context, dir string) (domain.Occupancy, error)
}

// Launch is one agent about to be started: a lane's, in the worktree already
// cut for it, or a pass's, in the shared checkout.
type Launch struct {
	Item    domain.Item
	WorkDir string
	Prompt  string
	// Tools is the allowlist this launch runs under. It travels with the
	// launch rather than being a constant at the launcher because the two
	// kinds do not want the same one — the auditor may not edit — and a
	// launcher holding one list would be choosing for both.
	Tools string
	// PermissionMode is the pass's, and empty for a lane (domain.Pass).
	PermissionMode string
	// Repositories are the directories whose place in version control the
	// launch's run records — every tree a lane was cut — and empty for a pass,
	// whose run records its WorkDir.
	Repositories []string
	// About is what this launch is, in as few words as the caller has: the
	// pass's agent definition, or nothing. It reaches the run's invocation
	// summary, because three passes recorded as `mario agent claude` are three
	// lines a reader cannot tell apart. A wave's lanes leave it empty.
	//
	// A launch carries no lane, and that is unresolved rather than absent by
	// design. agentrun's Service.Launch knows about agents, prompts and working
	// directories; a lane is the work loop's vocabulary. SessionRequest.About
	// is the field one would travel in — the three scheduled passes name
	// themselves through it — and filling it with "lane B on feat/thing" would
	// make one caller's words the thing the log is read by, so a lane
	// travelling here is somebody's decision and not this struct's. The
	// integrating pass's decision lives in WAVE and in the loop's log; the
	// lane lives nowhere. A decision made after four launches ended likewise
	// cannot be added to them, so what the integrator decided travels on the
	// integrator's own run; the pull request does fit, because it is opened by
	// the launch that opened it, and reaches gitRefs[].pullRequest.
	About string
	// MayAsk is a lane's and never a pass's: a lane's closing question has a
	// reader in the tasks tab's open questions, and a pass reports through
	// NOTIFY, so a question it ended on would wait for an answer on a channel
	// it has none.
	MayAsk bool
	// Trigger is what started a pass, carried to its run as a field; a lane's
	// is empty.
	Trigger domain.Trigger
	// Owner is whom a lane's run is attributed and billed to: its library
	// task's member where it is an address (domain.LaneOwner).
	// Every pass leaves it empty — the orchestrator, the integrator and the
	// nightly agents work for the loop and not for any one person — as does
	// a lane whose task is shared, unread or nobody's that can be resolved.
	Owner string
}

// Agents starts one agent and returns when it has ended.
//
// Blocking is the contract and not an implementation detail: one launch writes
// exactly one run, that run is written when the launch is over, and a wave
// that returned while its agents ran would be a process exiting with the
// records it owes unwritten. The caller runs these concurrently, bounded by
// the cap.
type Agents interface {
	Run(ctx context.Context, launch Launch) error
}

// Service runs a wave. Every field is required except Rotation and Pace, whose
// absence is a reading nobody could take rather than a misconfiguration — the
// cap has an answer for both.
type Service struct {
	Plan Plan
	// Lanes and Members scope each item to its lane's repositories; a wave
	// needs both. The orchestrator's pass is told Members, never refused
	// for lacking it.
	Lanes   Lanes
	Members Members
	// Branches reads each member's default branch for the orchestrator's
	// prompt; nil leaves every branch said as unreadable.
	Branches  Branches
	Rotation  Rotation
	Pace      Pace
	Worktrees Worktrees
	// PullRequests and Sessions are what a stalled lane is resumed on. Either
	// unbound leaves every branch that exists skipped, as it was before a lane
	// could be resumed, and says why.
	PullRequests PullRequests
	Sessions     Sessions
	Agents       Agents
	// Definitions answers with a pass's agent definition. A wave does not
	// consult it — a lane's prompt is the plan's own words — so it is required
	// by RunPass and by nothing else.
	Definitions Definitions
	// Tasks is agentrun's saved-task library, read for the one pass that is
	// handed it, and by a wave for each lane's owner (domain.OwnerFloor).
	// Unbound is said in that pass's prompt, never read as empty.
	Tasks SavedTasks
	// Operator owns this machine's profiles (agentrun's Service.Operator), so
	// a lane they own spends the rotation and is floored with it, not by an
	// account of their own.
	Operator string
	// Pacing and Refills are what that pass's demand is read from; either
	// unbound is said as unknown demand, never as not low.
	Pacing  PacingReader
	Refills Refills
	// Deny is the denylist a pass's Project and a lane's set are checked
	// against, relative to Root.
	Deny Deny
	// Project is the shared checkout a pass runs in. A wave does not read it:
	// each lane's prompt names the main checkouts of its own set.
	Project string
	// Trigger is what started this process's pass, recorded on its run. A
	// wave does not read it.
	Trigger domain.Trigger
	// Root is the workspace root the loop's files live at, which a pass is
	// told alongside the checkout it runs in, and which Project is checked
	// against the denylist relative to.
	Root string
	// Boost is a live boost's number of agents, and zero with none. It
	// replaces the burn's answer rather than bounding it: see domain.Boosted.
	Boost int
	// Memory bounds the lanes started by free memory; nil is unread.
	Memory Memory
	// Floor is the 5-hour share below which the wave starts nothing new, and
	// zero is domain.DefaultFloor: see domain.Floored.
	Floor float64
	// Now is the clock a fenced pass's branch is dated by; nil is time.Now.
	Now func() time.Time
	// Ceiling is the invocation's --cap: an upper bound on whatever the
	// readings or a boost decided, and zero for none. It is applied before a
	// launch; until 2026-09-23 it was applied to the result, so a real wave
	// launched what the burn allowed and only its report was bounded.
	Ceiling int
	// Occupied are the branches the supervisor already has running: each holds
	// a slot and none is started again. Refill fills it from the ledger.
	Occupied []string
	// Only narrows the plan to one branch: the one-lane wave a refill starts.
	Only string
	// Waiting are the lanes whose exits wait for, or are in, an integration,
	// by the id the ledger names them by: an item in one of their
	// repositories waits too (domain.Waiting). The supervisor names them.
	Waiting []string
	// Demand is what was read for domain.LowDemandAt, Cap excepted, which is
	// this wave's own; nil is not low, so a refactor item is left. Refill
	// fills it; Only bypasses it, the refill having decided already.
	Demand *domain.DemandFacts
	// Gate is the pacing gate Refill reads Demand with; nil is unread.
	Gate *domain.Gate
}

// Started is one launch that happened and how it ended.
type Started struct {
	Item    domain.Item
	WorkDir string
	// Scope is the repositories the item's lane resolved to, dry run or not.
	Scope []domain.Repository
	// Resumed is a launch in the trees an earlier wave left, not fresh ones.
	Resumed bool
	// Err is the agent's exit error, nil for a clean one. A failed agent does
	// not fail the wave: it has a run record saying so, and the other lanes
	// are unaffected by it.
	Err error
}

// Skipped is one planned item that did not start, and why.
type Skipped struct {
	Item   domain.Item
	Reason string
	Left   domain.Left
}

// Wave is what one pass came to.
type Wave struct {
	Capacity domain.Capacity
	Started  []Started
	Skipped  []Skipped
	// Notes are PLAN's closed lane headers, skipped rather than scoped.
	Notes []string
}

// Failed reports how many launches ended badly.
func (w Wave) Failed() int {
	failed := 0
	for _, s := range w.Started {
		if s.Err != nil {
			failed++
		}
	}
	return failed
}

// Refilled is the wave as the supervisor's slots read it: counts by reason.
// A launch that failed is not counted started.
func (w Wave) Refilled(at time.Time) domain.Refilled {
	r := domain.Refilled{At: at, Cap: w.Capacity.Agents, Started: len(w.Started) - w.Failed(), Closed: len(w.Notes)}
	for _, s := range w.Skipped {
		if r.Left == nil {
			r.Left = map[domain.Left]int{}
		}
		r.Left[s.Left]++
	}
	return r
}

// Run runs one wave: read the plan, work out how wide the wave may be, scope
// each item to its lane's repositories, cut a worktree per repository for each
// item that fits, launch them together and wait for all of them.
//
// dryRun stops after the decision. It exists because the cap is now a reading
// rather than a constant, and the loop's own pacing step has to be able to
// report what a wave *would* do without starting one — a number an operator
// cannot see before it is spent is a number they cannot pace against.
func (s Service) Run(ctx context.Context, dryRun bool) (Wave, error) {
	if err := s.runnable(dryRun); err != nil {
		return Wave{}, err
	}
	plan, err := s.readPlan(ctx)
	if err != nil {
		return Wave{}, err
	}
	wave := Wave{Capacity: s.capacity(ctx, plan.subs, plan.floor), Notes: closedNotes(plan.lanes)}
	plan.saved = s.saved(ctx)
	plan.low = s.lowDemand(wave.Capacity)

	var running launches
	started := len(s.Occupied)
	for _, item := range s.planned(plan.items, plan.saved) {
		scope, held, skip := s.pick(ctx, plan, item, started >= wave.Capacity.Agents)
		if skip != nil {
			wave.Skipped = append(wave.Skipped, *skip)
			continue
		}
		started++
		if dryRun {
			running.record(&Started{Item: item, WorkDir: held.dir, Scope: scope, Resumed: held.verdict == domain.Resume})
			continue
		}
		launch, err := s.prepare(ctx, item, scope, held, domain.LaneOwner(plan.saved[item.Task()]))
		if err != nil {
			// A worktree that could not be cut is a lane that did not start,
			// and the rest of the plan is unaffected: the failure that this
			// replaces took every remaining item with it.
			started--
			wave.Skipped = append(wave.Skipped, Skipped{item, fmt.Sprintf("no worktree: %v", err), domain.LeftWorktree})
			continue
		}
		running.start(ctx, s.Agents, launch, &Started{Item: item, WorkDir: launch.WorkDir, Scope: scope, Resumed: held.verdict == domain.Resume})
	}
	wave.Started = running.wait()
	return wave, nil
}

// runnable refuses a wave missing a port it cannot do without.
func (s Service) runnable(dryRun bool) error {
	switch {
	case s.Plan == nil:
		return errors.New("workloop: no plan to read")
	case s.Lanes == nil || s.Members == nil:
		return errors.New("workloop: refusing to run a wave that cannot scope a lane to its repositories")
	case s.Root == "":
		return errors.New("workloop: refusing to run a wave with no workspace root to scope its lanes under")
	case !dryRun && (s.Agents == nil || s.Worktrees == nil):
		return errors.New("workloop: refusing to run a wave that cannot cut a worktree or start an agent")
	}
	return nil
}

// wavePlan is everything one wave decides its items against.
type wavePlan struct {
	deny    domain.Denylist
	items   []domain.Item
	lanes   []domain.Lane
	members []domain.Repository
	subs    []domain.Subscription
	floor   float64
	waiting domain.Waiting
	saved   map[string]domain.SavedTask
	low     bool
}

// readPlan reads the denylist, the plan, its lanes and the workspace's
// members, in that order, and the rotation the cap and each owner's floor
// are read from.
func (s Service) readPlan(ctx context.Context) (wavePlan, error) {
	// Read before anything else, a dry run too, since it reports what a wave
	// would start: an unreadable list refuses the wave, and a denied
	// repository refuses the lanes naming it.
	deny, err := s.denylist(ctx)
	if err != nil {
		return wavePlan{}, err
	}
	items, err := s.Plan.Items(ctx)
	if err != nil {
		return wavePlan{}, err
	}
	lanes, err := s.Lanes.Lanes(ctx)
	if err != nil {
		return wavePlan{}, err
	}
	members, err := s.Members.Members(ctx)
	if err != nil {
		return wavePlan{}, err
	}
	floor := s.Floor
	if floor <= 0 {
		floor = domain.DefaultFloor
	}
	return wavePlan{
		deny: deny, items: items, lanes: lanes, members: members,
		subs: s.subscriptions(ctx), floor: floor, waiting: domain.WaitingFor(s.Waiting),
	}, nil
}

// capacity is how wide the wave may be: the burn's answer over the rotation,
// replaced by a boost, then floored by quota and free memory and bounded by
// the invocation's ceiling.
func (s Service) capacity(ctx context.Context, subs []domain.Subscription, floor float64) domain.Capacity {
	capacity := domain.CapOf(subs, s.burn(ctx))
	if s.Boost > 0 {
		capacity = domain.Boosted(capacity, s.Boost, subs)
	}
	capacity = domain.Floored(capacity, subs, floor)
	if s.Memory != nil {
		free, known := s.Memory.Available(ctx)
		capacity = domain.MemoryFloored(capacity, len(s.Occupied), free, known)
	}
	if s.Ceiling > 0 && capacity.Agents > s.Ceiling {
		// Reported as the ceiling it is: an operator reading a wave of one
		// against a rotation of three has to be able to tell a busy machine
		// from a bound they set themselves. It is applied here, before a
		// launch, because a bound applied to the result bounds only the report.
		capacity = domain.Capacity{
			Agents: s.Ceiling,
			Reason: fmt.Sprintf("%s, bounded to %d by the invocation", capacity.Reason, s.Ceiling),
		}
	}
	return capacity
}

// closedNotes says each closed lane header, skipped rather than scoped.
func closedNotes(lanes []domain.Lane) []string {
	var notes []string
	for _, id := range domain.ClosedLanes(lanes) {
		notes = append(notes, "lane "+id+" is closed and names no repository set; skipped")
	}
	return notes
}

// planned is the items this wave considers, in the order it considers them:
// Only's branch alone where it names one, and otherwise every item somebody
// asked to start now, then an idle task's, then a refactor item, so each
// starts only into a slot the ones before it left free. An idle task was
// asked for and a refactor item was not, which is the whole of their order.
func (s Service) planned(items []domain.Item, saved map[string]domain.SavedTask) []domain.Item {
	rank := func(i domain.Item) int {
		switch {
		case i.Refactor():
			return 2
		case saved[i.Task()].Idle:
			return 1
		}
		return 0
	}
	items = slices.Clone(items)
	slices.SortStableFunc(items, func(a, b domain.Item) int { return rank(a) - rank(b) })
	if s.Only == "" {
		return items
	}
	return slices.DeleteFunc(items, func(i domain.Item) bool { return i.Branch != s.Only })
}

// pick decides whether item starts in this wave: its scope and what its
// branch already holds, or the skip saying why not. full is the wave being at
// capacity, asked only once every reason a lane cannot start has been.
func (s Service) pick(ctx context.Context, plan wavePlan, item domain.Item, full bool) ([]domain.Repository, holding, *Skipped) {
	skip := func(reason string, left domain.Left) ([]domain.Repository, holding, *Skipped) {
		return nil, holding{}, &Skipped{item, reason, left}
	}
	if slices.Contains(s.Occupied, item.Branch) {
		return skip("already running under the supervisor", domain.LeftRunning)
	}
	// The library's done mark is local and certain, where Resumable's
	// merged pull request is GitHub's answer and none when GitHub cannot
	// be asked: a stale LAUNCH relaunched marked-done lanes for hours
	// under a rate limit (2026-10-18).
	if task := plan.saved[item.Task()]; task.IsDone() {
		return skip("its library task is done by "+task.PullRequest+"; the plan is behind the library", domain.LeftMerged)
	}
	// A refused lane is said before capacity is, because "at capacity"
	// would tell the operator it waits for a pass that will refuse it too.
	lane, ok := domain.LaneOf(plan.lanes, item.Lane)
	if !ok {
		return skip("PLAN has no header for lane "+item.Lane+" to scope it by", domain.LeftRefused)
	}
	scope, err := lane.Scope(plan.deny, plan.members)
	if err != nil {
		return skip(err.Error(), domain.LeftRefused)
	}
	if plan.waiting.Holds(lane.ID) {
		return skip("its lane's finished item waits for integration", domain.LeftWaiting)
	}
	if item.Refactor() && !plan.low && s.Only == "" {
		return skip("a refactor item; it starts only while demand is low", domain.LeftLowDemand)
	}
	if plan.saved[item.Task()].Idle && !plan.low && s.Only == "" {
		return skip("its library task is idle; it starts only while demand is low", domain.LeftLowDemand)
	}
	// Before capacity, so a lane waiting on its owner spends no slot.
	if owner := domain.LaneOwner(plan.saved[item.Task()]); owner != "" && !strings.EqualFold(owner, s.Operator) {
		if left, why := domain.OwnerFloor(owner, plan.subs, plan.floor); left != "" {
			return skip(why, left)
		}
	}
	if full {
		return skip("at capacity; it waits for the next pass", domain.LeftCapacity)
	}
	held := s.held(ctx, scope, item.Branch)
	switch held.verdict {
	case domain.Landed:
		return skip(held.reason, domain.LeftMerged)
	case domain.Skip:
		return skip(held.reason, domain.LeftHeld)
	}
	return scope, held, nil
}

// prepare is item's launch: in the trees its branch already holds where it is
// resumed, else in a worktree per repository of scope cut now. An error is a
// worktree that could not be cut. owner is the one pick floored it by.
func (s Service) prepare(ctx context.Context, item domain.Item, scope []domain.Repository, held holding, owner string) (Launch, error) {
	dir, trees, prompt := held.dir, held.trees, item.ResumePrompt(held.dir, held.trees)
	if held.verdict != domain.Resume {
		var err error
		dir, trees, err = s.Worktrees.Create(ctx, item.Branch, scope)
		if err != nil {
			return Launch{}, err
		}
		prompt = item.Prompt(dir, trees)
	}
	repositories := make([]string, 0, len(trees))
	for _, tree := range trees {
		repositories = append(repositories, tree.Dir)
	}
	return Launch{
		Item: item, WorkDir: dir, Prompt: prompt,
		Tools: domain.ImplementingTools, Repositories: repositories, MayAsk: true, Owner: owner,
	}, nil
}

// launches are a wave's agents, run together. They are collected as pointers
// and folded into the wave after the last one has ended. A goroutine writing
// into the slice while the loop is still appending to it is two writers over
// one backing array, and append is free to move it out from under them.
type launches struct {
	mu       sync.Mutex
	wg       sync.WaitGroup
	launched []*Started
}

// record keeps a launch that is not started: a dry run's.
func (l *launches) record(started *Started) {
	l.launched = append(l.launched, started)
}

// start runs launch, recording how it ended on started.
func (l *launches) start(ctx context.Context, agents Agents, launch Launch, started *Started) {
	l.record(started)
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		err := agents.Run(ctx, launch)
		l.mu.Lock()
		defer l.mu.Unlock()
		started.Err = err
	}()
}

// wait returns every launch once each has ended.
func (l *launches) wait() []Started {
	l.wg.Wait()
	var started []Started
	for _, record := range l.launched {
		started = append(started, *record)
	}
	return started
}

// lowDemand is domain.LowDemandAt over Demand at this wave's cap.
func (s Service) lowDemand(capacity domain.Capacity) bool {
	if s.Demand == nil {
		return false
	}
	facts := *s.Demand
	facts.Cap = capacity.Agents
	return domain.LowDemandAt(facts, s.now()).Low
}

// saved is the library by task id. A library unbound or unread attributes
// and finishes nothing, so every lane keeps the rotation as it did before a
// lane had an owner, and launches as it did before a done mark was read.
func (s Service) saved(ctx context.Context) map[string]domain.SavedTask {
	if s.Tasks == nil {
		return nil
	}
	tasks, err := s.Tasks.SavedTasks(ctx)
	if err != nil {
		return nil
	}
	saved := make(map[string]domain.SavedTask, len(tasks))
	for _, t := range tasks {
		saved[t.ID] = t
	}
	return saved
}

// denylist reads the list, refusing rather than answering an empty one.
func (s Service) denylist(ctx context.Context) (domain.Denylist, error) {
	if s.Deny == nil {
		return domain.Denylist{}, fmt.Errorf("workloop: %w: none is bound", ErrDenylistUnread)
	}
	deny, err := s.Deny.Denylist(ctx)
	if err != nil {
		return domain.Denylist{}, fmt.Errorf("workloop: %w: %w", ErrDenylistUnread, err)
	}
	return deny, nil
}

// launchable refuses a pass's Project the denylist names, answering with the
// list otherwise. A Project outside Root is not one the list can name, and is
// not refused by it.
func (s Service) launchable(ctx context.Context) (domain.Denylist, error) {
	deny, err := s.denylist(ctx)
	if err != nil {
		return domain.Denylist{}, err
	}
	rel, err := filepath.Rel(s.Root, s.Project)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return deny, nil
	}
	return deny, deny.Refusal(filepath.ToSlash(rel))
}

// subscriptions and burn each answer with the zero value rather than an error.
// A reading that could not be taken is the cap's business — see domain.CapOf —
// and failing a wave because a usage endpoint timed out would refuse work on
// strictly less evidence than launching anyway.
func (s Service) subscriptions(ctx context.Context) []domain.Subscription {
	if s.Rotation == nil {
		return nil
	}
	subs, err := s.Rotation.Subscriptions(ctx)
	if err != nil {
		return nil
	}
	return subs
}

func (s Service) burn(ctx context.Context) domain.Burn {
	if s.Pace == nil {
		return domain.Burn{}
	}
	burn, err := s.Pace.Burn(ctx)
	if err != nil {
		return domain.Burn{}
	}
	return burn
}

// holding is what a lane's branch already is across its set: nothing, a
// stalled lane to resume in the trees and directory named, or a skip.
type holding struct {
	verdict domain.Verdict
	reason  string
	dir     string
	trees   []domain.Tree
}

// held reads what each repository of the scope holds for branch and hands it
// to domain.Resumable. A merged pull request is asked of every repository,
// since a merged branch is deleted with its tree; the trees, open pull requests
// and sessions only where the branch exists. Any reading that fails there is a
// skip saying so, because a lane nobody could ask about is not resumed.
func (s Service) held(ctx context.Context, scope []domain.Repository, branch string) holding {
	if s.Worktrees == nil {
		return holding{verdict: domain.Cut}
	}
	standings := make([]domain.Standing, len(scope))
	holds := false
	for i, repo := range scope {
		exists, err := s.Worktrees.Exists(ctx, repo, branch)
		if err != nil {
			return holding{verdict: domain.Skip, reason: err.Error()}
		}
		standings[i] = domain.Standing{Repo: repo, Branch: exists}
		holds = holds || exists
		// A fresh lane GitHub could not be asked about is cut, as before
		// this was asked: an outage, or a machine with no token, starting
		// nothing new is worse than the fault ceiling catching a relaunch.
		if s.PullRequests != nil {
			if standings[i].Merged, err = s.PullRequests.Merged(ctx, repo, branch); err != nil && exists {
				return holding{verdict: domain.Skip, reason: "could not ask whether " + repo.Name + " merged a pull request from the branch: " + err.Error()}
			}
		}
	}
	if verdict, reason := domain.Resumable(branch, standings); verdict == domain.Landed {
		return holding{verdict: verdict, reason: reason}
	}
	if !holds {
		return holding{verdict: domain.Cut}
	}
	dir, trees, err := s.Worktrees.Fenced(ctx, branch, scope)
	if err != nil {
		return holding{verdict: domain.Skip, reason: "the branch already exists and its fenced worktrees could not be read: " + err.Error()}
	}
	for _, tree := range trees {
		for i := range standings {
			if standings[i].Repo.Name != tree.Repo.Name {
				continue
			}
			t := tree
			standings[i].Tree = &t
			if s.PullRequests == nil || s.Sessions == nil {
				return holding{verdict: domain.Skip, reason: "the branch already exists and nothing is bound to ask whether its lane is still open or worked"}
			}
			if standings[i].PullRequest, err = s.PullRequests.Open(ctx, t, branch); err != nil {
				return holding{verdict: domain.Skip, reason: "could not ask whether " + t.Repo.Name + " has a pull request open: " + err.Error()}
			}
			if standings[i].Session, err = s.Sessions.Occupancy(ctx, t.Dir); err != nil {
				return holding{verdict: domain.Skip, reason: "could not measure the sessions in " + t.Dir + ": " + err.Error()}
			}
		}
	}
	verdict, reason := domain.Resumable(branch, standings)
	return holding{verdict: verdict, reason: reason, dir: dir, trees: trees}
}

// label is PLAN's own name for work — `Lane Wo`, and items such as Dz8,
// Ht-5 or Cw-M3, each with any parentheses holding it alone — which the
// machinery parses and the operator never learned.
const label = `\b(?:Lane [A-Z][a-z]?|[A-Z][a-z](?:-[A-Z]?\d+|\d+))\b`

var (
	labels      = regexp.MustCompile(`\(` + label + `\)|` + label)
	labelSpaces = regexp.MustCompile(`\s{2,}`)
)

// PlainWords is what a surface draws of the loop's text for the operator: its
// words with PLAN's labels taken out, a line left with nothing else kept
// whole rather than sent empty. The agents are told to write none; this is
// what reaches the operator when one does anyway.
func PlainWords(text string) string {
	var out []string
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		plain := labelSpaces.ReplaceAllString(labels.ReplaceAllString(line, ""), " ")
		plain = strings.TrimSpace(plain)
		if plain == "" || strings.HasPrefix(plain, "- ") {
			out = append(out, line)
			continue
		}
		plain = strings.TrimSpace(strings.TrimLeft(plain, ":—–,"))
		if inner, ok := strings.CutPrefix(plain, "("); ok && strings.Count(plain, "(") == 1 {
			if closed := strings.Index(inner, ")"); closed > 0 {
				plain = inner[:closed] + inner[closed+1:]
			}
		}
		out = append(out, plain)
	}
	return strings.Join(out, "\n")
}
