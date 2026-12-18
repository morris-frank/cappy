package app

import (
	"context"
	"sync"
)

// Wave is a cost class of artifact, and the only thing the fetch order is
// decided on.
//
// A transcript is kilobytes and one round trip; a recording is hundreds of
// megabytes over a link cappy does not control. Two classes rather than a cost
// estimate per artifact, because the gap between them is three orders of
// magnitude and nothing finer would change a decision.
type Wave int

// WaveDriveRecordings is the one wave not named for its cost: it is a
// recording, fetched after every other one. Measured 2026-09-23, 182 of 186
// OneDrive captures were a Teams recording's bytes again, and a copy is only
// recognisable once the recording it copies is held — so the drive waits for
// Teams, and Fetcher.Held is asked about each drive recording afterwards.
// The question is a QuickXorHash, which Graph states before a drive item's
// bytes move, so every Teams and OneDrive capture records one in its sidecar —
// Graph's for a drive item, internal/platform/quickxor's over the bytes for a
// Teams recording — and a drive item whose hash custody holds is skipped. A
// capture taken before the hash was recorded carries none, so its drive twin
// is fetched once more. OneDrive stays a source for calls Teams never saw.
const (
	WaveTranscripts Wave = iota
	WaveRecordings
	WaveDriveRecordings
)

// waves is the fetch order.
var waves = []Wave{WaveTranscripts, WaveRecordings, WaveDriveRecordings}

func (w Wave) String() string {
	switch w {
	case WaveRecordings:
		return "recordings"
	case WaveDriveRecordings:
		return "drive recordings"
	}
	return "transcripts"
}

// How many artifacts of each class are fetched at once.
//
// Transcripts match the eight organizers the connectors already read
// concurrently: the same Graph service answered that without throttling on the
// author's tenant, and a transcript fetch costs a round trip rather than
// bandwidth, so the limit worth respecting is the tenant's request rate.
//
// Recordings are three, and the number is reasoned rather than measured. They
// are bandwidth-bound, so N at once divides one link N ways and finishes all N
// at the same late moment instead of one of them early; more than one is still
// worth having because each pays its own time-to-first-byte against a storage
// host. What would move either number is the meter's own throttleWait against a
// real tenant, which is the figure a sweep now reports per phase.
const (
	TranscriptConcurrency = 8
	RecordingConcurrency  = 3
)

func concurrencyOf(w Wave) int {
	if w == WaveTranscripts {
		return TranscriptConcurrency
	}
	return RecordingConcurrency
}

// Registration is one discovered artifact as the plan sees it: whose it is, and
// what it costs to fetch.
//
// The locator, the bytes and the connector that can produce them are
// deliberately absent. This package decides what is fetched in what order and
// what a failure means; it fetches nothing, so it needs no way to.
type Registration struct {
	Account int
	Wave    Wave
}

// Plan is every newly discovered artifact in the order it will be fetched.
//
// It is built in one pass, before any bytes move, and that is what makes the
// ordering possible at all: an artifact cannot be sorted behind one that has
// not been discovered yet, so a sweep that registered and fetched account by
// account would put one organizer's video ahead of the next organizer's
// transcripts however carefully it sorted within an account.
//
// Registration order survives inside a wave, so two runs over an unchanged
// tenant fetch in the same sequence.
type Plan struct {
	items    []Registration
	order    []int
	accounts int
}

// Register plans the fetch. accounts is how many accounts the registrations
// index into, which is stated rather than derived: an account that was reached
// and found nothing registers no artifact and would otherwise vanish from the
// outcome.
func Register(accounts int, items []Registration) Plan {
	plan := Plan{items: items, accounts: accounts, order: make([]int, 0, len(items))}
	for _, wave := range waves {
		plan.order = append(plan.order, plan.inWave(wave)...)
	}
	return plan
}

// Total is how many artifacts the plan holds, which is what a progress
// indicator counts towards.
func (p Plan) Total() int { return len(p.items) }

func (p Plan) inWave(w Wave) []int {
	var items []int
	for i, item := range p.items {
		if item.Wave == w {
			items = append(items, i)
		}
	}
	return items
}

// Fault is how one artifact's failure should be read. The three outcomes are
// the ones a sweep actually has; recognizing which is which needs the adapters'
// error types and therefore belongs to the caller, while what each one *does*
// belongs here.
type Fault int

const (
	// FaultAccount is this account's problem and nobody else's. Its remaining
	// artifacts are abandoned — they are behind whatever broke — and the rest of
	// the plan is fetched to completion.
	//
	// "Remaining" means not yet handed to a worker, which is weaker than it was
	// when the fetch was a loop, and deliberately so: a sibling already pulling
	// bytes when its account fails runs to completion rather than being torn
	// down, because the bytes are most of the way there and a half-fetched
	// artifact is worth nothing. Under one worker the two readings coincide.
	FaultAccount Fault = iota
	// FaultVanished is an artifact that was gone before cappy could fetch it.
	// It is counted and says nothing about the account, so the account keeps
	// going.
	FaultVanished
	// FaultRun stops everything. It is the operator's decision to make, not one
	// account's loop.
	FaultRun
)

