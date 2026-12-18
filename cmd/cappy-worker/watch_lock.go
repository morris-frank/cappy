package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// watchLockFile is the one watch per data root: `cappy-worker watch` holds it for
// its life.
// It is flock(2) and not the pid file, because a lock dies with its process
// however that process dies, and a pid file outlives a SIGKILL. watch takes it
// before the handover is armed.
const watchLockFile = "watch.lock"

// watchLockPoll is how often a watch waiting for the lock tries again.
var watchLockPoll = 2 * time.Second

var errWatchHeld = errors.New("another watch holds the lock")

type watchLock struct{ f *os.File }

// tryWatchLock takes the lock under dataDir, or answers errWatchHeld.
func tryWatchLock(dataDir string) (*watchLock, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dataDir, watchLockFile), os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // a name under the data root
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil { //nolint:gosec // a descriptor fits an int
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errWatchHeld
		}
		return nil, err
	}
	// The holder's pid, for a waiting watch's one log line; nothing decides
	// on it.
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	return &watchLock{f: f}, nil
}

// Release is safe on nil, which is a watch that ran without the lock.
func (l *watchLock) Release() {
	if l != nil {
		_ = l.f.Close()
	}
}

// waitWatchLock is how a second daemon on one data root waits for the first
// to quit rather than exiting into its supervisor's restart loop, and serves
// the moment the lock is free.
func waitWatchLock(ctx context.Context, dataDir string) (*watchLock, error) {
	said := false
	for {
		lock, err := tryWatchLock(dataDir)
		if !errors.Is(err, errWatchHeld) {
			return lock, err
		}
		if !said {
			raw, _ := os.ReadFile(filepath.Join(dataDir, watchLockFile)) //nolint:gosec // a name under the data root
			slog.InfoContext(ctx, "serve: another watch holds the lock; waiting for it", "holder", strings.TrimSpace(string(raw)))
			said = true
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(watchLockPoll):
		}
	}
}
