// Package docstore keeps canonical meeting documents, addressed by their own
// content hash.
//
// A document's name is the bare hex of its hash. No human
// navigates this directory — the vault note is what a human reads — so the name
// buys nothing by being legible and costs the one property that matters:
// re-assembling an unchanged meeting produces the same bytes, which land on the
// same name, which is already there, so the run writes nothing.
package docstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

const (
	suffix = ".meeting.json"
	// storeDir sits beside meetings/overrides, under
	// the data root locally and the bucket when hosted.
	storeDir = "meetings/store"
)

// Store writes documents through an object store, which is a directory locally
// and a bucket when cappy is hosted.
type Store struct {
	Reader
	objects objectstore.Store
}

func New(objects objectstore.Store) Store {
	return Store{Reader: NewReader(objects), objects: objects}
}

// Reader is the store's read half, for a caller whose custody must stay
// untouched: fetch reads the bucket's documents through one.
type Reader struct{ reads objectstore.Reader }

func NewReader(objects objectstore.Reader) Reader { return Reader{reads: objects} }

// Result is where a document lives and whether this call is what put it there.
type Result struct {
	Hash    string
	Path    string
	Created bool
}

// Put stores document. Storing bytes that are already there is a success and
// not a conflict: identical bytes are the same object, so there
// is nothing to reconcile and nothing to report.
func (s Store) Put(ctx context.Context, document []byte) (Result, error) {
	hash := contenthash.String(string(document))
	key := keyFor(hash)
	where := s.objects.Location(key)

	err := s.objects.Create(ctx, key, bytes.NewReader(document))
	switch {
	case errors.Is(err, objectstore.ErrExists):
		return Result{Hash: hash, Path: where}, nil
	case err != nil:
		return Result{}, fmt.Errorf("docstore: write %s: %w", where, err)
	}
	return Result{Hash: hash, Path: where, Created: true}, nil
}

// List names every stored document by its own content hash, sorted.
//
// The store keeps every assembly of a meeting ever written, so this is a list
// of documents and not of meetings: which of them a later one has replaced is
// the index's rule to apply (domain.Index), not a fact this directory holds.
func (s Reader) List(ctx context.Context) ([]string, error) {
	keys, err := s.reads.List(ctx, storeDir+"/")
	if err != nil {
		return nil, fmt.Errorf("docstore: list documents: %w", err)
	}

	hashes := make([]string, 0, len(keys))
	for _, key := range keys {
		name := path.Base(key)
		if !strings.HasSuffix(name, suffix) {
			// Something else put a file here. Skipped rather than reported: a
			// name this package did not write is not a document, and the store
			// is a directory an operator can drop a note into.
			continue
		}
		hashes = append(hashes, "sha256:"+strings.TrimSuffix(name, suffix))
	}
	return hashes, nil
}

// Digests is every stored document by its hash with the digest the
// listing reports for it, in as many requests as List: no document is read.
func (s Store) Digests(ctx context.Context) (map[string]string, error) {
	listed, err := s.objects.Digests(ctx, storeDir+"/")
	if err != nil {
		return nil, fmt.Errorf("docstore: list documents: %w", err)
	}
	out := make(map[string]string, len(listed))
	for key, digest := range listed {
		if Stored(key) {
			out["sha256:"+strings.TrimSuffix(path.Base(key), suffix)] = string(digest)
		}
	}
	return out, nil
}

// Location is where the document with this hash lives, whether or not it is
// there: a run names the documents it read and wrote by it.
func (s Reader) Location(hash string) string { return s.reads.Location(keyFor(hash)) }

// Read returns one document's bytes, and checks that they are still the bytes
// the name claims.
//
// Checked because the name is derived from the content and nothing else, so the
// two disagreeing means one of them is wrong — a truncated write, a hand-edited
// document, a bucket that lost a byte. A reader that trusted the name would
// index the record under an identity it does not have, which is the one mistake
// content addressing exists to make impossible.
func (s Reader) Read(ctx context.Context, hash string) ([]byte, error) {
	key := keyFor(hash)
	object, err := s.reads.Get(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("docstore: read %s: %w", s.reads.Location(key), err)
	}

	if found := contenthash.String(string(object.Data)); found != hash {
		return nil, fmt.Errorf("docstore: %s holds %s", s.reads.Location(key), found)
	}
	return object.Data, nil
}

// Stored reports whether key is where Put keeps a document, whose bytes are
// then the ones its name hashes to and never change.
func Stored(key string) bool {
	return path.Dir(key) == storeDir && strings.HasSuffix(key, suffix)
}

// Key is where Put keeps the document hashing to hash, for a caller that
// removes one (a purge, a refetch's superseded assembly).
func Key(hash string) string { return keyFor(hash) }

func keyFor(hash string) string {
	return path.Join(storeDir, strings.TrimPrefix(hash, "sha256:")+suffix)
}
