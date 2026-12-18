package artifactstore_test

import (
	"context"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

// A Teams duplicate is removed only beside a kept Teams capture of the same
// bytes: never the kept one itself, never one whose bytes differ, never a
// drive capture, whatever the caller believed.
func TestRemoveTeamsDuplicateTakesOnlyIdenticalTeamsBytes(t *testing.T) {
	ctx := context.Background()
	objects := objectstoretest.NewMemory()
	store := artifactstore.New(objects, nil)
	put := func(body, locator string, kind domain.SourceKind) string {
		t.Helper()
		result, err := store.Put(ctx, request(body, func(r *artifactstore.Request) {
			r.Source = domain.Source{Kind: kind, Locator: locator}
		}))
		if err != nil {
			t.Fatalf("Put(%s) error = %v", locator, err)
		}
		return result.Key
	}
	kept := put("mp4", "first-locator", domain.SourceKindTeams)
	duplicate := put("mp4", "second-locator", domain.SourceKindTeams)
	differs := put("other mp4", "third-locator", domain.SourceKindTeams)
	drive := put("mp4", "01NT6JLH22DZFPVUYJCZCLOS5QANJJ7IWT", domain.SourceKindOneDrive)

	for _, refused := range []struct{ key, keep string }{
		{kept, kept}, {differs, kept}, {kept, differs}, {drive, kept}, {duplicate, drive},
	} {
		if err := store.RemoveTeamsDuplicate(ctx, refused.key, refused.keep); err == nil {
			t.Errorf("RemoveTeamsDuplicate(%s, keep %s) error = nil, want a refusal", refused.key, refused.keep)
		}
	}
	if err := store.RemoveTeamsDuplicate(ctx, duplicate, kept); err != nil {
		t.Fatalf("RemoveTeamsDuplicate(duplicate) error = %v, want nil", err)
	}

	keys, err := objects.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if strings.HasPrefix(key, duplicate) {
			t.Errorf("store still holds %s", key)
		}
	}
	if len(keys) != 6 {
		t.Errorf("store holds %v, want the three other pairs whole", keys)
	}
}

// A Zotero annotation's removal takes a Zotero capture's pair, and refuses
// any other source's key, whatever the caller believed.
func TestRemoveZoteroAnnotationTakesOnlyAZoteroCapture(t *testing.T) {
	ctx := context.Background()
	objects := objectstoretest.NewMemory()
	store := artifactstore.New(objects, nil)
	annotation, err := store.Put(ctx, request("json", func(r *artifactstore.Request) {
		r.Source = domain.Source{Kind: domain.SourceKindZotero, Locator: "zotero/groups/6463098/items/NAEYR9J3"}
	}))
	if err != nil {
		t.Fatalf("Put(zotero) error = %v", err)
	}
	teams, err := store.Put(ctx, request("mp4", intakeID(secondIntake)))
	if err != nil {
		t.Fatalf("Put(teams) error = %v", err)
	}
	if err := store.RemoveZoteroAnnotation(ctx, teams.Key); err == nil {
		t.Error("RemoveZoteroAnnotation(teams) error = nil, want a refusal")
	}
	if err := store.RemoveZoteroAnnotation(ctx, annotation.Key); err != nil {
		t.Fatalf("RemoveZoteroAnnotation(zotero) error = %v, want nil", err)
	}
	keys, err := objects.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{teams.Key, artifactstore.SidecarKey(teams.Key)}; strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Errorf("store holds %v, want only the Teams pair %v", keys, want)
	}
}
