package lease_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/lease"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

const key = "meetings/abc.lease"

func TestAcquireOnAFreeKeySucceeds(t *testing.T) {
	store := objectstoretest.NewMemory()

	held, err := acquire(t, store, "run-a", at(9, 0))
	if err != nil {
		t.Fatalf("Acquire() error = %v, want nil", err)
	}
	if err := held.Release(context.Background()); err != nil {
		t.Errorf("Release() error = %v, want nil", err)
	}
}

// The whole point: a second refresh of one tenant does not start.
func TestAcquireWhileHeldIsRefused(t *testing.T) {
	store := objectstoretest.NewMemory()

	if _, err := acquire(t, store, "run-a", at(9, 0)); err != nil {
		t.Fatalf("first Acquire() error = %v, want nil", err)
	}

	_, err := acquire(t, store, "run-b", at(9, 5))
	if !errors.Is(err, lease.ErrHeld) {
		t.Fatalf("second Acquire() error = %v, want ErrHeld", err)
	}
	// An operator looking at a refused run needs to know who has it, or the only
	// remedy is to wait and guess.
	if !strings.Contains(err.Error(), "run-a") {
		t.Errorf("error = %q, want it to name the holder", err)
	}
}

// A terminated process cannot release anything, so the lease has to be
// recoverable without it. Expiry is what makes a crash cost one interval rather
// than every run after it.
func TestAcquireAfterExpiryTakesOver(t *testing.T) {
	store := objectstoretest.NewMemory()

	if _, err := acquire(t, store, "crashed", at(9, 0)); err != nil {
		t.Fatalf("first Acquire() error = %v, want nil", err)
	}

	if _, err := acquire(t, store, "next", at(9, 31)); err != nil {
		t.Errorf("Acquire() after expiry error = %v, want the takeover to succeed", err)
	}
}

