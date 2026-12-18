package main

import (
	"context"
	"log/slog"
	"maps"
	"os"
	"slices"
	"sync"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakeapp "github.com/morris-frank/cappy/internal/intake/app"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// The listing's per-arrival writer for the rows no meeting assembly writes:
// every capture's custody row, a conversation's and a library document's
// (S3.5). Each capture point notes what it stored once whatever it derives
// from the bytes (an extraction, a revision) is written too, and the rows
// those captures touch are drawn as gatherCorpusIndex draws them and written
// in one listing transaction, the search outbox's with them (OnDocuments).
// A Slack or HubSpot message rewrites every row of the thread it joins, read
// back by the listing's thread column, never by listing the kind.
//
// Rejected: the sweep's daily full gather, which this replaces. Not covered,
// and left to `corpus projection --replay`: a Slack rename redrawing old
// rows, a Zotero item's metadata changing with no new pass over it, and a
// local file a meeting stops citing.

type arrivalsKey struct{}

// listingArrivals is the capture keys one run stored and removed, written
// once at its end: the sweep's, so a channel's messages are one write and a
// thread is drawn once.
type listingArrivals struct {
	mu   sync.Mutex
	put  []string
	gone map[string]intakedomain.Source
}

// withArrivals is ctx collecting arrivals until write: its own collector,
// or the run's that ctx already carries.
func withArrivals(ctx context.Context) (context.Context, *listingArrivals) {
	if a, ok := ctx.Value(arrivalsKey{}).(*listingArrivals); ok {
		return ctx, a
	}
	a := &listingArrivals{gone: map[string]intakedomain.Source{}}
	return context.WithValue(ctx, arrivalsKey{}, a), a
}

// collectArrivals is ctx collecting for a flow that assembles meetings, so
// the captures it stores are listed in the assembly's own projection
// transaction (drainArrivals), and done, which writes what no assembly took.
// Within a run already collecting it is that run's, and done does nothing.
func collectArrivals(ctx context.Context) (context.Context, func()) {
	if _, ok := ctx.Value(arrivalsKey{}).(*listingArrivals); ok {
		return ctx, func() {}
	}
	ctx, a := withArrivals(ctx)
	return ctx, func() {
		if err := listArrivals(ctx, a); err != nil {
			slog.ErrorContext(ctx, "corpus listing: an arrival is not listed; `cappy-corpus corpus projection --replay` recovers it", "err", err)
		}
	}
}

// drainArrivals is the listing change of what ctx collected so far, for a
// meeting projection write to take in its transaction; citing is the parts
// of the meetings that write holds, which the listing cannot answer yet. A
// change it cannot draw is logged and left collected, never the meeting's
// failure.
func drainArrivals(ctx context.Context, data objectstore.Store, citing []string) pgprojection.DocumentChange {
	a, ok := ctx.Value(arrivalsKey{}).(*listingArrivals)
	if !ok {
		return pgprojection.DocumentChange{}
	}
	a.mu.Lock()
	put, gone := a.put, a.gone
	a.put, a.gone = nil, map[string]intakedomain.Source{}
	a.mu.Unlock()
	if len(put) == 0 && len(gone) == 0 {
		return pgprojection.DocumentChange{}
	}
	listing, err := listingIn(ctx, false)
	var change pgprojection.DocumentChange
	if err == nil && listing != nil {
		change, err = arrivalChange(ctx, data, listing, put, gone, citing)
	}
	if err != nil || listing == nil {
		if err != nil {
			slog.ErrorContext(ctx, "corpus listing: arrivals left for the flow's end", "err", err)
		}
		a.mu.Lock()
		a.put = append(a.put, put...)
		maps.Copy(a.gone, gone)
		a.mu.Unlock()
		return pgprojection.DocumentChange{}
	}
	return change
}

// noteStored notes a capture a Put stored anew; one it already held as it
// was touches no row.
func noteStored(ctx context.Context, stored artifactstore.Result) {
	if stored.Outcome == artifactstore.OutcomeCreated || stored.Outcome == artifactstore.OutcomeCaptureNew {
		noteArrival(ctx, stored.Key)
	}
}

// noteArrival notes keys stored: collected where ctx collects, else written
// now. Custody is written already and is the record, so a write that fails
// here is an ERROR and never fails the arrival; a replay recovers it.
func noteArrival(ctx context.Context, keys ...string) {
	if a, ok := ctx.Value(arrivalsKey{}).(*listingArrivals); ok {
		a.mu.Lock()
		a.put = append(a.put, keys...)
		a.mu.Unlock()
		return
	}
	if err := writeArrivalsNow(ctx, keys, nil); err != nil {
		slog.ErrorContext(ctx, "corpus listing: an arrival is not listed; `cappy-corpus corpus projection --replay` recovers it", "err", err)
	}
}

// noteGone notes a capture removed from custody, and the source it held.
func noteGone(ctx context.Context, key string, source intakedomain.Source) {
	if a, ok := ctx.Value(arrivalsKey{}).(*listingArrivals); ok {
		a.mu.Lock()
		a.gone[key] = source
		a.mu.Unlock()
		return
	}
	if err := writeArrivalsNow(ctx, nil, map[string]intakedomain.Source{key: source}); err != nil {
		slog.ErrorContext(ctx, "corpus listing: a removal is not listed; `cappy-corpus corpus projection --replay` recovers it", "err", err)
	}
}

// write writes what a run collected. Its failure is the run's (exit 1): the
// listing is serve's one copy, and a sweep that left it behind must say so
// to the scheduler, not only to the log.
func (a *listingArrivals) write(ctx context.Context, data objectstore.Store) error {
	a.mu.Lock()
	put, gone := a.put, a.gone
	a.put, a.gone = nil, map[string]intakedomain.Source{}
	a.mu.Unlock()
	return writeArrivals(ctx, data, put, gone)
}

// listArrivals is a.write over this process's data store.
func listArrivals(ctx context.Context, a *listingArrivals) error {
	data, err := dataStore()
	if err != nil {
		return err
	}
	return a.write(ctx, data)
}

// writeArrivalsNow is writeArrivals over this process's data store.
func writeArrivalsNow(ctx context.Context, put []string, gone map[string]intakedomain.Source) error {
	if len(put) == 0 && len(gone) == 0 {
		return nil
	}
	data, err := dataStore()
	if err != nil {
		return err
	}
	return writeArrivals(ctx, data, put, gone)
}

// writeArrivals writes the rows put and gone touch, where a projection is
// configured.
func writeArrivals(ctx context.Context, data objectstore.Store, put []string, gone map[string]intakedomain.Source) error {
	if len(put) == 0 && len(gone) == 0 {
		return nil
	}
	listing, err := listingIn(ctx, false)
	if err != nil || listing == nil {
		return err
	}
	change, err := arrivalChange(ctx, data, listing, put, gone, nil)
	if err != nil {
		return err
	}
	if err := listing.WriteDocuments(ctx, change); err != nil {
		return err
	}
	slog.InfoContext(ctx, "corpus listing: arrivals written", "captures", len(put), "rows", len(change.Put), "removed", len(change.Remove))
	return nil
}

// arrivalChange is the listing rows put and gone touch: each capture's own,
// each conversation's with every row of the threads it joins, and each
// library document's; gone's rows removed. citing is parts a meeting being
// written holds.
func arrivalChange(ctx context.Context, data objectstore.Store, listing *pgprojection.Store, put []string, gone map[string]intakedomain.Source, citing []string) (pgprojection.DocumentChange, error) {
	var change pgprojection.DocumentChange
	for key, source := range gone {
		change.Remove = append(change.Remove, key, source.Locator)
	}
	slices.Sort(put)
	put = slices.Compact(put)
	captures := artifactstore.New(data, blocklistPepper())
	var conversations, library []string
	hashes := map[intakedomain.IntakeID]string{}
	for _, key := range put {
		intake, err := captures.Capture(ctx, key)
		if err != nil {
			return change, err
		}
		row, err := captureListingRow(heldOf(key, intake))
		if err != nil {
			return change, err
		}
		change.Put = append(change.Put, row)
		kind := intake.Source.Kind
		switch {
		case slices.Contains(intakedomain.ConversationKinds(), kind):
			conversations = append(conversations, key)
		case slices.Contains(intakedomain.DocumentKinds(), kind) && !slices.Contains(singleOperatorKinds, kind):
			library = append(library, key)
			if kind == intakedomain.SourceKindLocalFile {
				hashes[intake.ID] = intake.Artifact.ContentHash
			}
		}
	}
	rows, err := arrivedConversations(ctx, data, captures, listing, conversations, nil)
	if err != nil {
		return change, err
	}
	change.Put = append(change.Put, rows...)
	rows, err = arrivedLibrary(ctx, data, captures, listing, library, hashes, citing)
	change.Put = append(change.Put, rows...)
	return change, err
}

// arrivedConversations is the conversation rows keys touch: theirs, and
// every row of each thread they join, drawn from the thread's captures but
// those purged names, whose rows are drawn by no one.
func arrivedConversations(ctx context.Context, data objectstore.Store, captures artifactstore.Store, listing *pgprojection.Store, keys []string, purged map[string]bool) ([]pgprojection.Document, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	projector := intakeapp.NewCorpusProjector(captures)
	arrived, err := projector.ProjectKeys(ctx, keys)
	if err != nil {
		return nil, err
	}
	var threads []string
	for _, row := range arrived.Rows {
		if row.ThreadID != "" {
			threads = append(threads, row.ThreadID)
		}
	}
	if len(threads) > 0 {
		held, err := listing.ThreadCaptures(ctx, threads)
		if err != nil {
			return nil, err
		}
		keep := slices.DeleteFunc(append(slices.Clone(keys), held...), func(key string) bool { return purged[key] })
		if arrived, err = projector.ProjectKeys(ctx, keep); err != nil {
			return nil, err
		}
	} else if len(purged) > 0 {
		return nil, nil
	}
	names, err := readSlackNames(ctx, data)
	if err != nil {
		return nil, err
	}
	out := make([]pgprojection.Document, 0, len(arrived.Rows))
	for _, row := range arrived.Rows {
		doc, err := conversationListingRow(indexConversation(row, names), pgprojection.ClassConversation)
		if err != nil {
			return nil, err
		}
		out = append(out, doc)
	}
	return out, nil
}

// arrivedLibrary is the library rows keys draw, as libraryRows does: a
// local file a meeting cites is the meeting's, by the projection's parts.
func arrivedLibrary(ctx context.Context, data objectstore.Store, captures artifactstore.Store, listing *pgprojection.Store, keys []string, hashes map[intakedomain.IntakeID]string, citing []string) ([]pgprojection.Document, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	cited := func(intakedomain.IntakeID) bool { return false }
	if len(hashes) > 0 {
		held, err := listing.HeldBy(ctx, nil, slices.Collect(maps.Values(hashes)))
		if err != nil {
			return nil, err
		}
		parts := map[string]bool{}
		for _, part := range citing {
			parts[part] = true
		}
		for _, document := range held {
			for _, part := range document.Parts {
				parts[part] = true
			}
		}
		cited = func(id intakedomain.IntakeID) bool { return parts[hashes[id]] }
	}
	projection, err := intakeapp.NewDocumentProjector(captures, extractions{data}, heldSummaries{captures}, cited).ProjectKeys(ctx, keys)
	if err != nil {
		return nil, err
	}
	out := make([]pgprojection.Document, 0, len(projection.Rows))
	for i, card := range libraryCards(ctx, data, projection.Rows, os.Stderr) {
		indexed := indexConversation(projection.Rows[i], intakedomain.SlackNames{})
		indexed.libraryCard = card
		doc, err := conversationListingRow(indexed, pgprojection.ClassLibrary)
		if err != nil {
			return nil, err
		}
		out = append(out, doc)
	}
	return out, nil
}

// purgeListing takes a purge's captures out of the listing in one write:
// each one's custody row and the row its source locator holds, with the
// search outbox's deletions, and every other row of a thread one joined,
// redrawn without it. It runs before custody forgets the bytes, so a
// failure leaves the purge whole for a rerun.
func purgeListing(ctx context.Context, data objectstore.Store, keys []string, intakes []intakedomain.Intake) error {
	listing, err := listingIn(ctx, false)
	if err != nil || listing == nil || len(keys) == 0 {
		return err
	}
	var change pgprojection.DocumentChange
	purged := map[string]bool{}
	var conversations []string
	for i, key := range keys {
		purged[key] = true
		change.Remove = append(change.Remove, key, intakes[i].Source.Locator)
		if slices.Contains(intakedomain.ConversationKinds(), intakes[i].Source.Kind) {
			conversations = append(conversations, key)
		}
	}
	rows, err := arrivedConversations(ctx, data, artifactstore.New(data, blocklistPepper()), listing, conversations, purged)
	if err != nil {
		return err
	}
	change.Put = rows
	return listing.WriteDocuments(ctx, change)
}
