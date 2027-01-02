// Package vault writes cappy's notes into the operator's Obsidian vault.
//
// It is the store half of publishing and nothing else. What a note says, what it
// is called and which frontmatter keys carry its identity all arrive in a
// publish.Publication; this package decides whether writing one would destroy
// something, and writes it if not. That split is what makes it the *one* note
// store: the publisher used to take a domain.Meeting, which meant every other
// kind of note cappy writes had to grow its own copy of the compare-and-swap,
// the candidate-name walk and the six outcomes — and the transcript note, which
// grew none of them, was simply overwritten every run.
//
// Cappy overwrites nothing a human has touched. A note it wrote and a note
// somebody else wrote are told apart by frontmatter, and anything that is not an
// exact match is reported rather than replaced — see publish/app.Outcome.
//
// What "touched" means is internal/platform/okf's to decide, and it is narrower
// than the whole file: the note has a fenced region that is cappy's, and writing
// outside it no longer makes the note unupdatable.
package vault

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/okf"
	publish "github.com/morris-frank/cappy/internal/publish/app"
)

// Publisher writes notes through an object store: a directory in the operator's
// vault locally, a bucket when cappy is hosted. Choosing the backend is the
// composition root's job.
type Publisher struct{ objects objectstore.Store }

func New(objects objectstore.Store) Publisher { return Publisher{objects: objects} }

// Publish writes the note, unless something is already there that cappy must not
// touch.
func (p Publisher) Publish(ctx context.Context, publication publish.Publication) (publish.Result, error) {
	if len(publication.Names) == 0 {
		// A publication with nowhere to go is a caller defect rather than an
		// outcome: reporting it as foreign would name a file that does not exist.
		return publish.Result{}, errors.New("vault: publication has no candidate names")
	}
	names, found, err := p.inspectAll(ctx, publication)
	if err != nil {
		return publish.Result{}, err
	}
	if result, ok, err := p.adopt(ctx, publication, names, found); err != nil || ok {
		return result, err
	}
	return p.create(ctx, publication, found[:len(publication.Names)])
}

// inspectAll inspects every candidate name, then the claimed siblings beside
// the first, returning the names inspected in the order found holds them.
func (p Publisher) inspectAll(ctx context.Context, publication publish.Publication) ([]string, []inspection, error) {
	found := make([]inspection, len(publication.Names))
	for i, key := range publication.Names {
		seen, err := p.inspect(ctx, key, publication)
		if err != nil {
			return nil, nil, err
		}
		found[i] = seen
	}
	return p.claimedSiblings(ctx, publication, found)
}

// adopt brings up to date the first note cappy already wrote for this thing,
// and reports whether there was one.
//
// A note cappy already wrote for this thing wins over a free name, wherever
// it sits. Taking the first free name instead would publish a second note
// beside one of cappy's own whenever the candidate order shifted — which is
// exactly what a meeting gaining a part does.
//
// Every later note carrying the identity is superseded: two can exist when a
// meeting absorbs another whose note was already published. One that is
// cappy's render and nothing else is a projection and is removed (operator
// decision of 2027-01-02, reversing "left alone"); one anybody wrote into is
// reported beside it and kept.
func (p Publisher) adopt(ctx context.Context, publication publish.Publication, names []string, found []inspection) (publish.Result, bool, error) {
	i := slices.IndexFunc(found, inspection.ours)
	if i < 0 {
		return publish.Result{}, false, nil
	}
	seen := found[i]
	result := p.result(seen.outcome, names[i])
	if seen.outcome == publish.OutcomeUpdated || seen.outcome == publish.OutcomeResealed {
		var err error
		if result, err = p.update(ctx, publication, seen, names[i]); err != nil {
			return publish.Result{}, false, err
		}
	}
	for j := i + 1; j < len(found); j++ {
		if !found[j].ours() {
			continue
		}
		removed, err := p.removeUntouched(ctx, publication, found[j], names[j])
		if err != nil {
			return publish.Result{}, false, err
		}
		if !removed {
			result.Duplicates = append(result.Duplicates, p.result(publish.OutcomeDuplicate, names[j]))
		}
	}
	return result, true, nil
}

