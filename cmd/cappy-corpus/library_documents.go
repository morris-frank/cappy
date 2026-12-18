package main

import (
	"context"
	"encoding/json"
	"errors"

	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	"github.com/morris-frank/cappy/internal/intake/adapter/feed"
	"github.com/morris-frank/cappy/internal/intake/adapter/literature"
	intakeapp "github.com/morris-frank/cappy/internal/intake/app"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// projectDocuments is the library's projection: every document capture in
// custody less a local file or legacy capture one of meetings cites, which
// the meeting already carries, each with the markdown held for it.
func projectDocuments(ctx context.Context, data objectstore.Store, captures intakeapp.CaptureReader, meetings []meetingdomain.IndexRow) (intakeapp.CorpusProjection, error) {
	cited := map[intakedomain.IntakeID]bool{}
	for _, row := range meetings {
		for _, part := range row.Meeting.Parts {
			cited[intakedomain.IntakeID(part.IntakeID)] = true
		}
	}
	return intakeapp.NewDocumentProjector(captures, extractions{data}, heldSummaries{captures},
		func(id intakedomain.IntakeID) bool { return cited[id] }).Project(ctx)
}

// extractions reads the projection extract keeps under a capture's content
// hash, "" where it keeps none: a note RenderNote wrote whole, which serve
// hands over unchanged, and a shape from before notes as its text alone, which
// intake/adapter/note's CaptureNote draws under the capture's own frontmatter
// until `corpus rebuild` rewrites it.
type extractions struct{ data objectstore.Store }

func (e extractions) Projection(ctx context.Context, contentHash string) (string, error) {
	key, err := artifact.ProjectionKey(contentHash)
	if err != nil {
		// No projection can be keyed to it, so none is held.
		return "", nil
	}
	object, err := e.data.Get(ctx, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if projection := string(object.Data); extractapp.Current(projection) {
		return projection, nil
	}
	return extractapp.Text(string(object.Data)), nil
}

// heldSummaries reads a feed entry's or paper's summary from its held bytes,
// as feeds.go and literature.go record it at capture now: a feed entry's
// PlainSummary, a PubMed or bioRxiv record's abstract. Any other capture is
// not read.
type heldSummaries struct{ captures intakeapp.CaptureReader }

func (h heldSummaries) HeldSummary(ctx context.Context, capture intakedomain.StoredCapture) (string, error) {
	kind := capture.Intake.Artifact.Kind
	switch {
	case capture.Intake.Source.Kind == intakedomain.SourceKindFeed && kind == feed.KindEntry:
	case capture.Intake.Source.Kind == intakedomain.SourceKindLiterature && (kind == literature.KindPubMed || kind == literature.KindBioRxiv):
	default:
		return "", nil
	}
	raw, err := h.captures.Read(ctx, capture.Key)
	if err != nil {
		return "", err
	}
	if kind != feed.KindEntry {
		return literature.Abstract(kind, raw)
	}
	var entry feed.Entry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return "", err
	}
	return entry.PlainSummary(), nil
}
