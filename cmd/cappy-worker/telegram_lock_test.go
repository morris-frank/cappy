package main

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

// clock is a test's time, moved by hand.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func lockFor(store objectstore.Store, holder string, c *clock) *chatLock {
	l := newSurfaceLock(store, "slack", "xapp-secret", holder)
	l.now = c.Now
	return l
}

// Two workers with one token: whichever takes the lock first holds it, the
// other is refused while it is renewed, and a renewal by a worker that lost
// it is refused too.
func TestTwoWorkersWithOneTokenNeverBothHoldTheLock(t *testing.T) {
	store, c := objectstoretest.NewMemory(), &clock{now: time.Unix(1_700_000_000, 0)}
	a, b := lockFor(store, "laptop", c), lockFor(store, "vm", c)

	if held, _, err := a.take(t.Context()); err != nil || !held {
		t.Fatalf("the first take: %v, %v", held, err)
	}
	for range 5 {
		c.advance(chatLockTTL / 3)
		if err := a.renew(t.Context()); err != nil {
			t.Fatalf("renew: %v", err)
		}
		held, holder, err := b.take(t.Context())
		if err != nil || held || holder.Holder != "laptop" {
			t.Fatalf("the second worker took a renewed lock: %v, %+v, %v", held, holder, err)
		}
	}
}

// A dead holder stops renewing, and once its lock is past its expiry the
// next worker takes it; the dead one, were it to wake, cannot renew.
func TestADeadHoldersExpiredLockIsTaken(t *testing.T) {
	store, c := objectstoretest.NewMemory(), &clock{now: time.Unix(1_700_000_000, 0)}
	dead, next := lockFor(store, "laptop", c), lockFor(store, "vm", c)
	if held, _, err := dead.take(t.Context()); err != nil || !held {
		t.Fatalf("take: %v, %v", held, err)
	}
	c.advance(chatLockTTL - time.Second)
	if held, _, _ := next.take(t.Context()); held {
		t.Fatal("a lock still inside its expiry was taken")
	}
	c.advance(2 * time.Second)
	if held, _, err := next.take(t.Context()); err != nil || !held {
		t.Fatalf("an expired lock was not taken: %v, %v", held, err)
	}
	if err := dead.renew(t.Context()); err == nil {
		t.Error("the dead holder renewed a lock it had lost")
	}
}

// The whole loop: two workers running chat on one token never poll at the
// same time, the one without the lock says so once and badges it, and it
// takes over when the holder stops.
func TestTwoWorkersWithOneTokenNeverBothPoll(t *testing.T) {
	store, c := objectstoretest.NewMemory(), &clock{now: time.Unix(1_700_000_000, 0)}
	var polling, overlap atomic.Int32
	poll := func(ctx context.Context) {
		if polling.Add(1) > 1 {
			overlap.Add(1)
		}
		<-ctx.Done()
		polling.Add(-1)
	}

	ctxA, stopA := context.WithCancel(t.Context())
	stateA, stateB := &chatState{}, &chatState{}
	doneA := make(chan struct{})
	go func() {
		defer close(doneA)
		holdChat(ctxA, lockFor(store, "laptop", c), stateA, time.Millisecond, poll)
	}()
	waitFor(t, func() bool { return stateA.reading().Polling })

	ctxB, stopB := context.WithCancel(t.Context())
	defer stopB()
	doneB := make(chan struct{})
	go func() { defer close(doneB); holdChat(ctxB, lockFor(store, "vm", c), stateB, time.Millisecond, poll) }()
	waitFor(t, func() bool { return stateB.reading().Known })
	if r := stateB.reading(); r.Polling || !strings.Contains(r.Why, "laptop") {
		t.Fatalf("the second worker's chat: %+v, want off naming the holder", r)
	}

	stopA()
	<-doneA
	waitFor(t, func() bool { return stateB.reading().Polling })
	stopB()
	<-doneB
	if overlap.Load() != 0 {
		t.Errorf("two workers polled at once %d times", overlap.Load())
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(time.Millisecond)
	}
}

// The key names the app by a digest, never by its token.
func TestTheLockKeyCarriesNoToken(t *testing.T) {
	if key := surfaceLockKey("slack", "xapp-secret"); strings.Contains(key, "secret") || strings.Contains(key, "xapp") {
		t.Errorf("key %q carries the token", key)
	}
}

// The worker shares the surfaces' locks with the operator's Mac through a bucket
// named for the lock alone: CAPPY_GCS_BUCKET would move its run records and
// queue there too, and make every one-shot a Job.
func TestTheChatLockBucketMovesNothingElse(t *testing.T) {
	t.Setenv(envBucket, "")
	t.Setenv(envChatLockBucket, "example-corpus")
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())

	lock, err := chatLockStore(config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := lock.(*gcs.Store); !ok {
		t.Errorf("lock store = %T, want the bucket", lock)
	}
	data, err := dataStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := data.(localfs.Store); !ok {
		t.Errorf("data store = %T, want the data root", data)
	}
}