// removeUntouched removes a superseded note that okf.Reopen reads as cappy's
// render alone: its territory sealed, no key and no line outside it. A store
// that cannot remove keeps the note, reported.
func (p Publisher) removeUntouched(ctx context.Context, publication publish.Publication, seen inspection, key string) (bool, error) {
	remover, ok := p.objects.(objectstore.Remover)
	if !ok {
		return false, nil
	}
	if _, ok := okf.Reopen(seen.note, publish.Territory(publication.Note.Vocabulary), publish.IntegrityKey); !ok {
		return false, nil
	}
	if err := remover.Remove(ctx, key); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
		return false, fmt.Errorf("vault: remove superseded %s: %w", p.objects.Location(key), err)
	}
	return true, nil
}

// create writes the note at the first free candidate name, found holding one
// inspection per candidate, or reports the first as foreign when none is free.
//
// Two things can share a name. The first keeps the plain one and the second
// takes a suffixed one, so a name is claimed by exactly one thing and neither
// is silently dropped.
func (p Publisher) create(ctx context.Context, publication publish.Publication, found []inspection) (publish.Result, error) {
	note := publish.Render(publication.Note)
	for i, seen := range found {
		if seen.outcome != publish.OutcomePublished {
			continue
		}
		key := publication.Names[i]
		if err := p.objects.Create(ctx, key, strings.NewReader(note)); err != nil {
			if errors.Is(err, objectstore.ErrExists) {
				// Something claimed the name between the inspection and now.
				// Reporting it beats clobbering whatever arrived.
				return p.result(publish.OutcomeForeign, key), nil
			}
			return publish.Result{}, fmt.Errorf("vault: publish %s: %w", p.objects.Location(key), err)
		}
		return p.result(publish.OutcomePublished, key), nil
	}
	return p.result(publish.OutcomeForeign, publication.Names[0]), nil
}

// claimedSiblings adds the notes beside the first candidate name that the
// publication claims, after the candidates themselves. A note written from
// another assembly carries a suffix from that assembly's identity, which this
// publication cannot spell, so the name only says where to look: a sibling is
// kept only when its claim key names a claimed value, and one it does not is
// dropped rather than reported, because it was never a name this note could
// take.
func (p Publisher) claimedSiblings(ctx context.Context, publication publish.Publication, found []inspection) ([]string, []inspection, error) {
	names := publication.Names
	if len(publication.Claims) == 0 {
		return names, found, nil
	}
	stem := strings.TrimSuffix(names[0], ".md") + " "
	siblings, err := p.objects.List(ctx, stem)
	if err != nil {
		return nil, nil, fmt.Errorf("vault: list %s: %w", p.objects.Location(stem), err)
	}
	names = slices.Clone(names)
	for _, key := range siblings {
		if !strings.HasSuffix(key, ".md") || slices.Contains(publication.Names, key) {
			continue
		}
		seen, err := p.inspect(ctx, key, publication)
		if err != nil {
			return nil, nil, err
		}
		if seen.ours() {
			names = append(names, key)
			found = append(found, seen)
		}
	}
	return names, found, nil
}

// update rewrites cappy's territory in a note that is still exactly as cappy
// left it, or reseals one whose territory already is that render — for which
// Update's output differs from the note on disk in the seal alone.
func (p Publisher) update(ctx context.Context, publication publish.Publication, seen inspection, key string) (publish.Result, error) {
	// Update rather than Render: the note on disk may carry frontmatter keys and
	// prose that are not cappy's, and re-rendering from the publication alone
	// would drop them.
	note, err := publish.Update(seen.note, publication.Note)
	if err != nil {
		// A note that passed inspection has a region okf can find, so this is
		// unreachable rather than tolerable. Reporting it as stale would hide a
		// disagreement between the two.
		return publish.Result{}, fmt.Errorf("vault: update %s: %w", p.objects.Location(key), err)
	}
	// At the generation that was inspected, so a note edited between the read
	// and the write is reported rather than overwritten.
	if err := p.objects.Replace(ctx, key, []byte(note), seen.generation); err != nil {
		if errors.Is(err, objectstore.ErrStale) {
			return p.result(publish.OutcomeStale, key), nil
		}
		return publish.Result{}, fmt.Errorf("vault: update %s: %w", p.objects.Location(key), err)
	}
	return p.result(seen.outcome, key), nil
}

