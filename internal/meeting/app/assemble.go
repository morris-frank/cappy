// Package app holds the meeting use cases and the ports they depend on.
//
// The ports are declared here, beside their consumer, and the composition root
// supplies the implementations. That is what lets a future UI or a hosted
// runtime run the same assembly by calling this package, rather than by
// reimplementing the order in which a document is written and a note published.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/contract"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// DocumentStore keeps canonical meeting documents. It reports the document's
// own content hash, which is its identity and its address.
type DocumentStore interface {
	Put(ctx context.Context, document []byte) (hash string, created bool, err error)
}

// NotePublisher writes the human projection into the operator's vault.
type NotePublisher interface {
	// It answers the outcome, the note's path, and every other note carrying the
	// same meeting's identity that publishing kept because somebody wrote into it.
	//
	// kin are the stored documents that are this meeting by shared bytes
	// (domain.Kin); a note rendered from one of them is this meeting's.
	Publish(ctx context.Context, meeting domain.Meeting, documentHash string, kin []string) (outcome domain.PublishOutcome, path string, duplicates []string, err error)
}

// OverrideStore holds the operator's corrections to automatic grouping. It
// returns every record it has, revoked ones included: which of them are in
// force is a rule (domain.InForce) rather than a property of the store, and a
// store that filtered would be a second place that rule lives.
type OverrideStore interface {
	List(ctx context.Context) ([]domain.Override, error)
}

// Custody is the meeting captures cappy already holds, which a pass's own are
// assembled beside (domain.Reach).
type Custody interface {
	// Held is every meeting capture in custody, without its words: reading
	// every transcript on every pass would be the whole archive for the few
	// a pass touches.
	Held(ctx context.Context) ([]domain.Capture, error)
	// Words reads one held transcript's utterances.
	Words(ctx context.Context, capture domain.Capture) ([]domain.Utterance, error)
}

// Assembler turns captures into meetings, documents and notes.
type Assembler struct {
	documents DocumentStore
	notes     NotePublisher
	overrides OverrideStore
	custody   Custody
	zone      *time.Location
	stored    DocumentReader
}

// New returns an Assembler. zone is the operator's zone, in which a calendar
// date is resolved; a nil zone falls back to UTC, which is wrong for a human
// but at least deterministic.
//
// overrides is required rather than optional. A refresh that could not read the
// override store would assemble as though the operator had corrected nothing
// and publish notes saying so, which is the failure the status board's own rule
// names: a source that was not consulted is not a source that found nothing.
// custody is required for the same reason: a pass assembled without it
// publishes whatever part of a meeting it happened to fetch.
func New(documents DocumentStore, notes NotePublisher, overrides OverrideStore, custody Custody, zone *time.Location) *Assembler {
	return &Assembler{documents: documents, notes: notes, overrides: overrides, custody: custody, zone: zone}
}

// Recovering is a, every pass also assembling the held captures no stored
// document holds (domain.Unassembled), those of rows two overlapping
// assemblies left (domain.Overlapping), and those of rows the rules now group
// as one (domain.Regrouped), read from documents.
func (a Assembler) Recovering(documents DocumentReader) *Assembler {
	a.stored = documents
	return &a
}

// Assembled is what became of one meeting: the document that now holds it, and
// what publishing its note did.
//
// The meeting itself is carried rather than an identifier for it, because the
// only thing that identifies a meeting is the document hash below, and a caller
// that wants to say *which* meeting a row is about — a manifest naming the
// upstream record it came from, say — has to recognize it by its captures.
type Assembled struct {
	Meeting domain.Meeting
	// Document is the canonical document's content hash, which is both its
	// identity and its address. Created is false when this run
	// found the same document already there.
	Document string
	Created  bool
	Outcome  domain.PublishOutcome
	// Path is where the note went, empty for an outcome that wrote none.
	Path string
	// Duplicates are the other notes carrying this meeting's identity, reported
	// and left on disk.
	Duplicates []string
}

// Summary is what one assembly did: one row per meeting, in the order they were
// assembled.
//
// Only the rows are stored. Every count a caller wants is an aggregate of them,
// and a stored count is a second place the same fact lives and can disagree.
type Summary struct {
	Assembled []Assembled
}

// Meetings is how many distinct meetings the captures assembled into.
func (s Summary) Meetings() int { return len(s.Assembled) }

// Published is the notes written, in the order they were written — the new ones
// and the ones rewritten from a newer document alike, because both are a path
// the operator wants to open.
func (s Summary) Published() []string {
	var paths []string
	for _, row := range s.Assembled {
		if row.Outcome == domain.OutcomePublished || row.Outcome == domain.OutcomeUpdated {
			paths = append(paths, row.Path)
		}
	}
	return paths
}

