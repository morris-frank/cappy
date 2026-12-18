package artifactstore

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

// SupersededJamie is every capture of the Jamie meeting at keep but keep,
// read off one listing and no sidecar. RemoveSupersededJamie checks each
// before it goes.
func (s Store) SupersededJamie(ctx context.Context, keep string) ([]string, error) {
	if !strings.HasPrefix(keep, jamieDir()) {
		return nil, fmt.Errorf("artifactstore: %s is not a Jamie meeting", keep)
	}
	return s.versions(ctx, keep)
}

// RemoveSupersededJamie removes the Jamie capture at key, sidecar and bytes,
// once keep holds Jamie's later answer for the same meeting: the package
// doc's sixth exception. A reader who may correct a Jamie meeting fetching it
// again replaces what cappy held with Jamie's current meetings.get answer,
// rather than keeping it beside (corpus page's "Fetch again from Jamie"): the
// answer is Jamie's whole meeting as it now stands, so an earlier one holds
// nothing Jamie still says. This is the line that refuses, whatever a caller
// decided, a key that is not a Jamie capture, keep itself, or a capture of
// another meeting than keep's.
func (s Store) RemoveSupersededJamie(ctx context.Context, key, keep string) error {
	if !strings.HasPrefix(key, jamieDir()) || !strings.HasPrefix(keep, jamieDir()) || key == keep {
		return fmt.Errorf("artifactstore: %s is not a Jamie capture %s supersedes", key, keep)
	}
	removed, err := s.readSidecar(ctx, key)
	if err != nil {
		return err
	}
	kept, err := s.readSidecar(ctx, keep)
	if err != nil {
		return err
	}
	if removed == nil || kept == nil || removed.Source.Locator != kept.Source.Locator {
		return fmt.Errorf("artifactstore: %s and %s are not captures of one Jamie meeting, and only a superseded one is ever removed", key, keep)
	}
	return s.removePair(ctx, key)
}

func jamieDir() string { return path.Join(intakeDir, string(domain.SourceKindJamie)) + "/" }