func (p Publisher) result(outcome publish.Outcome, key string) publish.Result {
	return publish.Result{Outcome: outcome, Path: p.objects.Location(key)}
}

// inspection is what a candidate name holds, and the generation it held it at —
// which is what makes the later write a compare-and-swap rather than a hope.
type inspection struct {
	outcome publish.Outcome
	// generation is what the object store read, so an update can refuse a note
	// that changed between the read and the write.
	generation objectstore.Generation
	// note is what was read, kept so an update can preserve the parts of it that
	// are not cappy's rather than re-reading and racing itself.
	note string
}

// ours is whether the note carries this publication's identity.
func (seen inspection) ours() bool {
	switch seen.outcome {
	case publish.OutcomeUnchanged, publish.OutcomeStale, publish.OutcomeUpdated, publish.OutcomeResealed:
		return true
	}
	return false
}

// inspect reports what publishing to key would mean, without writing.
func (p Publisher) inspect(ctx context.Context, key string, publication publish.Publication) (inspection, error) {
	object, err := p.objects.Get(ctx, key)
	if err != nil {
		if errors.Is(err, objectstore.ErrNotFound) {
			return inspection{outcome: publish.OutcomePublished}, nil
		}
		return inspection{}, fmt.Errorf("vault: read %s: %w", p.objects.Location(key), err)
	}

	existing := string(object.Data)
	seen := inspection{generation: object.Generation, note: existing}

	switch {
	case !slices.Contains(publication.Identities, okf.Value(existing, publication.IdentityKey)) &&
		!claimed(existing, publication):
		// A different thing, or a file cappy did not write at all.
		seen.outcome = publish.OutcomeForeign
	case !publish.Intact(existing, publication.Note.Vocabulary):
		// Somebody edited cappy's own region. Whether or not the document behind
		// it changed, rewriting it would lose their words. A note written before
		// either seal existed also lands here, which is the safe way round.
		//
		// Unless the edit made the territory exactly what cappy renders now — the
		// operator stripping by hand what the renderer later stopped writing
		// (operator decision of 2026-09-25). A broken seal only says somebody's
		// text *may* be inside; text equal to cappy's own render is not
		// somebody's, so resealing overwrites nothing. Any difference at all
		// stays stale, since that difference is exactly what could be theirs.
		seen.outcome = publish.OutcomeStale
		if resealable(existing, publication.Note) {
			seen.outcome = publish.OutcomeResealed
		}
	default:
		// Cappy's region is still exactly the bytes cappy published — true of a
		// note the operator has written *around*, since okf seals the territory
		// and not the whole file. Unchanged means the territory Update would
		// write is the one already there, compared by seal: that notices any
		// renderer change, where comparing the document's hash only noticed the
		// document, and needs no template version to remember to bump.
		rendered, err := publish.Update(existing, publication.Note)
		if err != nil {
			return inspection{}, fmt.Errorf("vault: render %s: %w", p.objects.Location(key), err)
		}
		if okf.Value(rendered, publish.IntegrityKey) == okf.Value(existing, publish.IntegrityKey) {
			seen.outcome = publish.OutcomeUnchanged
		} else {
			seen.outcome = publish.OutcomeUpdated
		}
	}
	return seen, nil
}

// claimed is whether the publication asserts the note is its own by the value
// of its claim key. An empty value is never claimed, or a note missing the key
// would belong to every publication listing nothing there.
func claimed(existing string, publication publish.Publication) bool {
	if publication.ClaimKey == "" {
		return false
	}
	value := okf.Value(existing, publication.ClaimKey)
	return value != "" && slices.Contains(publication.Claims, value)
}

// resealable is whether rendering note into existing would change its seal and
// no other byte. A note with no seal, or one okf cannot update, is not.
func resealable(existing string, note publish.Note) bool {
	rendered, err := publish.Update(existing, note)
	sealed := okf.Value(existing, publish.IntegrityKey)
	if err != nil || sealed == "" {
		return false
	}
	line := func(value string) string { return "\n" + publish.IntegrityKey + ": \"" + value + "\"\n" }
	was := line(sealed)
	return strings.Count(existing, was) == 1 &&
		strings.Replace(existing, was, line(okf.Value(rendered, publish.IntegrityKey)), 1) == rendered
}
