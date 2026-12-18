package app

import (
	"context"
	"sync"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

// CaptureReader lists what one source kind's captures are stored under, reads
// back the record beside each, and reads the bytes themselves.
//
// Two methods rather than one that answers with the whole corpus, because the
// two failures are not the same failure: a store that cannot be listed is the
// store failing, and one sidecar that will not decode is that capture's own
// problem and must not cost a reader the rest of them.
//
// Implemented by internal/intake/adapter/artifactstore, which owns the sidecar
// format and is already the one place a sidecar is decoded. Declaring the port
// in terms of domain.Intake rather than bytes is what keeps it that one place.
type CaptureReader interface {
	List(ctx context.Context, kind domain.SourceKind) ([]string, error)
	Capture(ctx context.Context, key string) (domain.Intake, error)
	Read(ctx context.Context, key string) ([]byte, error)
}

// UnreadableCapture is one stored capture that produced no row, and why.
type UnreadableCapture struct {
	Key    string
	Reason string
}

// CorpusProjection is one pass over the stored captures: the rows they project
// into, and the ones this build could not read.
type CorpusProjection struct {
	// Captures is how many the store held, which is the row count unless
	// something failed to decode or a locator was captured more than once.
	Captures int
	// Rows is one per source locator, its newest capture, in domain.Corpus's
	// order.
	Rows []domain.CaptureRow
	// Unreadable are the captures that produced no row.
	Unreadable []UnreadableCapture
}

// CorpusProjector turns the stored conversation captures into browsable rows.
//
// It exists as its own type, in intake, rather than as a second reader of
// meeting/app's Projector, because the two project different things: that one
// reads assembled meeting documents and this one reads artifacts and the
// sidecars beside them. A message is never assembled into a meeting, so there
// is no document for it to have — asking the meeting projector for one would
// mean either inventing a document or answering nothing.
type CorpusProjector struct{ captures CaptureReader }

func NewCorpusProjector(captures CaptureReader) *CorpusProjector {
	return &CorpusProjector{captures: captures}
}

// Project reads every stored conversation capture and returns the rows in one
// pass.
//
// The kinds are domain.ConversationKinds and not a parameter: which captures
// are a conversation is the corpus's own rule, and a caller that could pass
// its own list would be a second place that rule is stated.
func (p *CorpusProjector) Project(ctx context.Context) (CorpusProjection, error) {
	projection, stored, err := ReadCaptures(ctx, p.captures, domain.ConversationKinds())
	if err != nil {
		return CorpusProjection{}, err
	}
	return p.project(ctx, projection, stored)
}

// ProjectKeys is Project over the captures keys name alone: an arrival's,
// with every capture of the threads it joins, which project as Project
// would draw them, since a thread is only ever what its reader holds.
func (p *CorpusProjector) ProjectKeys(ctx context.Context, keys []string) (CorpusProjection, error) {
	projection, stored, err := readKeys(ctx, p.captures, keys)
	if err != nil {
		return CorpusProjection{}, err
	}
	return p.project(ctx, projection, stored)
}

func (p *CorpusProjector) project(ctx context.Context, projection CorpusProjection, stored []domain.StoredCapture) (CorpusProjection, error) {
	// Collapsed before threading, so the thread pane holds a revised message
	// once too; custody keeps every capture.
	projection.Rows = domain.Corpus(domain.Newest(stored))
	if err := p.thread(ctx, projection.Rows); err != nil {
		return CorpusProjection{}, err
	}
	for i := range projection.Rows {
		projection.Rows[i].People = people(projection.Rows[i])
	}
	return projection, nil
}

// ReadCaptures lists and decodes every capture of kinds, reporting the ones
// that would not decode rather than failing the pass. Read in parallel into
// slots, so the order is the listing's either way.
func ReadCaptures(ctx context.Context, captures CaptureReader, kinds []domain.SourceKind) (CorpusProjection, []domain.StoredCapture, error) {
	var projection CorpusProjection
	stored := make([]domain.StoredCapture, 0)
	for _, kind := range kinds {
		keys, err := captures.List(ctx, kind)
		if err != nil {
			return CorpusProjection{}, nil, err
		}
		projection.Captures += len(keys)

		intakes := make([]domain.Intake, len(keys))
		failed := make([]error, len(keys))
		concurrently(len(keys), func(i int) {
			intakes[i], failed[i] = captures.Capture(ctx, keys[i])
		})
		if err := ctx.Err(); err != nil {
			return CorpusProjection{}, nil, err
		}
		for i, key := range keys {
			if failed[i] != nil {
				projection.Unreadable = append(projection.Unreadable, UnreadableCapture{
					Key:    key,
					Reason: failed[i].Error(),
				})
				continue
			}
			stored = append(stored, domain.StoredCapture{Key: key, Intake: intakes[i]})
		}
	}
	return projection, stored, nil
}

// readKeys is ReadCaptures over keys rather than a kind's listing.
func readKeys(ctx context.Context, captures CaptureReader, keys []string) (CorpusProjection, []domain.StoredCapture, error) {
	projection := CorpusProjection{Captures: len(keys)}
	intakes := make([]domain.Intake, len(keys))
	failed := make([]error, len(keys))
	concurrently(len(keys), func(i int) {
		intakes[i], failed[i] = captures.Capture(ctx, keys[i])
	})
	if err := ctx.Err(); err != nil {
		return CorpusProjection{}, nil, err
	}
	stored := make([]domain.StoredCapture, 0, len(keys))
	for i, key := range keys {
		if failed[i] != nil {
			projection.Unreadable = append(projection.Unreadable, UnreadableCapture{Key: key, Reason: failed[i].Error()})
			continue
		}
		stored = append(stored, domain.StoredCapture{Key: key, Intake: intakes[i]})
	}
	return projection, stored, nil
}

// Projections reads the markdown cappy derived from a capture's bytes, keyed
// by their content hash: "" where it holds none. Implemented at the
// composition root, since the key is the extract context's.
type Projections interface {
	Projection(ctx context.Context, contentHash string) (string, error)
}

// HeldSummaries reads the summary a source wrote from a capture's own bytes,
// "" where its kind carries none: a feed entry or paper captured before its
// summary was copied into Association.Summary still holds it there. Read at
// projection, never written back: what is derived from a capture is a
// projection of it, not a correction to it. Implemented at the composition root, since the
// formats are the feed and literature adapters'.
type HeldSummaries interface {
	HeldSummary(ctx context.Context, capture domain.StoredCapture) (string, error)
}

// DocumentProjector turns the stored document captures into browsable rows:
// domain.DocumentKinds, less each local file a meeting
// cites, which the meeting carries instead. cited is the meeting
// context's answer, handed in for the reason the kinds are not a parameter.
type DocumentProjector struct {
	captures    CaptureReader
	projections Projections
	summaries   HeldSummaries
	cited       func(domain.IntakeID) bool
}

func NewDocumentProjector(captures CaptureReader, projections Projections, summaries HeldSummaries, cited func(domain.IntakeID) bool) *DocumentProjector {
	return &DocumentProjector{captures: captures, projections: projections, summaries: summaries, cited: cited}
}

// Project reads every stored document capture and the projection held for
// each, newest custody first, and the summary its bytes hold where the
// sidecar records none; a recorded one wins. A projection or summary that
// will not read leaves its row on the sidecar, saying why.
func (p *DocumentProjector) Project(ctx context.Context) (CorpusProjection, error) {
	projection, stored, err := ReadCaptures(ctx, p.captures, domain.DocumentKinds())
	if err != nil {
		return CorpusProjection{}, err
	}
	return p.project(ctx, projection, stored)
}

// ProjectKeys is Project over the captures keys name alone, an arrival's:
// each a locator's newest capture, as an arrival is.
func (p *DocumentProjector) ProjectKeys(ctx context.Context, keys []string) (CorpusProjection, error) {
	projection, stored, err := readKeys(ctx, p.captures, keys)
	if err != nil {
		return CorpusProjection{}, err
	}
	return p.project(ctx, projection, stored)
}

func (p *DocumentProjector) project(ctx context.Context, projection CorpusProjection, stored []domain.StoredCapture) (CorpusProjection, error) {
	documents := stored[:0]
	for _, capture := range stored {
		switch capture.Intake.Source.Kind {
		case domain.SourceKindLocalFile:
			if p.cited(capture.Intake.ID) {
				continue
			}
		}
		documents = append(documents, capture)
	}
	projection.Rows = domain.Documents(domain.Newest(documents))
	rows := projection.Rows
	concurrently(len(rows), func(i int) {
		markdown, err := p.projections.Projection(ctx, rows[i].Intake.Artifact.ContentHash)
		if err != nil {
			rows[i].Unread = "its projection would not read: " + err.Error()
			return
		}
		rows[i].Projection = markdown
		if rows[i].Intake.Association.Summary != "" {
			return
		}
		summary, err := p.summaries.HeldSummary(ctx, domain.StoredCapture{Key: rows[i].Key, Intake: rows[i].Intake})
		if err != nil {
			rows[i].Unread = "its summary would not read: " + err.Error()
			return
		}
		rows[i].Intake.Association.Summary = summary
	})
	if err := ctx.Err(); err != nil {
		return CorpusProjection{}, err
	}
	return projection, nil
}

// thread reads each message's words and hands every row the thread it is in.
//
// Here, before a renderer is handed anything, because the bytes are in
// custody and reading them is a port: the browser stays a function of a slice.
// Every message is read up front rather than as the cursor reaches it, since a
// thread is only known once each capture's bytes have said which one it is in.
//
// A capture whose bytes will not read keeps its row and says why — unlike an
// undecodable record, which leaves nothing to draw a row from.
func (p *CorpusProjector) thread(ctx context.Context, rows []domain.CaptureRow) error {
	said := make([]domain.Said, len(rows))
	concurrently(len(rows), func(i int) {
		if !rows[i].Intake.IsMessage() {
			// Not read at all: bytes nothing here can put words to are bytes
			// this pass has no reason to open.
			return
		}
		raw, err := p.captures.Read(ctx, rows[i].Key)
		if err != nil {
			rows[i].Unread = err.Error()
			return
		}
		message, thread, err := domain.Words(rows[i].Key, rows[i].Intake, raw)
		if err != nil {
			rows[i].Unread = err.Error()
			return
		}
		said[i] = domain.Said{Message: message, Thread: thread}
	})
	if err := ctx.Err(); err != nil {
		return err
	}
	domain.Threaded(rows, said)
	return nil
}

// people is who one row is between, for the list's second line: the sender
// and then whom it went to, and for Slack everybody cappy holds a message from
// in the thread and the channel it was said in.
//
// Resolved after thread, because a Slack thread's other voices are only known
// once every message's bytes have said which thread it is in. Only what a
// source stated: the channel is its id, a name being drawn beside it from
// Slack's directory only when rendered, and a capture that named nobody is empty rather than falling back to a
// title or locator the row would then wear as though it were a name.
func people(row domain.CaptureRow) domain.People {
	var between domain.People
	seen := map[string]bool{}
	add := func(list *[]domain.Party, party domain.Party) {
		if name := party.Captured(); name != "" && !seen[name] {
			seen[name] = true
			*list = append(*list, party)
		}
	}
	for _, participant := range row.Intake.Association.Participants {
		party := domain.Party{Name: participant.DisplayName, Handle: participant.Handle}
		if participant.Role == "recipient" {
			add(&between.To, party)
		} else {
			add(&between.From, party)
		}
	}
	for _, message := range row.Thread {
		add(&between.From, domain.Party{Name: message.Author, Handle: message.Handle})
	}
	if channel := row.Intake.Association.SeriesKey; row.Intake.Source.Kind == domain.SourceKindSlack && channel != "" {
		between.In = channel
	}
	return between
}

// readers is how many captures a pass reads at once. Every request projects
// the whole corpus, and read one at a time tens of thousands of objects in a
// bucket outlived Cloud Run's request timeout (2026-10-01).
const readers = 32

// concurrently calls fn for every index below n, readers at a time, and
// returns once all have.
func concurrently(n int, fn func(i int)) {
	slots := make(chan struct{}, readers)
	var wg sync.WaitGroup
	for i := range n {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			fn(i)
		}()
	}
	wg.Wait()
}
