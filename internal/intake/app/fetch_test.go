package app_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/app"
)

// recorder is a Fetcher whose Take does nothing but say when it ran. Every test
// below is about the order and the shape of the calls rather than about bytes,
// which is the whole reason this package holds the rule: a sweep's fetch order
// is decidable without a tenant, a store or a binary.
type recorder struct {
	mu       sync.Mutex
	started  []int
	finished []int

	take       func(ctx context.Context, item int) error
	classify   func(error) app.Fault
	checkpoint func(context.Context) error
	held       func(item int) bool

	inFlight atomic.Int64
	peak     atomic.Int64
	// checkpointOverlap counts checkpoints that ran while another was running.
	// The lease a checkpoint renews is explicitly not safe for concurrent use.
	inCheckpoint      atomic.Int64
	checkpointOverlap atomic.Int64
}

func (r *recorder) fetcher() app.Fetcher {
	return app.Fetcher{
		Take: func(ctx context.Context, item int) error {
			now := r.inFlight.Add(1)
			for {
				peak := r.peak.Load()
				if now <= peak || r.peak.CompareAndSwap(peak, now) {
					break
				}
			}
			defer r.inFlight.Add(-1)

			r.mu.Lock()
			r.started = append(r.started, item)
			r.mu.Unlock()

			var err error
			if r.take != nil {
				err = r.take(ctx, item)
			}

			r.mu.Lock()
			r.finished = append(r.finished, item)
			r.mu.Unlock()
			return err
		},
		Classify: func(err error) app.Fault {
			if r.classify != nil {
				return r.classify(err)
			}
			return app.FaultAccount
		},
		Checkpoint: func(ctx context.Context) error {
			if r.inCheckpoint.Add(1) > 1 {
				r.checkpointOverlap.Add(1)
			}
			defer r.inCheckpoint.Add(-1)
			if r.checkpoint != nil {
				return r.checkpoint(ctx)
			}
			return nil
		},
		Held: func(item int) bool {
			return r.held != nil && r.held(item)
		},
		Starting:     func(int, int, int) {},
		EnteringWave: func(app.Wave, int) {},
	}
}

func (r *recorder) order() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int(nil), r.started...)
}

// transcripts and recordings, one account each, registered interleaved so a
// plan that merely preserved discovery order would fail this.
func mixed() []app.Registration {
	return []app.Registration{
		{Account: 0, Wave: app.WaveRecordings},
		{Account: 0, Wave: app.WaveTranscripts},
		{Account: 1, Wave: app.WaveRecordings},
		{Account: 1, Wave: app.WaveTranscripts},
	}
}

// The ordering rule, stated on the plan rather than observed through a run: a
// transcript is kilobytes and a recording is hundreds of megabytes, so a sweep
// that fetched them in discovery order would hold every note back behind video
// nothing is waiting for.
func TestEveryTranscriptIsOrderedBeforeEveryRecording(t *testing.T) {
	plan := app.Register(2, mixed())

	order := plan.Order()
	if len(order) != 4 {
		t.Fatalf("Order() = %v, want all four items", order)
	}
	if order[0] != 1 || order[1] != 3 {
		t.Errorf("Order() = %v, want the two transcripts first, in registration order", order)
	}
	if order[2] != 0 || order[3] != 2 {
		t.Errorf("Order() = %v, want the two recordings last, in registration order", order)
	}
}

// A drive recording is so often the Teams recording again that it waits for
// every other recording: a copy is only recognisable once the recording it
// copies is held.
func TestADriveRecordingIsOrderedAfterEveryOtherRecording(t *testing.T) {
	plan := app.Register(1, []app.Registration{
		{Account: 0, Wave: app.WaveDriveRecordings},
		{Account: 0, Wave: app.WaveRecordings},
		{Account: 0, Wave: app.WaveTranscripts},
	})

	if order := plan.Order(); len(order) != 3 || order[0] != 2 || order[1] != 1 || order[2] != 0 {
		t.Errorf("Order() = %v, want transcripts, recordings, then drive recordings", order)
	}
}

// Asked at the moment an artifact would be handed out, and so after every
// earlier wave has finished: what the recordings wave took is held by the time
// a drive recording is asked about. A held artifact is never fetched, is not
// taken this run, and costs its account nothing.
func TestAHeldArtifactIsNeverFetched(t *testing.T) {
	registrations := []app.Registration{
		{Account: 0, Wave: app.WaveDriveRecordings},
		{Account: 0, Wave: app.WaveDriveRecordings},
		{Account: 1, Wave: app.WaveRecordings},
	}
	var teamsTaken atomic.Bool
	rec := &recorder{}
	rec.take = func(_ context.Context, item int) error {
		if item == 2 {
			teamsTaken.Store(true)
		}
		return nil
	}
	rec.held = func(item int) bool { return item == 0 && teamsTaken.Load() }

	outcome, err := rec.fetcher().Run(t.Context(), app.Register(2, registrations))
	if err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}

	if order := rec.order(); len(order) != 2 || order[0] != 2 || order[1] != 1 {
		t.Errorf("started = %v, want the recording and then only the drive recording nothing holds", order)
	}
	if !outcome.Held[0] || outcome.Taken[0] {
		t.Errorf("item 0 held/taken = %v/%v, want held and not taken", outcome.Held[0], outcome.Taken[0])
	}
	if outcome.Held[1] || !outcome.Taken[1] {
		t.Errorf("item 1 held/taken = %v/%v, want taken", outcome.Held[1], outcome.Taken[1])
	}
	if outcome.Failed[0] != nil {
		t.Errorf("account 0 failed with %v, want a held artifact to cost it nothing", outcome.Failed[0])
	}
}

