// Package app is a reader's summary: regenerated over what MayRead grants
// them, and shown to them alone while every document it cites still is.
//
// It lives beside search because it reads the same corpus search does, in
// the same Document shape, and decides nothing about access: Documents is the
// one port that knows a reader, and the composition root answers it with the
// attendee rule serve answers every request by.
package app

import (
	"context"
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/search/domain"
)

// Documents answers every document reader may read through MayRead, in the
// corpus's order, and nothing public by configuration alone.
type Documents interface {
	Readable(ctx context.Context, reader string) ([]domain.Document, error)
}

// Model compacts documents into a summary, or declines with a reason, and
// says what its summaries are: which model, under which prompt.
type Model interface {
	Summarise(ctx context.Context, documents string) (text, declined string)
	Provenance() provenance.Block
}

// Store holds one summary per reader. Load answers false where none is held.
type Store interface {
	Load(ctx context.Context, reader string) (Record, bool, error)
	Save(ctx context.Context, record Record) error
}

// Record is a summary as it is kept: the summary, and how it came to be.
// Here and not on domain.Summary because the block is platform's, which a
// domain may not name. Embedded, so a record kept before it arrived reads with
// an empty block and its summary unchanged.
type Record struct {
	domain.Summary
	Provenance provenance.Block `json:"provenance"`
}

// Summaries regenerates and shows readers' summaries.
type Summaries struct {
	docs  Documents
	store Store
	model Model
	now   func() time.Time
}

// NewSummaries builds the use case. A nil model only shows.
func NewSummaries(docs Documents, store Store, model Model) *Summaries {
	return &Summaries{docs: docs, store: store, model: model, now: time.Now}
}

// Outcome is one reader's regeneration: written, unchanged since the last, or
// declined by the model with the last left in place. None of the three is
// nothing readable.
type Outcome struct {
	Written   bool
	Unchanged bool
	Declined  string
}

// Regenerate asks the model for reader's summary when what they may read has
// changed since the last one, and stores it as inferred. A declined answer
// writes nothing, so the last summary stays; only the store failing is an
// error.
func (s *Summaries) Regenerate(ctx context.Context, reader string) (Outcome, error) {
	docs, err := s.docs.Readable(ctx, reader)
	if err != nil {
		return Outcome{}, fmt.Errorf("summary: read %s's documents: %w", reader, err)
	}
	inputs, message := domain.Compact(docs)
	if len(inputs) == 0 {
		return Outcome{}, nil
	}
	last, held, err := s.store.Load(ctx, reader)
	if err != nil {
		return Outcome{}, fmt.Errorf("summary: load %s's: %w", reader, err)
	}
	if held && domain.SameInputs(last.Inputs, inputs) {
		return Outcome{Unchanged: true}, nil
	}
	text, declined := s.model.Summarise(ctx, message)
	if declined != "" {
		return Outcome{Declined: declined}, nil
	}
	made := s.model.Provenance().Stamped()
	for _, input := range inputs {
		made.Inputs = append(made.Inputs, input.Hash)
	}
	summary := domain.Summary{Reader: reader, Inferred: true, GeneratedAt: s.now().UTC(), Inputs: inputs, Text: text}
	if err := s.store.Save(ctx, Record{Summary: summary, Provenance: made}); err != nil {
		return Outcome{}, fmt.Errorf("summary: save %s's: %w", reader, err)
	}
	return Outcome{Written: true}, nil
}

// Show answers reader's summary, and false unless domain.Summary.VisibleTo
// holds against what they may read at this moment.
func (s *Summaries) Show(ctx context.Context, reader string) (domain.Summary, bool, error) {
	record, held, err := s.store.Load(ctx, reader)
	if err != nil || !held {
		return domain.Summary{}, false, err
	}
	summary := record.Summary
	docs, err := s.docs.Readable(ctx, reader)
	if err != nil {
		return domain.Summary{}, false, err
	}
	if !summary.VisibleTo(reader, docs) {
		return domain.Summary{}, false, nil
	}
	return summary, true, nil
}
