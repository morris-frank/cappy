// Package localfs implements objectstore.Store over a directory, which is what
// cappy uses when it is not hosted.
//
// The one thing a filesystem does not have is a generation. This backend
// derives one from the bytes, which is the only honest answer available: a file
// cannot say who last wrote it, only what it currently holds. That makes
// "replace only at the generation I read" mean "replace only if nothing has
// changed since I read", which is what the callers actually want — and it has
// one visible difference from GCS, recorded in the tests: rewriting identical
// bytes leaves the generation alone.
//
// The compare and the swap are two syscalls, so the check is advisory against a
// second process. cappy's contract is one refresh at a time; within one process
// that rule holds, and against a second one this narrows the race rather than
// closing it. Closing it needs a lock file, which is worth adding the day two
// marios are meant to share a directory and not before.
package localfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// Permissions for what the store writes. Objects are cappy's own data, readable
// by the operator and nobody else's business to edit.
const (
	objectPerm fs.FileMode = 0o644
	dirPerm    fs.FileMode = 0o755
)

// Store is a directory addressed as an object store.
type Store struct{ root string }

// New returns a store over root. Resolving root from the environment is the
// composition root's job, which keeps this testable against a temporary
// directory.
func New(root string) Store { return Store{root: root} }

// Get implements objectstore.Store.
func (s Store) Get(_ context.Context, key string) (objectstore.Object, error) {
	path, err := s.path(key)
	if err != nil {
		return objectstore.Object{}, err
	}

	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return objectstore.Object{}, fmt.Errorf("%q: %w", key, objectstore.ErrNotFound)
	}
	if err != nil {
		return objectstore.Object{}, fmt.Errorf("localfs: read %q: %w", key, err)
	}

	return objectstore.Object{Data: data, Generation: generationOf(data)}, nil
}

// Open implements objectstore.Opener. The file is the stream, so a range is
// a seek on it.
func (s Store) Open(_ context.Context, key string) (objectstore.Blob, error) {
	path, err := s.path(key)
	if err != nil {
		return objectstore.Blob{}, err
	}
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return objectstore.Blob{}, fmt.Errorf("%q: %w", key, objectstore.ErrNotFound)
	}
	if err != nil {
		return objectstore.Blob{}, fmt.Errorf("localfs: open %q: %w", key, err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return objectstore.Blob{}, fmt.Errorf("localfs: stat %q: %w", key, err)
	}
	return objectstore.Blob{ReadSeekCloser: file, Size: info.Size(), Modified: info.ModTime()}, nil
}

// Create implements objectstore.Store.
func (s Store) Create(_ context.Context, key string, body io.Reader) error {
	path, err := s.path(key)
	if err != nil {
		return err
	}
	// The directories a key implies are the store's to make. atomicfile stages
	// into the destination's own directory, so it has to exist first.
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return fmt.Errorf("localfs: create directory for %q: %w", key, err)
	}

	staged, err := atomicfile.Stage(path, body, objectPerm)
	if err != nil {
		return fmt.Errorf("localfs: stage %q: %w", key, err)
	}
	defer staged.Discard()

	if err := atomicfile.Publish(staged); err != nil {
		if errors.Is(err, atomicfile.ErrExists) {
			return fmt.Errorf("%q: %w", key, objectstore.ErrExists)
		}
		return fmt.Errorf("localfs: publish %q: %w", key, err)
	}
	return nil
}

// Replace implements objectstore.Store.
func (s Store) Replace(ctx context.Context, key string, data []byte, generation objectstore.Generation) error {
	current, err := s.Get(ctx, key)
	if err != nil {
		return err
	}
	if current.Generation != generation {
		return fmt.Errorf("%q is at %s, not %s: %w", key, current.Generation, generation, objectstore.ErrStale)
	}

	path, err := s.path(key)
	if err != nil {
		return err
	}
	if err := atomicfile.Replace(path, data, objectPerm); err != nil {
		return fmt.Errorf("localfs: replace %q: %w", key, err)
	}
	return nil
}

// Remove implements objectstore.Remover.
func (s Store) Remove(_ context.Context, key string) error {
	path, err := s.path(key)
	if err != nil {
		return err
	}
	switch err := os.Remove(path); {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%q: %w", key, objectstore.ErrNotFound)
	case err != nil:
		return fmt.Errorf("localfs: remove %q: %w", key, err)
	}
	return nil
}

// List implements objectstore.Store by walking the directory the prefix names.
//
// A prefix here is a key prefix and not necessarily a directory, so the walk
// starts at the last complete directory in it and filters the rest. A missing
// directory means nothing has been written, which is an empty answer.
func (s Store) List(_ context.Context, prefix string) ([]string, error) {
	start := path.Dir(prefix)
	if start == "." {
		start = ""
	}
	root, err := s.path2(start)
	if err != nil {
		return nil, err
	}

	var keys []string
	err = filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return filepath.SkipAll
		case err != nil:
			return err
		case entry.IsDir():
			return nil
		}

		relative, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		key := path.Join(start, filepath.ToSlash(relative))
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("localfs: list %q: %w", prefix, err)
	}

	slices.Sort(keys)
	return keys, nil
}

// Digests implements objectstore.Store by hashing each listed file: on a disk
// a read is what a digest costs, and it is local.
func (s Store) Digests(ctx context.Context, prefix string) (map[string]objectstore.Digest, error) {
	keys, err := s.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	digests := make(map[string]objectstore.Digest, len(keys))
	for _, key := range keys {
		object, err := s.Get(ctx, key)
		if err != nil {
			return nil, err
		}
		digests[key] = objectstore.DigestOf(object.Data)
	}
	return digests, nil
}

// Location implements objectstore.Store. A key that will not resolve has no
// location, and saying so beats inventing one: this is called to record where
// something is.
func (s Store) Location(key string) string {
	path, err := s.path(key)
	if err != nil {
		return ""
	}
	return path
}

// path resolves a key to a location under the root, and refuses anything that
// would land outside it. A key is data: it is derived from a locator, and a
// locator comes from a tenant.
func (s Store) path(key string) (string, error) {
	if key == "" {
		return "", fmt.Errorf("localfs: empty key")
	}
	return s.path2(key)
}

// path2 is path without the empty-key refusal, because List legitimately
// resolves the root itself when its prefix names no directory.
func (s Store) path2(key string) (string, error) {
	// filepath.Join would quietly reinterpret "/etc/passwd" as a path under the
	// root. Landing somewhere safe is not the same as being asked for something
	// sensible, and silently rewriting a key hides the bug that produced it.
	if strings.HasPrefix(key, "/") {
		return "", fmt.Errorf("localfs: key %q is absolute", key)
	}

	root, err := filepath.Abs(s.root)
	if err != nil {
		return "", fmt.Errorf("localfs: resolve root: %w", err)
	}
	path := filepath.Join(root, filepath.FromSlash(key))

	// Join has already lexically cleaned the "..", so this compares the result
	// rather than searching the input for patterns — a check on the answer
	// cannot be evaded by spelling the question differently.
	if path != root && !strings.HasPrefix(path, root+string(filepath.Separator)) {
		return "", fmt.Errorf("localfs: key %q resolves outside the store", key)
	}
	return path, nil
}

// generationOf is the version a filesystem can prove: what the object holds.
func generationOf(data []byte) objectstore.Generation {
	return objectstore.Generation(contenthash.String(string(data)))
}