// The same rule under concurrency, which is where it could quietly stop being
// true: a pool fed the whole plan at once would have a recording in flight
// while transcripts were still outstanding, and the ordering would buy nothing.
func TestNoRecordingStartsWhileATranscriptIsOutstanding(t *testing.T) {
	registrations := make([]app.Registration, 0, 24)
	for i := range 12 {
		registrations = append(registrations,
			app.Registration{Account: i, Wave: app.WaveRecordings},
			app.Registration{Account: i, Wave: app.WaveTranscripts},
		)
	}
	plan := app.Register(12, registrations)

	var (
		mu                 sync.Mutex
		transcriptsRunning int
		violated           bool
	)
	rec := &recorder{}
	rec.take = func(_ context.Context, item int) error {
		recording := registrations[item].Wave == app.WaveRecordings

		mu.Lock()
		if recording && transcriptsRunning > 0 {
			violated = true
		}
		if !recording {
			transcriptsRunning++
		}
		mu.Unlock()

		time.Sleep(time.Millisecond)

		mu.Lock()
		if !recording {
			transcriptsRunning--
		}
		mu.Unlock()
		return nil
	}

	if _, err := rec.fetcher().Run(t.Context(), plan); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if violated {
		t.Error("a recording began while a transcript was still being fetched")
	}
}

