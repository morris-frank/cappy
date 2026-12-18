//go:build !windows

package atomicfile

import (
	"fmt"
	"os"
)

// syncDir fsyncs a directory, so a name created in it survives a crash and not
// merely the bytes that name points at.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("atomicfile: sync %s: %w", dir, err)
	}
	defer func() { _ = d.Close() }()

	if err := sync(d); err != nil {
		return fmt.Errorf("atomicfile: sync %s: %w", dir, err)
	}
	return nil
}
