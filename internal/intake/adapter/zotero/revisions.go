package zotero

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/morris-frank/cappy/internal/gen/contract/intakesidecar"
	"github.com/morris-frank/cappy/internal/intake/contract"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// Revisions holds each later version of an item's metadata beside its
// capture, because the capture's sidecar is never rewritten: a child note
// edited or an annotation added while the file stays the same bytes is the
// same capture, and its sidecar keeps the metadata it was taken with.
//
// A version is held whole, in the sidecar's own zotero shape, at
// <locator>/<version>.json, create-only: what Zotero said of the item at that
// version is never edited, and the highest version of sidecar and revisions
// is the item's. Per item and not per capture, so a capture taken before
// metadata was held reads the item's too.
type Revisions struct{ objects objectstore.Store }

// NewRevisions returns Revisions over the data root's store.
func NewRevisions(objects objectstore.Store) Revisions { return Revisions{objects: objects} }

// Latest is the highest version of the item's metadata held for intake's
// item: its sidecar's, or a later one held beside it. nil is none held.
func (r Revisions) Latest(ctx context.Context, intake domain.Intake) (*domain.ZoteroItem, error) {
	latest := intake.Association.Zotero
	keys, err := r.objects.List(ctx, intake.Source.Locator+"/")
	if err != nil {
		return nil, fmt.Errorf("zotero: list revisions of %s: %w", intake.Source.Locator, err)
	}
	newest, at := "", 0
	if latest != nil {
		at = latest.Version
	}
	for _, key := range keys {
		version, err := strconv.Atoi(strings.TrimSuffix(path.Base(key), ".json"))
		if err != nil || !strings.HasSuffix(key, ".json") || path.Dir(key) != intake.Source.Locator {
			continue
		}
		if version > at {
			newest, at = key, version
		}
	}
	if newest == "" {
		return latest, nil
	}
	object, err := r.objects.Get(ctx, newest)
	if err != nil {
		return nil, fmt.Errorf("zotero: read revision %s: %w", r.objects.Location(newest), err)
	}
	var held intakesidecar.ZoteroItem
	if err := json.Unmarshal(object.Data, &held); err != nil {
		return nil, fmt.Errorf("zotero: decode revision %s: %w", r.objects.Location(newest), err)
	}
	return contract.ZoteroFromSidecar(&held), nil
}

// Keep holds current beside intake's capture where it is a later version
// than any held, and reports whether it wrote one.
func (r Revisions) Keep(ctx context.Context, intake domain.Intake, current *domain.ZoteroItem) (bool, error) {
	if current == nil {
		return false, nil
	}
	latest, err := r.Latest(ctx, intake)
	if err != nil {
		return false, err
	}
	if latest != nil && current.Version <= latest.Version {
		return false, nil
	}
	body, err := json.MarshalIndent(contract.ZoteroToSidecar(current), "", "  ")
	if err != nil {
		return false, fmt.Errorf("zotero: marshal revision: %w", err)
	}
	key := intake.Source.Locator + "/" + strconv.Itoa(current.Version) + ".json"
	switch err := r.objects.Create(ctx, key, bytes.NewReader(append(body, '\n'))); {
	case errors.Is(err, objectstore.ErrExists):
		// A concurrent pass held this same version first.
		return false, nil
	case err != nil:
		return false, fmt.Errorf("zotero: hold revision %s: %w", r.objects.Location(key), err)
	}
	return true, nil
}
