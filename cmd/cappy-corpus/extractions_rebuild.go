package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"

	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/literature"
	"github.com/morris-frank/cappy/internal/intake/adapter/zotero"
	intakeapp "github.com/morris-frank/cappy/internal/intake/app"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// extractionKinds are the sources whose captures extract projects: a link's
// page or document (a feed's articles are links), a paper's full text, a local
// file a workstation once converted, and a Zotero item, whose note is restated
// under its item's latest metadata.
var extractionKinds = []intakedomain.SourceKind{
	intakedomain.SourceKindLink,
	intakedomain.SourceKindLiterature,
	intakedomain.SourceKindLocalFile,
	intakedomain.SourceKindZotero,
}

// extractionsOutcome is what one regeneration of the projections did: how many
// it rewrote as notes, how many Zotero notes it restated under their item's
// metadata, and each it could not, named.
type extractionsOutcome struct {
	Rewritten int              `json:"rewritten"`
	Restated  int              `json:"restated"`
	Left      []leftProjection `json:"left,omitempty"`
}

type leftProjection struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

// regenerateExtractions rewrites every page and full-text projection under
// extractions/ still in a shape from before notes, converting it again
// in-process from what custody holds, restates a Zotero note whose item's
// metadata says more than it does, touches no other note and writes none that
// is absent. Any other projection from before notes is reported, not rewritten.
// Every write replaces a regenerable projection, never custody.
// progress is told done of total captures considered, each time one is.
func regenerateExtractions(ctx context.Context, data objectstore.Store, progress func(done, total int)) (extractionsOutcome, error) {
	store := artifactstore.New(data, blocklistPepper())
	_, captures, err := intakeapp.ReadCaptures(ctx, store, extractionKinds)
	if err != nil {
		return extractionsOutcome{}, err
	}
	var outcome extractionsOutcome
	seen := map[string]bool{}
	progress(0, len(captures))
	for i, capture := range captures {
		progress(i, len(captures))
		hash := capture.Intake.Artifact.ContentHash
		key, err := artifact.ProjectionKey(hash)
		if err != nil || seen[hash] {
			continue
		}
		held, err := data.Get(ctx, key)
		if errors.Is(err, objectstore.ErrNotFound) {
			continue
		}
		if err != nil {
			return outcome, err
		}
		seen[hash] = true
		if extractapp.Current(string(held.Data)) {
			if capture.Intake.Source.Kind != intakedomain.SourceKindZotero {
				continue
			}
			restated, err := restateHeldZotero(ctx, data, capture.Intake, string(held.Data))
			if err != nil {
				outcome.Left = append(outcome.Left, leftProjection{Key: key, Reason: err.Error()})
			}
			if restated {
				outcome.Restated++
			}
			continue
		}
		if err := regenerate(ctx, data, store, capture); err != nil {
			outcome.Left = append(outcome.Left, leftProjection{Key: key, Reason: err.Error()})
			continue
		}
		outcome.Rewritten++
	}
	progress(len(captures), len(captures))
	sort.Slice(outcome.Left, func(i, j int) bool { return outcome.Left[i].Key < outcome.Left[j].Key })
	return outcome, ctx.Err()
}

// errNotRegenerable is a projection from before notes that is neither a page
// nor a full text, so nothing here converts it again. Docling's and the retired
// Zotero renderer's shapes were reshaped in place by a migration that ended
// once `corpus rebuild` listed none of them; one turning up is reported.
var errNotRegenerable = errors.New("not a page or a full text, so left as it is")

func regenerate(ctx context.Context, data objectstore.Store, store artifactstore.Store, capture intakedomain.StoredCapture) error {
	intake := capture.Intake
	stored := artifactstore.Result{Key: capture.Key, Intake: intake}
	switch {
	case intake.Artifact.Kind == intakedomain.KindPage:
		_, _, err := projectLink(ctx, nil, projectionStore{data}, store, "", stored)
		return err
	case intake.Source.Kind == intakedomain.SourceKindLiterature && intake.Artifact.Kind == literature.KindFullText:
		_, err := projectFullText(ctx, data, store, stored)
		return err
	}
	return errNotRegenerable
}

// restateHeldZotero writes held, a Zotero capture's note, again under its
// item's latest metadata, and reports whether that changed it.
func restateHeldZotero(ctx context.Context, data objectstore.Store, intake intakedomain.Intake, held string) (bool, error) {
	meta, err := zotero.NewRevisions(data).Latest(ctx, intake)
	if err != nil {
		return false, err
	}
	facts, err := zoteroFacts(intake, meta)
	if err != nil {
		return false, err
	}
	note, ok := extractapp.Restate(held, facts)
	if !ok || note == held {
		return false, nil
	}
	key, err := artifact.ProjectionKey(intake.Artifact.ContentHash)
	if err != nil {
		return false, err
	}
	_, err = projectionStore{data}.Put(ctx, key, note)
	return err == nil, err
}

func (o extractionsOutcome) render(out io.Writer, lines theme.Components) {
	if o.Rewritten > 0 {
		cli.Writef(out, "%s\n", lines.Note("cappy-corpus", fmt.Sprintf("%d extractions rewritten as notes", o.Rewritten)))
	}
	if o.Restated > 0 {
		cli.Writef(out, "%s\n", lines.Note("cappy-corpus", fmt.Sprintf("%d Zotero notes restated under their item's metadata", o.Restated)))
	}
	for _, left := range o.Left {
		cli.Writef(out, "%s\n", lines.Caution("cappy-corpus", fmt.Sprintf("%s is still in a shape from before notes: %s", left.Key, left.Reason)))
	}
}
