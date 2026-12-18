// Package atomicfile implements the staged-then-published artifact
// write: an artifact becomes visible under its final name already complete and
// already durable, or it does not become visible at all. "Already durable" is
// a claim about the name as well as the bytes, and it holds everywhere but
// Windows, which offers no supported call that would make it true — stated at
// syncDir in atomicfile_windows.go. On darwin "durable" trusts the drive's cache
// (sync_darwin.go).
//
// The publish step is link(2), not rename(2). rename is atomic but clobbers
// unconditionally, which would silently discard the refusal-to-clobber that
// cappy's writers already get right. link fails with EEXIST if the destination
// exists, and does so atomically — so staging and failing closed compose in one
// call instead of one replacing the other.
//
// This costs a filesystem that supports hard links. Every filesystem cappy
// writes artifacts to does; one that does not fails loudly on write rather than
// losing data quietly.
package atomicfile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrExists reports that the destination was already there. Callers that want
// fail-closed semantics match this; nothing here ever overwrites.
var ErrExists = errors.New("atomicfile: file already exists")

// File is one artifact to publish.
type File struct {
	Path string
	Data []byte
	Perm fs.FileMode
}

// WriteNew stages data next to path, fsyncs it, and publishes it under path.
// It returns ErrExists if path already exists, and leaves no partial file
// behind on any failure.
func WriteNew(path string, data []byte, perm fs.FileMode) error {
	return WriteNewSet(File{Path: path, Data: data, Perm: perm})
}

// WriteNewSet publishes several artifacts that belong together. Every file is
// staged and fsynced before any of them is published, so a failure to produce
// the bytes cannot leave a half-written set on disk. If a publish fails, the
// names already published in this call are removed again.
//
// The residual window is a crash between two link(2) calls — microseconds, with
// every byte already durable. Closing it completely needs a transaction and a
// manifest, which is not worth building for the two files transcribe writes;
// This records the window rather than pretending it is closed.
func WriteNewSet(files ...File) error {
	staged := make([]*Staged, 0, len(files))
	defer func() {
		for _, s := range staged {
			s.Discard()
		}
	}()

	for _, f := range files {
		s, err := Stage(f.Path, bytes.NewReader(f.Data), f.Perm)
		if err != nil {
			return err
		}
		staged = append(staged, s)
	}

	return Publish(staged...)
}

// Replace publishes data under path whether or not something is already there,
// staging and fsyncing the bytes first exactly as WriteNew does.
//
// It is the one writer here that clobbers, and it exists for seven callers:
// the vault publisher rewriting a note it has already proven is still
// byte-for-byte its own output, the desk's stored hotkey binding, which is a
// setting and not an artifact, the people directory, which is a cache, the
// agentrun task library, whose entry is state that a done mark rewrites, a
// refused credential's mark, which a later refusal moves, and the watch's
// mark of when it last fired a schedule, which is a position, and the desk
// installing the team vault's shared files, which the team owns, into the
// vault root (domain.Manifest), and a binary's own shell completion script
// (cli's installCompletion). The publish
// step is rename(2) rather than link(2) precisely because it must overwrite —
// which is why this is a separate, named call and not an option on WriteNew.
// Every writer that must not clobber keeps WriteNew and its ErrExists.
func Replace(path string, data []byte, perm fs.FileMode) error {
	s, err := Stage(path, bytes.NewReader(data), perm)
	if err != nil {
		return err
	}
	defer s.Discard()

	if err := os.Rename(s.tmp, s.path); err != nil {
		return fmt.Errorf("atomicfile: replace %s: %w", path, err)
	}
	s.tmp = "" // Renamed away; there is no staging file left to discard.

	return syncDir(filepath.Dir(s.path))
}

// Staged is bytes already written and fsynced under a temporary name, not yet
// visible under their final one.
//
// It exists because an artifact's final name is not always known when its bytes
// arrive: the meeting store hashes a fetched transcript as it streams past, and
// only then knows whether those bytes are new, unchanged, or a changed version
// that has to land beside the old one under a content-derived name. Holding the
// whole artifact in memory to defer the decision is not an option — a Teams
// recording is hundreds of megabytes.
type Staged struct {
	tmp  string
	path string
}

// Stage writes r to a temporary file beside path and fsyncs it. The caller
// publishes it with Publish or drops it with Discard;
// a Staged that is never published leaves nothing behind as long as one of
// those happens.
func Stage(path string, r io.Reader, perm fs.FileMode) (*Staged, error) {
	// The temporary file lives in the destination's own directory — not
	// os.TempDir(), so publishing is a same-filesystem link and cannot silently
	// degrade into a copy. A missing directory is therefore an error rather than
	// something to create: whether a directory should exist is the caller's
	// decision, and staging into one it did not ask for is how a typo becomes a
	// tree of empty directories.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mario-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("atomicfile: stage %s: %w", path, err)
	}

	if err := writeStaged(tmp, r, perm, path); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return nil, fmt.Errorf("atomicfile: stage %s: %w", path, err)
	}

	return &Staged{tmp: tmp.Name(), path: path}, nil
}

// Discard removes the staging file. It is safe to call after Publish, which is
// what lets a caller defer it unconditionally.
func (s *Staged) Discard() {
	if s.tmp != "" {
		_ = os.Remove(s.tmp)
	}
}

// Publish makes every staged file visible under its final name, or none of
// them. It returns ErrExists if any destination is already taken; nothing here
// ever overwrites.
func Publish(staged ...*Staged) error {
	if len(staged) == 0 {
		return nil
	}

	published := make([]string, 0, len(staged))
	for _, s := range staged {
		if err := os.Link(s.tmp, s.path); err != nil {
			for _, done := range published {
				_ = os.Remove(done)
			}
			if errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("%w: %s", ErrExists, s.path)
			}
			return fmt.Errorf("atomicfile: publish %s: %w", s.path, err)
		}
		published = append(published, s.path)
	}

	// Fsync every directory a name was created in, so the name itself survives
	// a crash and not merely the bytes it points at. On Windows syncDir is a
	// no-op and this loop buys nothing; the reason, and what it costs, is at
	// syncDir in atomicfile_windows.go.
	for _, dir := range distinctDirs(staged) {
		if err := syncDir(dir); err != nil {
			return err
		}
	}

	return nil
}

func writeStaged(tmp *os.File, r io.Reader, perm fs.FileMode, path string) error {
	// CreateTemp opens 0600. Set the caller's mode explicitly rather than
	// relying on the umask, so a published artifact's permissions do not depend
	// on the shell that started cappy.
	if err := tmp.Chmod(perm); err != nil {
		return fmt.Errorf("atomicfile: stage %s: chmod: %w", path, err)
	}
	if _, err := io.Copy(tmp, r); err != nil {
		return fmt.Errorf("atomicfile: stage %s: %w", path, err)
	}
	if err := sync(tmp); err != nil {
		return fmt.Errorf("atomicfile: stage %s: sync: %w", path, err)
	}
	return nil
}

func distinctDirs(staged []*Staged) []string {
	seen := make(map[string]struct{}, len(staged))
	dirs := make([]string, 0, len(staged))
	for _, s := range staged {
		dir := filepath.Dir(s.path)
		if _, ok := seen[dir]; ok {
			continue
		}
		seen[dir] = struct{}{}
		dirs = append(dirs, dir)
	}
	return dirs
}
