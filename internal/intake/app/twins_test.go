package app_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/app"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
)

// heldCaptures is custody as the store lists it: key to capture, by kind.
type heldCaptures map[domain.SourceKind]map[string]domain.Intake

func (h heldCaptures) List(_ context.Context, kind domain.SourceKind) ([]string, error) {
	var keys []string
	for key := range h[kind] {
		keys = append(keys, key)
	}
	return keys, nil
}

func (h heldCaptures) Capture(_ context.Context, key string) (domain.Intake, error) {
	for _, captures := range h {
		if capture, ok := captures[key]; ok {
			return capture, nil
		}
	}
	return domain.Intake{}, nil
}

func held(hash, quickXor string) domain.Intake {
	return domain.Intake{Artifact: domain.CapturedArtifact{Ref: artifact.Ref{ContentHash: hash}, QuickXorHash: quickXor}}
}

func TestDriveTwinsNamesOnlyTheDriveCopyOfHeldTeamsBytes(t *testing.T) {
	custody := heldCaptures{
		domain.SourceKindTeams: {
			"intake/teams/recording":     held("sha256:aa", ""),
			"intake/teams/measured":      held("sha256:cc", "xor-cc"),
			"intake/teams/unrelated.vtt": held("sha256:dd", ""),
		},
		domain.SourceKindOneDrive: {
			"intake/onedrive/twin":       held("sha256:aa", ""),
			"intake/onedrive/drive-only": held("sha256:bb", ""),
			"intake/onedrive/measured":   held("sha256:cc", "xor-cc"),
		},
	}

	twins, err := app.DriveTwins(context.Background(), custody)
	if err != nil {
		t.Fatalf("DriveTwins() error = %v", err)
	}
	want := []app.DriveTwin{
		{Drive: "intake/onedrive/measured", Teams: "intake/teams/measured", ContentHash: "sha256:cc"},
		{Drive: "intake/onedrive/twin", Teams: "intake/teams/recording", ContentHash: "sha256:aa", Refetch: true},
	}
	if len(twins) != len(want) {
		t.Fatalf("DriveTwins() = %+v, want %+v", twins, want)
	}
	for i := range want {
		if twins[i] != want[i] {
			t.Errorf("twin %d = %+v, want %+v", i, twins[i], want[i])
		}
	}
}

func heldAt(id, hash string, day int) domain.Intake {
	return domain.Intake{
		ID:         domain.IntakeID(id),
		CapturedAt: time.Date(2026, 9, day, 0, 0, 0, 0, time.UTC),
		Artifact:   domain.CapturedArtifact{Ref: artifact.Ref{ContentHash: hash}},
	}
}

// One set of identical Teams bytes keeps the capture a meeting cites, else the
// earliest held, and names every other one; bytes no other capture holds, and
// a drive copy, are never named.
func TestTeamsDuplicatesKeepTheCitedElseTheEarliest(t *testing.T) {
	custody := heldCaptures{
		domain.SourceKindTeams: {
			"intake/teams/a-early": heldAt("a1", "sha256:aa", 1),
			"intake/teams/a-cited": heldAt("a2", "sha256:aa", 3),
			"intake/teams/a-late":  heldAt("a3", "sha256:aa", 5),
			"intake/teams/b-late":  heldAt("b1", "sha256:bb", 4),
			"intake/teams/b-early": heldAt("b2", "sha256:bb", 2),
			"intake/teams/alone":   heldAt("c1", "sha256:cc", 1),
		},
		domain.SourceKindOneDrive: {
			"intake/onedrive/copy": heldAt("d1", "sha256:cc", 1),
		},
	}
	cited := func(id domain.IntakeID) bool { return id == "a2" }

	duplicates, err := app.TeamsDuplicates(context.Background(), custody, cited)
	if err != nil {
		t.Fatalf("TeamsDuplicates() error = %v", err)
	}
	want := []app.TeamsDuplicate{
		{Duplicate: "intake/teams/a-early", Kept: "intake/teams/a-cited", ContentHash: "sha256:aa"},
		{Duplicate: "intake/teams/a-late", Kept: "intake/teams/a-cited", ContentHash: "sha256:aa"},
		{Duplicate: "intake/teams/b-late", Kept: "intake/teams/b-early", ContentHash: "sha256:bb"},
	}
	if !slices.Equal(duplicates, want) {
		t.Errorf("TeamsDuplicates() = %+v, want %+v", duplicates, want)
	}
}

// pairedCaptures answers a sidecar only once both reads are in flight, so a
// pass reading one capture at a time never gets past the first.
type pairedCaptures struct {
	heldCaptures
	arrived *sync.WaitGroup
}

func (p pairedCaptures) Capture(ctx context.Context, key string) (domain.Intake, error) {
	p.arrived.Done()
	both := make(chan struct{})
	go func() { p.arrived.Wait(); close(both) }()
	select {
	case <-both:
	case <-time.After(5 * time.Second):
		return domain.Intake{}, errors.New("read alone")
	}
	return p.heldCaptures.Capture(ctx, key)
}

// A sweep over every Teams capture reads their sidecars in parallel: read one
// at a time against the bucket, custody's thousands took minutes.
func TestTeamsDuplicatesReadsCapturesInParallel(t *testing.T) {
	var arrived sync.WaitGroup
	arrived.Add(2)
	custody := pairedCaptures{heldCaptures{domain.SourceKindTeams: {
		"intake/teams/a": held("sha256:aa", ""),
		"intake/teams/b": held("sha256:aa", ""),
	}}, &arrived}
	duplicates, err := app.TeamsDuplicates(context.Background(), custody, func(domain.IntakeID) bool { return false })
	if err != nil || len(duplicates) != 1 {
		t.Fatalf("TeamsDuplicates() = %+v, %v, want one duplicate read in parallel", duplicates, err)
	}
}
