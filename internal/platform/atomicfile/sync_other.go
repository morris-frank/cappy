//go:build !darwin

package atomicfile

import "os"

func sync(f *os.File) error { return f.Sync() }
