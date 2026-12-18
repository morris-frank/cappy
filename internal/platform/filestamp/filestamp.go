// Package filestamp says what a set of files is as it stands now, so a
// reading of them can be kept until one is written: two equal stamps, each
// taken before its reading, mean nothing either reading read was written
// between them, and a read that starts after a write sees it. It is the check
// on the files a write touches, never a timer.
//
// A stamp is each path's size, mode and modification time, never its bytes:
// reading every byte is the cost a kept reading exists to avoid. What that
// misses is a rewrite of the same size in the same clock tick, which is why a
// stamp holding a time younger than Racy is not settled, and a reading is
// not kept under it.
package filestamp

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Racy is how recent a time may be before a stamp holding it cannot tell a
// second write in the same tick from none: a filesystem's time is as coarse
// as a second (HFS+), and a kernel's clock tick besides.
const Racy = 2 * time.Second

// Stamp accumulates the paths a reading reads, in the order they are added,
// into a hash, whose writes never fail.
type Stamp struct {
	sum     hash.Hash
	horizon time.Time
	settled bool
}

// New starts a stamp taken at now, the time Racy is counted back from.
func New(now time.Time) *Stamp {
	return &Stamp{sum: sha256.New(), horizon: now.Add(-Racy), settled: true}
}

// File adds path. An absent one is stamped as absent, which is no error:
// a file a write creates moves the stamp as one it rewrites does.
func (s *Stamp) File(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		_, _ = fmt.Fprintf(s.sum, "%s\x00absent\n", path)
		return nil
	}
	if err != nil {
		return err
	}
	s.add(path, info)
	return nil
}

// Tree adds root and every path under it, each directory's entries in name
// order, descending into none that skip names. An absent root is stamped
// as absent, as File's is.
func (s *Stamp) Tree(root string, skip func(path string) bool) error {
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil && path != root && errors.Is(err, fs.ErrNotExist) {
			return nil // removed mid-walk, which moves its directory's time
		}
		if err != nil {
			return err
		}
		if path != root && skip != nil && skip(path) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil // removed mid-walk, as above
		}
		if err != nil {
			return err
		}
		s.add(path, info)
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		_, _ = fmt.Fprintf(s.sum, "%s\x00absent\n", root)
		return nil
	}
	return err
}

func (s *Stamp) add(path string, info fs.FileInfo) {
	_, _ = fmt.Fprintf(s.sum, "%s\x00%d\x00%o\x00%d\n", path, info.Size(), info.Mode(), info.ModTime().UnixNano())
	s.settled = s.settled && info.ModTime().Before(s.horizon)
}

// Sum is the stamp, and whether every time it holds is older than Racy: a
// reading is kept under a settled stamp alone.
func (s *Stamp) Sum() (string, bool) {
	return hex.EncodeToString(s.sum.Sum(nil)), s.settled
}
