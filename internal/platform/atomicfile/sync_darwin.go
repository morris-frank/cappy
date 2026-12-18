package atomicfile

import (
	"os"
	"syscall"
)

// sync is fsync(2) and not os.File.Sync, which on darwin is F_FULLFSYNC: a
// flush of the drive's own cache that every parallel check on one Mac queued
// behind, half of cmd/cappy-corpus's test time (2026-10-05). Plain fsync orders
// the bytes before the link but trusts the drive's cache, as SQLite's default
// does on macOS; a power cut can lose the last writes, never tear one, since
// the publish is still a link of a complete file. The operator's call; Linux,
// where the worker keeps custody, still flushes in full.
func sync(f *os.File) error {
	return syscall.Fsync(int(f.Fd()))
}
