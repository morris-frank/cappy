package atomicfile

import (
	"path/filepath"
	"testing"
)

// The no-op must open nothing, not merely skip the Sync: a path that is not a
// directory, or is not there at all, still reports success.
//
// This test is dormant. The _windows_test.go suffix is a build constraint and
// CI runs ubuntu-latest and macos-latest, so `go test ./...` reports "no tests
// to run" for it on every runner this repository has; it starts discriminating
// the day a windows job exists and not before. It was verified by hand in the
// only way available — copied into a non-suffixed file on a checkout without
// this change, where it fails at os.Open with "no such file or directory,
// want nil". That is what would come back if somebody folded the two
// implementations into one again, and it is the failure this file will catch
// once something runs it.
func TestSyncDirOpensNothingOnWindows(t *testing.T) {
	if err := syncDir(filepath.Join(t.TempDir(), "no-such-directory")); err != nil {
		t.Fatalf("syncDir = %v, want nil", err)
	}
}
