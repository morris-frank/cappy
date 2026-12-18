package agentsession

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// codexLockDir is where codex keeps one writer lock per thread, under its
// CODEX_HOME.
const codexLockDir = "thread-writer-locks"

// codexLocks is a readable Codex lock directory; the zero value is one that
// was absent or could not be read, and measures nothing.
type codexLocks struct{ dir string }

// readCodexLocks opens the reading of Codex's writer locks.
//
// Measured on 2026-09-25 against codex-cli 0.156.1: a running session holds
// an flock on <CODEX_HOME>/thread-writer-locks/<thread-id>.lock, the thread id
// being its rollout header's id, and removes the file when it ends. So a held
// lock is running, and a free one — what a crashed writer leaves — or an
// absent one is ended. A directory that is absent or unreadable is unknown: a
// codex that writes no locks has told cappy nothing.
func readCodexLocks(dir string) codexLocks {
	if dir == "" {
		return codexLocks{}
	}
	if _, err := os.ReadDir(dir); err != nil {
		return codexLocks{}
	}
	return codexLocks{dir: dir}
}

// liveness probes one thread's lock with a shared, non-blocking flock, which
// conflicts with the writer's and is released at once.
func (l codexLocks) liveness(id string) domain.Liveness {
	if l.dir == "" || id == "" {
		return domain.LivenessUnknown
	}
	file, err := os.Open(filepath.Join(l.dir, id+".lock"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return domain.LivenessDead
		}
		return domain.LivenessUnknown
	}
	defer func() { _ = file.Close() }()

	switch err := syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); {
	case err == nil:
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		return domain.LivenessDead
	case errors.Is(err, syscall.EWOULDBLOCK):
		return domain.LivenessRunning
	default:
		return domain.LivenessUnknown
	}
}
