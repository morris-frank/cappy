package objectstoretest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// Memory is an in-process Store. It exists so the contract can be exercised
// without a bucket, and so tests of everything built on top of a Store can run
// without credentials or an emulator.
//
// Its generations are a counter rather than a content hash, which models GCS
// rather than the filesystem backend: writing identical bytes still produces a
// new generation, so a caller that assumes otherwise fails here rather than in
// production.
type Memory struct {
	mu      sync.Mutex
	objects map[string]objectstore.Object
	next    uint64
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory {
	return &Memory{objects: make(map[string]objectstore.Object)}
}

// Get implements Store.
func (m *Memory) Get(_ context.Context, key string) (objectstore.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	object, ok := m.objects[key]
	if !ok {
		return objectstore.Object{}, fmt.Errorf("%q: %w", key, objectstore.ErrNotFound)
	}
	// A copy, because the caller must not be able to reach into the store
	// through the slice it was handed.
	return objectstore.Object{Data: bytes.Clone(object.Data), Generation: object.Generation}, nil
}

// Open implements Opener, over a copy of the bytes.
func (m *Memory) Open(ctx context.Context, key string) (objectstore.Blob, error) {
	object, err := m.Get(ctx, key)
	if err != nil {
		return objectstore.Blob{}, err
	}
	return objectstore.Blob{ReadSeekCloser: nopCloser{bytes.NewReader(object.Data)}, Size: int64(len(object.Data)), Generation: object.Generation}, nil
}

type nopCloser struct{ io.ReadSeeker }

func (nopCloser) Close() error { return nil }

// Create implements Store.
func (m *Memory) Create(_ context.Context, key string, body io.Reader) error {
	// Read before taking the lock: body is a network stream for a recording,
	// and holding the store shut for the length of a download would serialise
	// every other writer behind it. The cost is that two creates can both read
	// their body and only then discover the key is taken, which is the same
	// wasted download a conditional request makes over the network.
	data, err := io.ReadAll(body)
	if err != nil {
		return fmt.Errorf("objectstore: read body for %q: %w", key, err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.objects[key]; ok {
		return fmt.Errorf("%q: %w", key, objectstore.ErrExists)
	}
	m.objects[key] = objectstore.Object{Data: data, Generation: m.mint()}
	return nil
}

// Replace implements Store.
func (m *Memory) Replace(_ context.Context, key string, data []byte, generation objectstore.Generation) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	object, ok := m.objects[key]
	if !ok {
		return fmt.Errorf("%q: %w", key, objectstore.ErrNotFound)
	}
	if object.Generation != generation {
		return fmt.Errorf("%q is at %s, not %s: %w", key, object.Generation, generation, objectstore.ErrStale)
	}
	m.objects[key] = objectstore.Object{Data: bytes.Clone(data), Generation: m.mint()}
	return nil
}

// Remove implements Remover.
func (m *Memory) Remove(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.objects[key]; !ok {
		return fmt.Errorf("%q: %w", key, objectstore.ErrNotFound)
	}
	delete(m.objects, key)
	return nil
}

// List implements Store.
func (m *Memory) List(_ context.Context, prefix string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	keys := make([]string, 0, len(m.objects))
	for key := range m.objects {
		if strings.HasPrefix(key, prefix) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys, nil
}

// Digests implements Store.
func (m *Memory) Digests(_ context.Context, prefix string) (map[string]objectstore.Digest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	digests := map[string]objectstore.Digest{}
	for key, object := range m.objects {
		if strings.HasPrefix(key, prefix) {
			digests[key] = objectstore.DigestOf(object.Data)
		}
	}
	return digests, nil
}

// Location implements Store. Nothing persists an in-memory location, so this
// only has to be unambiguous.
func (m *Memory) Location(key string) string { return "mem://" + key }

// mint returns the next generation. The caller holds the lock.
func (m *Memory) mint() objectstore.Generation {
	m.next++
	return objectstore.Generation(strconv.FormatUint(m.next, 10))
}
