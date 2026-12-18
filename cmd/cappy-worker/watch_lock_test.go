package main

import (
	"context"
	"testing"
	"time"
)

func TestASecondWatchWaitsForTheLockTheFirstHolds(t *testing.T) {
	watchLockPoll = 10 * time.Millisecond
	t.Cleanup(func() { watchLockPoll = 2 * time.Second })
	dir := t.TempDir()
	held, err := tryWatchLock(dir)
	if err != nil {
		t.Fatal(err)
	}

	got := make(chan *watchLock, 1)
	go func() {
		lock, _ := waitWatchLock(context.Background(), dir)
		got <- lock
	}()
	select {
	case <-got:
		t.Fatal("a second watch took the lock the first holds")
	case <-time.After(50 * time.Millisecond):
	}
	held.Release()
	select {
	case lock := <-got:
		lock.Release()
	case <-time.After(2 * time.Second):
		t.Fatal("the second watch never took the lock once it was free")
	}
}