// Fetcher runs a Plan. Every field is required.
type Fetcher struct {
	// Take takes custody of one artifact's bytes. It is called from several
	// goroutines at once and must be safe for that.
	Take func(ctx context.Context, item int) error
	// Classify reads a failure from Take.
	Classify func(error) Fault
	// Checkpoint runs once before each artifact is handed to a worker, and only
	// ever on the dispatching goroutine. A refresh renews its lease here, and a
	// lease belongs to one run and is not safe for concurrent use — which is
	// the whole reason this is a port and not something a worker does for
	// itself. An error stops the run.
	Checkpoint func(ctx context.Context) error
	// Held reports that cappy already holds an artifact's bytes, so it is not
	// fetched. Asked on the dispatching goroutine as the artifact would be
	// handed out, which is after every earlier wave has finished.
	Held func(item int) bool
	// Starting announces an artifact about to be fetched: how many have started,
	// how many the plan holds, and which item this is.
	Starting func(started, total, item int)
	// EnteringWave announces a wave about to begin, and how many artifacts it
	// holds. A wave with nothing in it is not announced.
	EnteringWave func(w Wave, items int)
}

// Outcome is what the run did. Every slice is indexed rather than appended, so
// a caller reads it back in registration order however the fetches interleaved.
type Outcome struct {
	// Taken says, per artifact, whether cappy now holds its bytes.
	Taken []bool
	// Held says, per artifact, that it was not fetched because cappy already
	// held its bytes. A held artifact is not taken: this run captured nothing.
	Held []bool
	// Failed is per account: the first error that stopped it, or nil.
	Failed []error
	// Vanished is per account: how many of its artifacts were gone before cappy
	// could fetch them.
	Vanished []int
}

// Run fetches the plan: every transcript in the tenant, then every recording,
// then every drive recording nothing already holds.
//
// The waves are sequential and the artifacts inside one are not. That is the
// whole shape: a recording never holds up a transcript, and the transcripts —
// which are what a note is made from — arrive as fast as the tenant will answer
// rather than one at a time.
//
// An error here is the run being over. Anything narrower is an account's
// outcome and travels in the Outcome.
func (f Fetcher) Run(parent context.Context, plan Plan) (Outcome, error) {
	// Cancelled when one artifact's failure ends the run, so the workers still
	// pulling bytes stop rather than finishing work nothing will read.
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	r := &run{Fetcher: f, plan: plan, ctx: ctx, cancel: cancel, outcome: newOutcome(plan)}
	for _, wave := range waves {
		if err := r.fetchWave(wave); err != nil {
			return Outcome{}, err
		}
	}
	return r.outcome, nil
}

// run is one Run's state, shared between the dispatching goroutine and its
// workers; mu guards started, fatal and the per-account outcome.
type run struct {
	Fetcher
	plan   Plan
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	started int
	fatal   error
	outcome Outcome
}

// newOutcome sizes every slice up front, per artifact or per account, so each
// is indexed rather than appended.
func newOutcome(plan Plan) Outcome {
	return Outcome{
		Taken:    make([]bool, len(plan.items)),
		Held:     make([]bool, len(plan.items)),
		Failed:   make([]error, plan.accounts),
		Vanished: make([]int, plan.accounts),
	}
}

// fetchWave decides that a wave is a barrier: its artifacts are fetched at
// once, up to its concurrency, and the next wave starts only when every one has
// finished. An error is the run being over.
func (r *run) fetchWave(wave Wave) error {
	items := r.plan.inWave(wave)
	if len(items) == 0 {
		return nil
	}
	r.EnteringWave(wave, len(items))

	var workers sync.WaitGroup
	slots := make(chan struct{}, concurrencyOf(wave))

	for _, item := range items {
		// Taken before the checkpoint rather than after, so the dispatcher
		// moves at the speed of the work: the checkpoint's rhythm is one
		// renewal per artifact actually starting, which is what the lease's
		// own write-if-due arithmetic is written against.
		slots <- struct{}{}

		if r.skip(item) {
			<-slots
			continue
		}
		if err := r.Checkpoint(r.ctx); err != nil {
			<-slots
			r.cancel()
			workers.Wait()
			return err
		}
		r.announce(item)

		workers.Add(1)
		go func() {
			defer workers.Done()
			defer func() { <-slots }()
			r.record(item, r.Take(r.ctx, item))
		}()
	}

	workers.Wait()
	return r.fatal
}

// skip decides an artifact is not handed out: the run or its account is
// already over, or cappy holds its bytes, which is recorded as Held.
func (r *run) skip(item int) bool {
	r.mu.Lock()
	over := r.fatal != nil || r.outcome.Failed[r.plan.items[item].Account] != nil
	r.mu.Unlock()
	if over {
		return true
	}
	if r.Held(item) {
		r.outcome.Held[item] = true
		return true
	}
	return false
}

// announce numbers an artifact among those started and says it is starting.
func (r *run) announce(item int) {
	r.mu.Lock()
	r.started++
	nth := r.started
	r.mu.Unlock()
	r.Starting(nth, r.plan.Total(), item)
}

// record decides what one Take's result means: taken, the run's end, one more
// vanished artifact, or its account's first failure.
func (r *run) record(item int, err error) {
	account := r.plan.items[item].Account

	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		r.outcome.Taken[item] = true
		return
	}
	switch r.Classify(err) {
	case FaultRun:
		if r.fatal == nil {
			r.fatal = err
			r.cancel()
		}
	case FaultVanished:
		r.outcome.Vanished[account]++
	default:
		if r.outcome.Failed[account] == nil {
			// The artifacts this account already gave up stay taken: they
			// are stored with their sidecars, and discarding them would only
			// mean fetching them again.
			r.outcome.Failed[account] = err
		}
	}
}