// Outcomes counts every meeting by what publishing it did, so a run can report
// the stale and quarantined ones rather than silently skipping them. Each
// duplicate note is counted as its own outcome, so the counts are of notes and
// can exceed the meetings.
func (s Summary) Outcomes() map[domain.PublishOutcome]int {
	counts := map[domain.PublishOutcome]int{}
	for _, row := range s.Assembled {
		counts[row.Outcome]++
		counts[domain.OutcomeDuplicate] += len(row.Duplicates)
	}
	if counts[domain.OutcomeDuplicate] == 0 {
		delete(counts, domain.OutcomeDuplicate)
	}
	return counts
}

// Duplicates is every note left beside the one a meeting was published to.
func (s Summary) Duplicates() []string {
	var paths []string
	for _, row := range s.Assembled {
		paths = append(paths, row.Duplicates...)
	}
	return paths
}

// Assemble groups captures, writes a canonical document per meeting, and
// publishes each meeting's note.
//
// The document is written before the note, always. The note carries the
// document's hash, so publishing first would mean a note pointing at a document
// that does not exist — and the note is the artifact a human finds, which makes
// it the worse of the two to have dangling.
func (a *Assembler) Assemble(ctx context.Context, captures []domain.Capture) (Summary, error) {
	// Read before anything is written. An unreadable override store fails the
	// refresh rather than assembling without it: publishing a note that
	// silently un-does a correction the operator made is worse than not
	// publishing one, because the second is visible.
	overrides, err := a.overrides.List(ctx)
	if err != nil {
		return Summary{}, fmt.Errorf("meeting: read overrides: %w", err)
	}
	captures, err = a.whole(ctx, captures, overrides)
	if err != nil {
		return Summary{}, err
	}
	return a.write(ctx, domain.Assemble(captures, overrides, a.zone))
}

// whole is captures with every capture custody holds for the meetings they
// touch, each held transcript read for its words. Every meeting a pass touches
// is assembled whole, or a pass that fetched less of a meeting than the last
// one republishes the smaller half over it.
func (a *Assembler) whole(ctx context.Context, captures []domain.Capture, overrides []domain.Override) ([]domain.Capture, error) {
	held, err := a.custody.Held(ctx)
	if err != nil {
		return nil, fmt.Errorf("meeting: read custody: %w", err)
	}
	pass := len(captures)
	if a.stored != nil {
		if captures, err = a.recover(ctx, held, captures, overrides); err != nil {
			return nil, err
		}
	}
	captures = domain.Reach(held, captures, overrides, a.zone)
	// Reach only appends, so everything from pass on came from custody.
	if err := a.readWords(ctx, captures[pass:]); err != nil {
		return nil, err
	}
	return captures, nil
}

// recover appends the held captures the stored documents say need assembling
// again: those no document holds, those of overlapping rows, and those of rows
// the rules now group as one.
func (a *Assembler) recover(ctx context.Context, held, captures []domain.Capture, overrides []domain.Override) ([]domain.Capture, error) {
	stored, _, err := readAll(ctx, a.stored)
	if err != nil {
		return nil, fmt.Errorf("meeting: read stored documents: %w", err)
	}
	pass := len(captures)
	// After pass, so their transcripts are read for words like any reached.
	captures = append(captures[:pass:pass], domain.Unassembled(held, captures, stored)...)
	rows := domain.Index(stored, withdrawn(overrides))
	captures = append(captures, domain.Overlapping(held, captures, rows)...)
	return append(captures, domain.Regrouped(held, captures, rows, overrides, a.zone)...), nil
}

// readWords fills in each held transcript's utterances, in place.
func (a *Assembler) readWords(ctx context.Context, held []domain.Capture) error {
	for i := range held {
		if held[i].Kind != domain.KindTranscript {
			continue
		}
		var err error
		if held[i].Utterances, err = a.custody.Words(ctx, held[i]); err != nil {
			return fmt.Errorf("meeting: read held transcript %s: %w", held[i].IntakeID, err)
		}
	}
	return nil
}

// write stores and publishes each meeting in turn, stopping at the first
// failure with the rows written so far.
func (a *Assembler) write(ctx context.Context, meetings []domain.Meeting) (Summary, error) {
	var summary Summary
	for _, meeting := range meetings {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		row, err := a.writeOne(ctx, meeting)
		if err != nil {
			return summary, err
		}
		summary.Assembled = append(summary.Assembled, row)
	}
	return summary, nil
}

// writeOne writes one meeting's canonical document, then publishes its note.
func (a *Assembler) writeOne(ctx context.Context, meeting domain.Meeting) (Assembled, error) {
	document, err := json.MarshalIndent(contract.ToDocument(meeting), "", "  ")
	if err != nil {
		return Assembled{}, fmt.Errorf("meeting: encode document: %w", err)
	}

	hash, created, err := a.documents.Put(ctx, document)
	if err != nil {
		return Assembled{}, err
	}

	outcome, path, duplicates, err := a.notes.Publish(ctx, meeting, hash, nil) // A fresh assembly carries every identity token, so it claims by those.
	if err != nil {
		return Assembled{}, err
	}
	return Assembled{
		Meeting:    meeting,
		Document:   hash,
		Created:    created,
		Outcome:    outcome,
		Path:       path,
		Duplicates: duplicates,
	}, nil
}
