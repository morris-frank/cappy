package app

import (
	"context"
	"fmt"

	"github.com/morris-frank/cappy/internal/meeting/contract"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// Republisher renders the meetings already in custody into the operator's
// vault, fetching nothing and storing nothing.
//
// It exists so that capture and publication can run in different places. A
// hosted sweep owns custody — it holds the intake bytes, the recordings and the
// documents — and a workstation owns the vault, because that is where the vault
// is. Without this the workstation would have to sweep too, and two sweeps of
// one source is not two copies of the same thing: each assembles its own
// document from whatever it happened to capture, so the note in the vault would
// cite a document the archive does not hold. One custody, one document, two
// places that read it.
type Republisher struct {
	projector *Projector
	notes     NotePublisher
	elsewhere []DocumentReader
}

// NewRepublisher returns a Republisher over stored documents.
//
// elsewhere is other custody a note in the vault may name a document from —
// the workstation's own, when documents is the hosted bucket. It is read only
// to decide which notes a meeting may claim (domain.Kin) and never published
// from: a document is content-addressed, so the one a note names is the same
// bytes wherever it is found, and custody the bucket does not hold still says
// which captures the note was rendered from.
func NewRepublisher(documents DocumentReader, overrides OverrideStore, notes NotePublisher, elsewhere ...DocumentReader) *Republisher {
	return &Republisher{projector: NewProjector(documents, overrides), notes: notes, elsewhere: elsewhere}
}

// RepublishSummary is what one pass did.
type RepublishSummary struct {
	// Documents is how many objects the store held, which is not how many
	// meetings there are: a meeting that has been reassembled leaves its earlier
	// documents behind, and those are superseded rather than deleted.
	Documents int
	// Assembled is one entry per current meeting, in index order, whatever
	// publishing it did.
	Assembled []Assembled
	// Unreadable names documents that read but did not decode. One is the
	// document's own problem and does not stop the pass; a store that cannot be
	// read at all does.
	Unreadable []UnreadableDocument
}

// Published is the notes this pass wrote, and Outcomes counts every meeting by
// what publishing it did. Both delegate to Summary, which already aggregates
// exactly these rows for the refresh: two implementations of "which outcomes
// count as a written note" is how the two commands would come to report the
// same vault differently.
func (s RepublishSummary) Published() []string {
	return Summary{Assembled: s.Assembled}.Published()
}

func (s RepublishSummary) Outcomes() map[domain.PublishOutcome]int {
	return Summary{Assembled: s.Assembled}.Outcomes()
}

func (s RepublishSummary) Duplicates() []string {
	return Summary{Assembled: s.Assembled}.Duplicates()
}

// Republish writes a note for every current meeting.
//
// Current, not every document: the store keeps each assembly, so publishing over
// the raw list would write notes from versions a later assembly replaced.
// domain.Index already decides which document supersedes which, and going
// through it means the vault and the index agree on what a meeting is by
// construction rather than by two rules that have to be kept in step.
func (r *Republisher) Republish(ctx context.Context) (RepublishSummary, error) {
	projection, stored, err := r.projector.project(ctx)
	if err != nil {
		return RepublishSummary{}, err
	}
	summary := RepublishSummary{Documents: projection.Documents, Unreadable: projection.Unreadable}

	// Every document a note may name, custody's own included: a superseded
	// document is still what an older note was rendered from.
	named := stored
	for _, reader := range r.elsewhere {
		// A document elsewhere that does not decode costs only the claim it
		// would have made, so it is not this pass's to report.
		other, _, err := readAll(ctx, reader)
		if err != nil {
			return RepublishSummary{}, err
		}
		named = append(named, other...)
	}

	for _, row := range projection.Rows {
		if err := ctx.Err(); err != nil {
			return summary, err
		}

		kin := domain.Kin(row.Meeting, named)
		outcome, path, duplicates, err := r.notes.Publish(ctx, row.Meeting, row.MeetingHash, kin)
		if err != nil {
			return summary, fmt.Errorf("meeting: publish %s: %w", row.MeetingHash, err)
		}
		summary.Assembled = append(summary.Assembled, Assembled{
			Meeting:    row.Meeting,
			Document:   row.MeetingHash,
			Outcome:    outcome,
			Path:       path,
			Duplicates: duplicates,
		})
	}
	return summary, nil
}

// readAll decodes every document a reader holds, naming the ones that read and
// did not decode rather than stopping on them.
func readAll(ctx context.Context, documents DocumentReader) ([]domain.StoredMeeting, []UnreadableDocument, error) {
	hashes, err := documents.List(ctx)
	if err != nil {
		return nil, nil, err
	}

	stored := make([]domain.StoredMeeting, 0, len(hashes))
	var unreadable []UnreadableDocument
	for _, hash := range hashes {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}

		data, err := documents.Read(ctx, hash)
		if err != nil {
			return nil, nil, err
		}
		document, err := contract.Decode(hash, data)
		if err != nil {
			unreadable = append(unreadable, UnreadableDocument{Hash: hash, Reason: err.Error()})
			continue
		}
		stored = append(stored, document)
	}
	return stored, unreadable, nil
}
