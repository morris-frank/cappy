package main

import (
	"context"
	"time"

	"github.com/morris-frank/cappy/internal/surface/corpus/adapter/hidestore"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// hidden is every locator the context's reader has hidden from themselves,
// none where nobody is known or no hides are kept.
func (p teamCorpus) hidden(ctx context.Context) (map[string]bool, error) {
	reader, known := corpusapp.ReaderFrom(ctx)
	if !known || p.hides == nil {
		return nil, nil
	}
	index := p.cachedIndex(ctx)
	var hidden map[string]bool
	var found bool
	p.cache.held(index, func() { hidden, found = p.cache.hides[readerKey(reader)] })
	if found {
		return hidden, nil
	}
	hidden, err := p.hides.Hidden(ctx, reader)
	if err == nil {
		p.cache.held(index, func() { p.cache.hides[readerKey(reader)] = hidden })
	}
	return hidden, err
}

// unhidden is the hide rule, and documents' last step, so it is what serve
// gives a reader everywhere documents answers: listing, search (Meilisearch's
// hits are recut to documents), fetch, the page, a summary's inputs and any
// delivery built on them. Hidden from its reader alone: another reader the
// attendee rule grants the item still reads it. Custody's listing and a
// meeting document's bytes drop it too (Holdings, Object).
func (p teamCorpus) unhidden(ctx context.Context, docs []corpusapp.Document) ([]corpusapp.Document, error) {
	hidden, err := p.hidden(ctx)
	if err != nil || len(hidden) == 0 {
		return docs, err
	}
	kept := make([]corpusapp.Document, 0, len(docs))
	for _, doc := range docs {
		if !hidden[doc.Locator] {
			kept = append(kept, doc)
		}
	}
	return kept, nil
}

// Hide records the context's reader hiding locator, where they may read it
// now: an item Fetch does not answer them is false, as reading it is 404.
func (p teamCorpus) Hide(ctx context.Context, locator string) (bool, error) {
	reader, known := corpusapp.ReaderFrom(ctx)
	if !known || p.hides == nil || locator == "" {
		return false, nil
	}
	if _, found, err := p.Fetch(ctx, locator); err != nil || !found {
		return false, err
	}
	if err := p.hides.Put(ctx, hidestore.Hide{Reader: reader, Locator: locator, RecordedAt: time.Now()}); err != nil {
		return true, err
	}
	p.cache.held(p.cachedIndex(ctx), func() { delete(p.cache.hides, readerKey(reader)) })
	return true, nil
}
