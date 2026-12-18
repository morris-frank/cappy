package main

import (
	"context"
	"slices"
	"strings"
	"time"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/surface/corpus/adapter/sharestore"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// sharedSessions is every agent session its owner shared with the team, for
// a context whose reader is on the team ([[roster]]), and none otherwise: a
// shared reader, an unknown reader or an address off the roster reads no
// share. Held per index like a reader's hides.
func (p teamCorpus) sharedSessions(ctx context.Context) (map[string]bool, error) {
	reader, known := corpusapp.ReaderFrom(ctx)
	if !known || p.shares == nil || p.sharedReader(reader) || !slices.Contains(p.team, readerKey(reader)) {
		return nil, nil
	}
	index := p.cachedIndex(ctx)
	var shared map[string]bool
	var found bool
	p.cache.held(index, func() { shared, found = p.cache.shares, p.cache.shares != nil })
	if found {
		return shared, nil
	}
	shared, err := p.shares.Shared(ctx)
	if err == nil {
		p.cache.held(index, func() { p.cache.shares = shared })
	}
	return shared, err
}

// readsShared is the team share: an agent session in shared, whose
// locator is locator.
func readsShared(shared map[string]bool, kind intakedomain.SourceKind, locator string) bool {
	return kind == intakedomain.SourceKindSessions && shared[locator]
}

// Sharing is whether the context's reader owns the session at locator, its
// one participant by the attendee rule, and whether it is shared now.
func (p teamCorpus) Sharing(ctx context.Context, locator string) (owned, shared bool, err error) {
	reader, known := corpusapp.ReaderFrom(ctx)
	if !known || p.shares == nil || p.sharedReader(reader) {
		return false, false, nil
	}
	if owned, err = p.ownsSession(ctx, reader, locator); err != nil || !owned {
		return false, false, err
	}
	all, err := p.shares.Shared(ctx)
	return true, all[locator], err
}

// Share records the context's reader sharing, or unsharing, a session they
// own: anything else is false, as reading it would be 404.
func (p teamCorpus) Share(ctx context.Context, locator string, shared bool) (bool, error) {
	reader, known := corpusapp.ReaderFrom(ctx)
	if !known || p.shares == nil || p.sharedReader(reader) || locator == "" {
		return false, nil
	}
	if owned, err := p.ownsSession(ctx, reader, locator); err != nil || !owned {
		return false, err
	}
	if err := p.shares.Put(ctx, sharestore.Share{By: reader, Locator: locator, Shared: shared, RecordedAt: time.Now()}); err != nil {
		return true, err
	}
	// Every reader's documents change, so nothing held for this index stands.
	p.cache.held(p.cachedIndex(ctx), func() { p.cache.at = nil })
	return true, nil
}

// ownsSession is whether locator is an agent session whose participants
// grant reader, by the index where serve answers from one and the live
// projection otherwise. A corpus admin reads every session but owns none
// of another's.
func (p teamCorpus) ownsSession(ctx context.Context, reader, locator string) (bool, error) {
	indexed, err := p.indexed(ctx)
	if err != nil {
		return false, err
	}
	var capture *intakedomain.Intake
	if indexed != nil {
		for _, c := range indexed.Library {
			if c.Locator == locator && c.Kind == intakedomain.SourceKindSessions {
				capture = &intakedomain.Intake{Association: intakedomain.Association{Participants: c.Participants}}
				break
			}
		}
	} else {
		var projected []projectedDocument
		if p.projected != nil {
			projected, err = p.projected.load(ctx, p.stderr)
		} else {
			projected, err = projectCorpus(ctx, p.stderr, false)
		}
		if err != nil {
			return false, err
		}
		for _, doc := range projected {
			if !doc.meeting && doc.Locator == locator && doc.capture.Source.Kind == intakedomain.SourceKindSessions {
				capture = &doc.capture
				break
			}
		}
	}
	return capture != nil && capture.MayRead(strings.TrimSpace(reader), p.slack), nil
}