// Parallelism is the point of the restructure, so it is asserted rather than
// assumed: a run that happened to be sequential would pass every other test
// here.
func TestAWaveFetchesMoreThanOneArtifactAtOnce(t *testing.T) {
	const items = 8
	registrations := make([]app.Registration, items)
	for i := range registrations {
		registrations[i] = app.Registration{Account: i, Wave: app.WaveTranscripts}
	}

	// Released only once enough workers have arrived, so the test proves
	// concurrency by construction instead of racing a stopwatch. A sequential
	// run deadlocks here and the test fails on its own timeout, which is the
	// honest failure: "it never got there" rather than "it was slow today".
	arrived := make(chan struct{}, items)
	release := make(chan struct{})

	rec := &recorder{}
	rec.take = func(ctx context.Context, _ int) error {
		arrived <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	done := make(chan error, 1)
	go func() { _, err := rec.fetcher().Run(t.Context(), app.Register(items, registrations)); done <- err }()

	want := min(items, app.TranscriptConcurrency)
	for range want {
		<-arrived
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}

	if peak := rec.peak.Load(); peak < 2 {
		t.Errorf("peak concurrency = %d, want more than one artifact in flight", peak)
	}
	if peak := rec.peak.Load(); peak > int64(app.TranscriptConcurrency) {
		t.Errorf("peak concurrency = %d, want at most %d — the Graph throttle is what bounds this",
			peak, app.TranscriptConcurrency)
	}
}

// The checkpoint is the caller's lease renewal, and lease.Lease says in so many
// words that it is not safe for concurrent use. The pool therefore has to keep
// it on the dispatching goroutine; nothing else in the run would notice if it
// stopped doing so.
func TestTheCheckpointNeverRunsConcurrentlyWithItself(t *testing.T) {
	registrations := make([]app.Registration, 16)
	for i := range registrations {
		registrations[i] = app.Registration{Account: i % 3, Wave: app.WaveTranscripts}
	}

	rec := &recorder{}
	rec.take = func(context.Context, int) error {
		time.Sleep(time.Millisecond)
		return nil
	}
	rec.checkpoint = func(context.Context) error {
		time.Sleep(time.Millisecond)
		return nil
	}

	if _, err := rec.fetcher().Run(t.Context(), app.Register(3, registrations)); err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if overlap := rec.checkpointOverlap.Load(); overlap != 0 {
		t.Errorf("%d checkpoints ran while another was running, want 0", overlap)
	}
}

// A checkpoint that fails is the run losing its lease: somebody else is writing
// the same keys, so this run stops rather than finishing the plan.
func TestAFailedCheckpointStopsTheRun(t *testing.T) {
	registrations := make([]app.Registration, 8)
	for i := range registrations {
		registrations[i] = app.Registration{Account: 0, Wave: app.WaveTranscripts}
	}

	lost := errors.New("lease: no longer held by this run")
	var checkpoints atomic.Int64
	rec := &recorder{}
	rec.checkpoint = func(context.Context) error {
		if checkpoints.Add(1) > 2 {
			return lost
		}
		return nil
	}

	if _, err := rec.fetcher().Run(t.Context(), app.Register(1, registrations)); !errors.Is(err, lost) {
		t.Fatalf("Run() error = %v, want %v", err, lost)
	}
	if got := len(rec.order()); got > 2 {
		t.Errorf("%d artifacts were fetched, want at most the 2 the lease covered", got)
	}
}

// One account failing is one account's problem. Its remaining artifacts are
// abandoned — they are behind whatever broke — and everybody else is fetched to
// completion, because a tenant of forty accounts meets a policy refusal on one
// of them on any given day.
func TestAnAccountsFailureStopsOnlyItsOwnRemainingArtifacts(t *testing.T) {
	registrations := []app.Registration{
		{Account: 0, Wave: app.WaveTranscripts},
		{Account: 0, Wave: app.WaveRecordings},
		{Account: 1, Wave: app.WaveTranscripts},
		{Account: 1, Wave: app.WaveRecordings},
	}

	refused := errors.New("403 from the drive")
	rec := &recorder{}
	rec.take = func(_ context.Context, item int) error {
		if item == 0 {
			return refused
		}
		return nil
	}

	outcome, err := rec.fetcher().Run(t.Context(), app.Register(2, registrations))
	if err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if !errors.Is(outcome.Failed[0], refused) {
		t.Errorf("account 0 failed with %v, want %v", outcome.Failed[0], refused)
	}
	if outcome.Failed[1] != nil {
		t.Errorf("account 1 failed with %v, want nil", outcome.Failed[1])
	}
	if outcome.Taken[1] {
		t.Error("the failed account's recording was fetched, want it abandoned")
	}
	if !outcome.Taken[2] || !outcome.Taken[3] {
		t.Errorf("Taken = %v, want the other account fetched to completion", outcome.Taken)
	}
}

// An artifact that vanished between discovery and fetch — Teams retention
// expiring on an old transcript — says nothing about the organizer, so it is
// counted rather than charged to them.
func TestAVanishedArtifactDoesNotFailItsAccount(t *testing.T) {
	registrations := []app.Registration{
		{Account: 0, Wave: app.WaveTranscripts},
		{Account: 0, Wave: app.WaveRecordings},
	}

	gone := errors.New("404")
	rec := &recorder{}
	rec.take = func(_ context.Context, item int) error {
		if item == 0 {
			return gone
		}
		return nil
	}
	rec.classify = func(error) app.Fault { return app.FaultVanished }

	outcome, err := rec.fetcher().Run(t.Context(), app.Register(1, registrations))
	if err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if outcome.Failed[0] != nil {
		t.Errorf("account 0 failed with %v, want nil", outcome.Failed[0])
	}
	if outcome.Vanished[0] != 1 {
		t.Errorf("Vanished = %d, want 1", outcome.Vanished[0])
	}
	if !outcome.Taken[1] {
		t.Error("the account's remaining artifact was abandoned, want it fetched")
	}
}

// Changed bytes are a decision for the operator rather than for one organizer's
// share of the plan, so the whole run stops and says so.
func TestARunFaultStopsEverything(t *testing.T) {
	registrations := make([]app.Registration, 32)
	for i := range registrations {
		registrations[i] = app.Registration{Account: i % 4, Wave: app.WaveTranscripts}
	}

	changed := errors.New("artifactstore: stored bytes differ from the fetched bytes")
	rec := &recorder{}
	rec.take = func(_ context.Context, item int) error {
		if item == 0 {
			return changed
		}
		<-time.After(time.Millisecond)
		return nil
	}
	rec.classify = func(err error) app.Fault {
		if errors.Is(err, changed) {
			return app.FaultRun
		}
		return app.FaultAccount
	}

	if _, err := rec.fetcher().Run(t.Context(), app.Register(4, registrations)); !errors.Is(err, changed) {
		t.Fatalf("Run() error = %v, want %v", err, changed)
	}
	if got := len(rec.order()); got >= len(registrations) {
		t.Errorf("%d of %d artifacts were fetched, want the run stopped early", got, len(registrations))
	}
}

// A plan with nothing in a wave skips it rather than announcing an empty one,
// and a plan with nothing at all is a run that had nothing to do.
func TestAnEmptyPlanRunsNothing(t *testing.T) {
	var waves []app.Wave
	rec := &recorder{}
	fetcher := rec.fetcher()
	fetcher.EnteringWave = func(w app.Wave, _ int) { waves = append(waves, w) }

	outcome, err := fetcher.Run(t.Context(), app.Register(0, nil))
	if err != nil {
		t.Fatalf("Run() error = %v, want nil", err)
	}
	if len(waves) != 0 {
		t.Errorf("announced %v, want no wave at all", waves)
	}
	if len(outcome.Taken) != 0 {
		t.Errorf("Taken = %v, want empty", outcome.Taken)
	}
}
