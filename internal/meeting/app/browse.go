package app

import (
	"context"
	"fmt"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// Projection is one pass over the stored documents: the rows they project
// into, and the ones that produced no row because this build could not read
// them.
type Projection struct {
	// Documents is how many objects the store held, which is not the row
	// count: a meeting assembled twice is two documents and one meeting.
	Documents int
	// Rows is one per meeting, in domain.Index's order.
	Rows []domain.IndexRow
	// Unreadable are the documents that produced no row.
	Unreadable []UnreadableDocument
	// Excluded is, under IncludingExcluded, each excluded row's reason by
	// meeting hash; those rows are in Rows. Nil otherwise.
	Excluded map[string]string
}

// Projector turns the stored documents into index rows.
//
// It is the read-decode-domain.Index walk over the document store under the
// held overrides: publish renders what it returns, browse and serve show it, so an excluded capture's meetings and a withdrawn
// record's reshaping leave every reader at once.
type Projector struct {
	documents DocumentReader
	overrides OverrideStore
	// excluded keeps excluded meetings in Rows, each named in Excluded.
	excluded bool
}

func NewProjector(documents DocumentReader, overrides OverrideStore) *Projector {
	return &Projector{documents: documents, overrides: overrides}
}

// IncludingExcluded is p with the meetings an exclude in force hides kept in
// its rows and named in Projection.Excluded, for an operator looking at what
// is hidden; publish never asks for it.
func (p Projector) IncludingExcluded() *Projector {
	p.excluded = true
	return &p
}

// Project reads every stored document and returns the rows in one pass.
//
// Whole rather than incremental: the projection carries no state of its own, so there is nothing to merge, and a partial one would
// be missing exactly the meetings nothing has touched lately — which are the
// ones somebody browsing is most likely to be looking for.
func (p *Projector) Project(ctx context.Context) (Projection, error) {
	projection, _, err := p.project(ctx)
	return projection, err
}

// project is Project and every document that decoded, excluded ones included,
// which publish reads to decide what a note may claim. An override store that
// cannot be read stops the pass: a projection built anyway could show an
// assembly the operator took back.
func (p *Projector) project(ctx context.Context) (Projection, []domain.StoredMeeting, error) {
	held, err := p.overrides.List(ctx)
	if err != nil {
		return Projection{}, nil, fmt.Errorf("meeting: read overrides: %w", err)
	}
	stored, unreadable, err := readAll(ctx, p.documents)
	if err != nil {
		return Projection{}, nil, err
	}
	projection := Projection{Documents: len(stored) + len(unreadable), Unreadable: unreadable}
	if !p.excluded {
		projection.Rows = domain.Index(domain.Excluding(stored, held), withdrawn(held))
		return projection, stored, nil
	}
	projection.Rows = domain.Index(stored, withdrawn(held))
	projection.Excluded = make(map[string]string)
	for _, row := range projection.Rows {
		if reason := domain.ExcludedBecause(row.Meeting, held); reason != "" {
			projection.Excluded[row.MeetingHash] = reason
		}
	}
	return projection, stored, nil
}
