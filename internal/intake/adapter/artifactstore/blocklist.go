package artifactstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"sync"

	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// ErrBlocked is a Put of a source the blocklist names: never stored.
var ErrBlocked = errors.New("artifactstore: the blocklist names this source")

// blocklistPrefix holds one empty object per entry, named by its digest, so
// adding one is a create and never a rewrite.
const blocklistPrefix = "blocklist/"

// blocks is the store's blocklist, read once per Store.
type blocks struct {
	pepper []byte
	once   sync.Once
	list   domain.Blocklist
	err    error
}

// Blocked reports whether the blocklist names source. Entries and no pepper
// is domain.ErrNoPepper: what cannot be ruled out is never stored.
func (s Store) Blocked(ctx context.Context, source domain.Source) (bool, error) {
	b := s.blocks
	b.once.Do(func() {
		var keys []string
		if keys, b.err = s.objects.List(ctx, blocklistPrefix); b.err != nil {
			return
		}
		digests := make([]string, 0, len(keys))
		for _, key := range keys {
			digests = append(digests, path.Base(key))
		}
		b.list, b.err = domain.NewBlocklist(b.pepper, digests)
	})
	if b.err != nil {
		return false, fmt.Errorf("artifactstore: read blocklist: %w", b.err)
	}
	return b.list.Blocks(source), nil
}

// Block adds source to the blocklist. Already listed is no error.
func (s Store) Block(ctx context.Context, source domain.Source) error {
	if len(s.blocks.pepper) == 0 {
		return domain.ErrNoPepper
	}
	err := s.objects.Create(ctx, blocklistPrefix+domain.BlockDigest(s.blocks.pepper, source), bytes.NewReader(nil))
	if err != nil && !errors.Is(err, objectstore.ErrExists) {
		return fmt.Errorf("artifactstore: block: %w", err)
	}
	return nil
}

// Purge removes the capture at key and everything kept beside it, the
// sidecar first: the package doc's fourth exception. A caller blocks its
// source first, or the next pass listing it stores it again.
func (s Store) Purge(ctx context.Context, key string) error {
	remover, ok := s.objects.(objectstore.Remover)
	if !ok {
		return fmt.Errorf("artifactstore: %T cannot remove %s", s.objects, key)
	}
	if err := s.removePair(ctx, key); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
		return err
	}
	for _, beside := range []string{key + proposalSuffix, key + sessionSuffix} {
		if err := remover.Remove(ctx, beside); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
			return fmt.Errorf("artifactstore: remove %s: %w", s.objects.Location(beside), err)
		}
	}
	return nil
}