// Expiry is the moment more than one run believes the lease is free, so the
// takeover is the one step that has to be exclusive.
func TestOnlyOneContenderTakesOverAnExpiredLease(t *testing.T) {
	store := objectstoretest.NewMemory()

	if _, err := acquire(t, store, "crashed", at(9, 0)); err != nil {
		t.Fatalf("first Acquire() error = %v, want nil", err)
	}

	const contenders = 8
	errs := make([]error, contenders)

	var ready, done sync.WaitGroup
	ready.Add(contenders)
	done.Add(contenders)
	start := make(chan struct{})
	for i := range contenders {
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			_, errs[i] = acquire(t, store, "contender-"+string(rune('a'+i)), at(9, 31))
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()

	won := 0
	for i, err := range errs {
		switch {
		case err == nil:
			won++
		case !errors.Is(err, lease.ErrHeld):
			t.Errorf("contender %d error = %v, want nil or ErrHeld", i, err)
		}
	}
	if won != 1 {
		t.Errorf("%d contenders took over the lease, want exactly 1", won)
	}
}

// The concurrent test above mostly refuses its losers at the expiry re-check,
// because whoever won has already written a fresh expiry by the time they look.
// The narrower window — reading the lease as expired and losing the conditional
// write itself — needs the loss injected to be reached at all.
func TestATakeoverThatLosesTheWriteIsRefused(t *testing.T) {
	store := objectstoretest.NewMemory()

	if _, err := acquire(t, store, "crashed", at(9, 0)); err != nil {
		t.Fatalf("first Acquire() error = %v, want nil", err)
	}

	_, err := acquire(t, lostWrite{store}, "contender", at(9, 31))
	if !errors.Is(err, lease.ErrHeld) {
		t.Errorf("Acquire() error = %v, want ErrHeld: the takeover did not land", err)
	}
}

// Between the write that claims the lease and the read that learns its
// generation, an expired lease can be taken over. Trusting the write would leave
// this run holding the other one's generation, which its next renewal would use
// to replace a lease that is not its own.
func TestAcquireDoesNotTrustAWriteItCannotReadBack(t *testing.T) {
	elsewhere, err := json.Marshal(map[string]any{
		"holder":     "somebody-else",
		"acquiredAt": at(9, 0),
		"expiresAt":  at(10, 0),
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	_, err = acquire(t, impostor{objectstoretest.NewMemory(), elsewhere}, "run-a", at(9, 1))
	if !errors.Is(err, lease.ErrHeld) {
		t.Errorf("Acquire() error = %v, want ErrHeld", err)
	}
}

// lostWrite is a store whose conditional writes always lose, which is what a
// contender's replacement does when another run got there a moment earlier.
type lostWrite struct{ objectstore.Store }

func (lostWrite) Replace(context.Context, string, []byte, objectstore.Generation) error {
	return objectstore.ErrStale
}

// impostor answers every read with somebody else's record.
type impostor struct {
	objectstore.Store
	record []byte
}

func (i impostor) Get(context.Context, string) (objectstore.Object, error) {
	return objectstore.Object{Data: i.record, Generation: "1"}, nil
}

// A refresh outlives the interval: 92 artifacts with recordings among them take
// longer than any expiry short enough to make a crash cheap.
func TestRenewExtendsTheExpiry(t *testing.T) {
	store := objectstoretest.NewMemory()
	clock := &clock{now: at(9, 0)}

	held, err := lease.Acquire(context.Background(), store, key, "long-run", lease.WithClock(clock.read))
	if err != nil {
		t.Fatalf("Acquire() error = %v, want nil", err)
	}

	clock.set(at(9, 20))
	if err := held.Renew(context.Background()); err != nil {
		t.Fatalf("Renew() error = %v, want nil", err)
	}

	// Past the original expiry, inside the renewed one.
	if _, err := acquire(t, store, "intruder", at(9, 40)); !errors.Is(err, lease.ErrHeld) {
		t.Errorf("Acquire() error = %v, want ErrHeld: the renewal moved the expiry", err)
	}
}

// A run that has lost the lease must stop, because whoever took it is already
// writing. Carrying on is what the lease exists to prevent.
func TestRenewAfterATakeoverIsLost(t *testing.T) {
	store := objectstoretest.NewMemory()
	clock := &clock{now: at(9, 0)}

	held, err := lease.Acquire(context.Background(), store, key, "slow", lease.WithClock(clock.read))
	if err != nil {
		t.Fatalf("Acquire() error = %v, want nil", err)
	}

	if _, err := acquire(t, store, "took-over", at(9, 31)); err != nil {
		t.Fatalf("takeover Acquire() error = %v, want nil", err)
	}

	clock.set(at(9, 32))
	if err := held.Renew(context.Background()); !errors.Is(err, lease.ErrLost) {
		t.Errorf("Renew() error = %v, want ErrLost", err)
	}
}

// The ordinary case, and the reason a scheduled refresh every ten minutes is not
// blocked for the whole expiry by a run that finished in one.
func TestReleaseLetsTheNextRunAcquireImmediately(t *testing.T) {
	store := objectstoretest.NewMemory()

	held, err := acquire(t, store, "run-a", at(9, 0))
	if err != nil {
		t.Fatalf("Acquire() error = %v, want nil", err)
	}
	if err := held.Release(context.Background()); err != nil {
		t.Fatalf("Release() error = %v, want nil", err)
	}

	if _, err := acquire(t, store, "run-b", at(9, 1)); err != nil {
		t.Errorf("Acquire() after Release() error = %v, want nil", err)
	}
}

// Releasing what somebody else now holds must not take it from them, and must
// not fail a run that has otherwise succeeded — Release is deferred, and its
// error would be the last word on a good refresh.
func TestReleaseAfterATakeoverLeavesTheNewHolderAlone(t *testing.T) {
	store := objectstoretest.NewMemory()

	held, err := acquire(t, store, "slow", at(9, 0))
	if err != nil {
		t.Fatalf("Acquire() error = %v, want nil", err)
	}
	if _, err := acquire(t, store, "took-over", at(9, 31)); err != nil {
		t.Fatalf("takeover Acquire() error = %v, want nil", err)
	}

	if err := held.Release(context.Background()); err != nil {
		t.Errorf("Release() error = %v, want nil", err)
	}
	if _, err := acquire(t, store, "third", at(9, 32)); !errors.Is(err, lease.ErrHeld) {
		t.Errorf("Acquire() error = %v, want ErrHeld: the new holder was released out from under it", err)
	}
}

func acquire(t *testing.T, store objectstore.Store, holder string, now time.Time) (*lease.Lease, error) {
	t.Helper()

	return lease.Acquire(context.Background(), store, key, holder,
		lease.WithClock(func() time.Time { return now }))
}

func at(hour, minute int) time.Time {
	return time.Date(2026, 8, 12, hour, minute, 0, 0, time.UTC)
}

// clock is a movable now, mutex-guarded because a renewal test reads it from the
// lease while the test writes it.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) read() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *clock) set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = at
}

// The failure this prevents: a hosted meetings sweep renewed before each of 191
// artifacts, and fetchOrder puts every cheap artifact first, so the run opened
// with a burst of sub-second iterations and GCS refused the lease object's
// mutations with a 429 thirty-six seconds in. A renewal not yet due must
// therefore leave the object alone — asserted through the generation, because
// an unchanged generation is the store's own word that nothing was written.
func TestRenewalsThatAreNotDueDoNotWrite(t *testing.T) {
	store := objectstoretest.NewMemory()
	clock := &clock{now: at(9, 0)}

	held, err := lease.Acquire(context.Background(), store, key, "fast-loop", lease.WithClock(clock.read))
	if err != nil {
		t.Fatalf("Acquire() error = %v, want nil", err)
	}

	object, err := store.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("Get() error = %v, want nil", err)
	}
	acquired := object.Generation

	// A hundred artifacts inside one second, which is the shape that took the
	// 429: without the due-check this is a hundred mutations of one object.
	for i := 0; i < 100; i++ {
		if err := held.Renew(context.Background()); err != nil {
			t.Fatalf("Renew() error = %v, want nil", err)
		}
	}

	object, err = store.Get(context.Background(), key)
	if err != nil {
		t.Fatalf("Get() error = %v, want nil", err)
	}
	if object.Generation != acquired {
		t.Errorf("generation = %v, want %v: renewals that were not due wrote to the lease",
			object.Generation, acquired)
	}

	// Still a lease, and still renewable once it is actually due.
	clock.set(at(9, 20))
	if err := held.Renew(context.Background()); err != nil {
		t.Fatalf("Renew() error = %v, want nil", err)
	}
	if _, err := acquire(t, store, "intruder", at(9, 40)); !errors.Is(err, lease.ErrHeld) {
		t.Errorf("Acquire() error = %v, want ErrHeld: the due renewal moved the expiry", err)
	}
}
