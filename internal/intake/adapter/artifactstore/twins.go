package artifactstore

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// RemoveTeamsDuplicate removes the Teams capture at key, sidecar and bytes,
// beside the Teams capture at keep: the package doc's second exception, and
// only it. Which one is kept is intake/app's TeamsDuplicates to decide; this is
// the line that refuses, whatever a caller decided, a key that is not a Teams
// capture, the kept one itself, or one whose bytes keep's sidecar does not
// state — re-read here, so bytes that differ are never removed.
func (s Store) RemoveTeamsDuplicate(ctx context.Context, key, keep string) error {
	teams := path.Join(intakeDir, string(domain.SourceKindTeams)) + "/"
	if !strings.HasPrefix(key, teams) || !strings.HasPrefix(keep, teams) || key == keep {
		return fmt.Errorf("artifactstore: %s is not a Teams duplicate of %s", key, keep)
	}
	removed, err := s.readSidecar(ctx, key)
	if err != nil {
		return err
	}
	kept, err := s.readSidecar(ctx, keep)
	if err != nil {
		return err
	}
	if removed == nil || kept == nil || removed.Artifact.ContentHash != kept.Artifact.ContentHash {
		return fmt.Errorf("artifactstore: %s and %s do not hold the same bytes, and only a duplicate is ever removed", key, keep)
	}
	return s.removePair(ctx, key)
}

// RemoveZoteroAnnotation removes the Zotero capture at key, sidecar and bytes:
// the package doc's third exception, and only it. Whether the item is an
// annotation is Zotero's to answer and the caller's to ask; this is the line
// that refuses, whatever a caller decided, a key of any other source.
func (s Store) RemoveZoteroAnnotation(ctx context.Context, key string) error {
	if !strings.HasPrefix(key, path.Join(intakeDir, string(domain.SourceKindZotero))+"/") {
		return fmt.Errorf("artifactstore: %s is not a Zotero capture, and only a Zotero annotation is ever removed", key)
	}
	return s.removePair(ctx, key)
}

// removePair removes one capture, the sidecar first. Interrupted between the
// two, the store is left with bytes nothing describes — the state an
// interrupted Put already leaves, which List never names and Put never adopts
// — and never with a sidecar describing bytes that are gone. A key already
// removed is objectstore.ErrNotFound.
func (s Store) removePair(ctx context.Context, key string) error {
	remover, ok := s.objects.(objectstore.Remover)
	if !ok {
		return fmt.Errorf("artifactstore: %T cannot remove %s", s.objects, key)
	}
	if err := remover.Remove(ctx, key+sidecarSuffix); err != nil {
		return fmt.Errorf("artifactstore: remove sidecar for %s: %w", s.objects.Location(key), err)
	}
	if err := remover.Remove(ctx, key); err != nil {
		return fmt.Errorf("artifactstore: remove %s: %w", s.objects.Location(key), err)
	}
	return nil
}
