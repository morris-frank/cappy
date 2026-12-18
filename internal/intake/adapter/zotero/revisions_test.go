package zotero_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/adapter/zotero"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

const gtdbLocator = "zotero/groups/" + group + "/items/8SYZHBBC"

func heldIntake(meta *domain.ZoteroItem) domain.Intake {
	return domain.Intake{
		Source:      domain.Source{Kind: domain.SourceKindZotero, Locator: gtdbLocator},
		Association: domain.Association{Zotero: meta},
	}
}

// A capture's metadata is its sidecar's until a later version is held beside
// it; a version no higher than what is held writes nothing, and what is held
// is never rewritten.
func TestRevisionsHoldEachLaterVersionBesideTheCapture(t *testing.T) {
	ctx := context.Background()
	store := objectstoretest.NewMemory()
	revisions := zotero.NewRevisions(store)
	intake := heldIntake(&domain.ZoteroItem{Version: 2159, ItemType: "journalArticle"})

	if latest, err := revisions.Latest(ctx, intake); err != nil || latest.Version != 2159 {
		t.Fatalf("Latest() = %+v, %v, want the sidecar's own", latest, err)
	}
	for _, stale := range []int{2140, 2159} {
		if kept, err := revisions.Keep(ctx, intake, &domain.ZoteroItem{Version: stale, ItemType: "preprint"}); err != nil || kept {
			t.Errorf("Keep(version %d) = %t, %v, want nothing written for a version already held", stale, kept, err)
		}
	}

	edited := &domain.ZoteroItem{Version: 2172, ItemType: "journalArticle", Notes: []domain.ZoteroNote{{Key: "K3W7QZ2D", HTML: "<p>edited</p>"}}}
	if kept, err := revisions.Keep(ctx, intake, edited); err != nil || !kept {
		t.Fatalf("Keep() = %t, %v, want the later version held", kept, err)
	}
	if _, err := store.Get(ctx, gtdbLocator+"/2172.json"); err != nil {
		t.Errorf("revision at %s: %v", gtdbLocator+"/2172.json", err)
	}
	latest, err := revisions.Latest(ctx, intake)
	if err != nil || latest.Version != 2172 || len(latest.Notes) != 1 || latest.Notes[0].HTML != "<p>edited</p>" {
		t.Errorf("Latest() = %+v, %v, want the version held beside the capture", latest, err)
	}

	// Another capture of the same item reads the same revisions.
	if latest, err := revisions.Latest(ctx, heldIntake(nil)); err != nil || latest.Version != 2172 {
		t.Errorf("Latest() of a capture from before metadata = %+v, %v, want the item's held version", latest, err)
	}
	if latest, err := revisions.Latest(ctx, domain.Intake{Source: domain.Source{Kind: domain.SourceKindZotero, Locator: gtdbLocator + "X"}}); err != nil || latest != nil {
		t.Errorf("Latest() of an item nothing is held of = %+v, %v, want nil", latest, err)
	}
}

// A revision nobody can read is an error, never a capture with no metadata.
func TestAnUnreadableRevisionIsAnError(t *testing.T) {
	ctx := context.Background()
	store := objectstoretest.NewMemory()
	if err := store.Create(ctx, gtdbLocator+"/2172.json", strings.NewReader("{")); err != nil {
		t.Fatal(err)
	}
	if _, err := zotero.NewRevisions(store).Latest(ctx, heldIntake(nil)); err == nil || errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("Latest() error = %v, want the revision refused", err)
	}
}
