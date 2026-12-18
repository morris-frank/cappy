package app

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

// TwinCustody lists one source kind's captures and reads each record back.
// Implemented by internal/intake/adapter/artifactstore's Reader.
type TwinCustody interface {
	List(ctx context.Context, kind domain.SourceKind) ([]string, error)
	Capture(ctx context.Context, key string) (domain.Intake, error)
}

// DriveTwin is a OneDrive capture whose bytes a Teams capture already holds.
type DriveTwin struct {
	// Drive and Teams are the two captures' store keys. Only Drive is ever
	// removed.
	Drive, Teams string
	ContentHash  string
	// Refetch says the Teams capture states no QuickXorHash, so once the drive
	// copy is gone nothing held names the drive item's hash, and the next sweep
	// that lists it downloads it once more. Not backfilled, by the operator's
	// answer of 2026-09-25: one download, once, is cheaper than a pass that
	// reads every held recording back.
	Refetch bool
}

// DriveTwins names every OneDrive capture sharing its content hash with a held
// Teams capture — identical bytes, which custody already treats as one object —
// ordered by drive key. A drive capture no Teams capture shares bytes with is
// not a twin, however alike its name or date: those move, the hash does not.
func DriveTwins(ctx context.Context, custody TwinCustody) ([]DriveTwin, error) {
	teams, err := captures(ctx, custody, domain.SourceKindTeams)
	if err != nil {
		return nil, err
	}
	byHash := map[string]domain.Intake{}
	teamsKey := map[string]string{}
	for _, key := range teams.keys {
		hash := teams.held[key].Artifact.ContentHash
		if _, taken := byHash[hash]; !taken {
			byHash[hash], teamsKey[hash] = teams.held[key], key
		}
	}

	drive, err := captures(ctx, custody, domain.SourceKindOneDrive)
	if err != nil {
		return nil, err
	}
	var twins []DriveTwin
	for _, key := range drive.keys {
		hash := drive.held[key].Artifact.ContentHash
		held, ok := byHash[hash]
		if !ok {
			continue
		}
		twins = append(twins, DriveTwin{
			Drive:       key,
			Teams:       teamsKey[hash],
			ContentHash: hash,
			Refetch:     held.Artifact.QuickXorHash == "",
		})
	}
	return twins, nil
}

type heldKind struct {
	keys []string
	held map[string]domain.Intake
}

// captures reads one kind, keys sorted so the first Teams capture of some bytes
// is the same one on every run, its sidecars read concurrently as browse's are.
func captures(ctx context.Context, custody TwinCustody, kind domain.SourceKind) (heldKind, error) {
	keys, err := custody.List(ctx, kind)
	if err != nil {
		return heldKind{}, err
	}
	keys = slices.Clone(keys)
	slices.SortFunc(keys, strings.Compare)
	intakes := make([]domain.Intake, len(keys))
	errs := make([]error, len(keys))
	concurrently(len(keys), func(i int) {
		intakes[i], errs[i] = custody.Capture(ctx, keys[i])
	})
	if err := errors.Join(errs...); err != nil {
		return heldKind{}, err
	}
	out := heldKind{keys: keys, held: make(map[string]domain.Intake, len(keys))}
	for i, key := range keys {
		out.held[key] = intakes[i]
	}
	return out, nil
}

// TeamsDuplicate is a Teams capture whose bytes another Teams capture, under
// another locator, already holds.
type TeamsDuplicate struct {
	// Duplicate is removed; Kept, its store key beside the same bytes, never.
	Duplicate, Kept string
	ContentHash     string
}

// TeamsDuplicates names, for each set of Teams captures sharing one content
// hash, every one but the capture kept: the earliest held that a meeting
// cites, else the earliest held. Bytes only one Teams capture holds are no
// duplicate, however alike its locator or date. Ordered by duplicate key.
func TeamsDuplicates(ctx context.Context, custody TwinCustody, cited func(domain.IntakeID) bool) ([]TeamsDuplicate, error) {
	teams, err := captures(ctx, custody, domain.SourceKindTeams)
	if err != nil {
		return nil, err
	}
	// Cited first, then earliest custody; keys are sorted, so a tie keeps the
	// first and the same capture is kept on every run.
	outranks := func(a, b domain.Intake) bool {
		if cited(a.ID) != cited(b.ID) {
			return cited(a.ID)
		}
		return a.CapturedAt.Before(b.CapturedAt)
	}
	kept := map[string]string{}
	for _, key := range teams.keys {
		hash := teams.held[key].Artifact.ContentHash
		if other, taken := kept[hash]; !taken || outranks(teams.held[key], teams.held[other]) {
			kept[hash] = key
		}
	}
	var duplicates []TeamsDuplicate
	for _, key := range teams.keys {
		hash := teams.held[key].Artifact.ContentHash
		if kept[hash] != key {
			duplicates = append(duplicates, TeamsDuplicate{Duplicate: key, Kept: kept[hash], ContentHash: hash})
		}
	}
	return duplicates, nil
}
