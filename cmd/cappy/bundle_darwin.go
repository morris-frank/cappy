package main

import (
	"errors"
	"io/fs"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// mounts is this machine's mount table, read through getfsstat(2).
func mounts() ([]mount, error) {
	n, err := unix.Getfsstat(nil, unix.MNT_NOWAIT)
	if err != nil {
		return nil, err
	}
	buf := make([]unix.Statfs_t, n)
	if n, err = unix.Getfsstat(buf, unix.MNT_NOWAIT); err != nil {
		return nil, err
	}
	all := make([]mount, 0, n)
	for _, s := range buf[:n] {
		all = append(all, mount{from: unix.ByteSliceToString(s.Mntfromname[:]), on: unix.ByteSliceToString(s.Mntonname[:])})
	}
	return all, nil
}

// unquarantine removes com.apple.quarantine from every file in the bundle, as
// `xattr -dr` would, through removexattr(2) and not a process.
func unquarantine(app string) error {
	return filepath.WalkDir(app, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := unix.Lremovexattr(path, "com.apple.quarantine"); err != nil && !errors.Is(err, unix.ENOATTR) {
			return err
		}
		return nil
	})
}
