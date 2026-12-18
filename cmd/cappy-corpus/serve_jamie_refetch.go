package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/theme"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// jamieRefetchInvocation is the run record's invocation for a page's fetch
// again, told apart from the webhook's pass and `capture pull jamie`'s.
const jamieRefetchInvocation = "cappy-corpus serve: fetch again from Jamie"

// jamieRefetcher is what a page's fetch again runs through: the webhook's
// runner, so serve holds one Jamie pass at a time, and serve's Jamie key.
type jamieRefetcher struct {
	passes *jamiePasses
	client func() (jamie.API, error)
}

// pageJamieRefetch is the page's JamieRefetches behind IAP: a meeting held
// from Jamie (a capture at jamie/meetings/<id>), offered and fetched only
// for a reader who may correct it, the rule pageOverrides.mayAssert applies
// to an override over every capture the meeting holds. The fetch is
// `capture pull jamie --refetch <id>`'s pass, then the meeting's earlier
// captures are superseded (artifactstore.RemoveSupersededJamie) and it is
// re-assembled from Jamie's current answer alone.
type pageJamieRefetch struct {
	overrides pageOverrides
	data      objectstore.Store
	run       jamieRefetcher
}

func (j pageJamieRefetch) Refetchable(ctx context.Context, doc corpusapp.Document) (bool, error) {
	id, err := j.jamieMeeting(ctx, doc)
	return id != "", err
}

// Refetch re-reads what the reader may correct, never what the form says:
// the meeting is fetched as they read it, and its Jamie id read off custody.
// It runs past the request's end, so a closed tab never stops it halfway.
func (j pageJamieRefetch) Refetch(ctx context.Context, meeting string) (string, string, error) {
	doc, found, err := j.overrides.corpus.Fetch(ctx, meeting)
	if err != nil {
		return "", "", err
	}
	id := ""
	if found {
		if id, err = j.jamieMeeting(ctx, doc); err != nil {
			return "", "", err
		}
	}
	if id == "" {
		return "", "", corpusapp.Refuse(corpusapp.ErrNotRefetchable, "not a meeting held from Jamie that you may correct")
	}
	var said, rebuilt string
	err = j.run.passes.exclusive(context.WithoutCancel(ctx), func(ctx context.Context) error {
		api, err := j.run.client()
		if err != nil {
			return err
		}
		said, rebuilt, err = refetchJamie(ctx, api, j.data, id)
		return err
	})
	var refused *jamie.Error
	switch {
	case errors.As(err, &refused) && (refused.StatusCode == http.StatusNotFound || refused.StatusCode == http.StatusGone):
		return "", "", corpusapp.Refuse(corpusapp.ErrJamieGone, "Jamie no longer has this meeting. Nothing changed: cappy keeps the copy it holds.")
	case errors.As(err, &refused):
		return "", "", corpusapp.Refuse(corpusapp.ErrJamieUnavailable, fmt.Sprintf("Not fetched: Jamie answered HTTP %d. Nothing changed; try again later.", refused.StatusCode))
	case err != nil:
		return "", "", err
	}
	return said, cmp.Or(rebuilt, meeting), nil
}

// jamieMeeting is the Jamie id of the meeting doc holds a capture of, where
// the context's reader may correct the meeting; "" otherwise.
func (j pageJamieRefetch) jamieMeeting(ctx context.Context, doc corpusapp.Document) (string, error) {
	if doc.Metadata == nil || !slices.Contains(doc.Metadata.Sources, string(intakedomain.SourceKindJamie)) {
		return "", nil
	}
	kept, err := j.overrides.corpus.Kept(ctx, doc.Metadata.Inputs)
	if err != nil {
		return "", err
	}
	store := artifactstore.NewReader(j.data)
	id := ""
	for _, capture := range kept {
		if capture.Source != string(intakedomain.SourceKindJamie) {
			continue
		}
		intake, err := store.Capture(ctx, capture.Key)
		if err != nil {
			return "", err
		}
		if held, ok := strings.CutPrefix(intake.Source.Locator, "jamie/meetings/"); ok {
			id = held
			break
		}
	}
	if id == "" {
		return "", nil
	}
	may, err := j.overrides.mayAssert(ctx, meetingapp.Assertion{Anchors: doc.Metadata.Inputs})
	if err != nil || !may {
		return "", err
	}
	return id, nil
}

// refetchJamie is `capture pull jamie --refetch id`'s pass as serve runs it,
// a progress nobody watches, publishing into a vault only where envVaultDir
// names one, as the page's override does (overrideWriter), then the meeting's earlier
// captures superseded by the one Jamie's answer is held as. Jamie refusing
// the meeting fails the pass before anything is held, so the copy stays.
func refetchJamie(ctx context.Context, api jamie.API, data objectstore.Store, id string) (string, string, error) {
	progress := newMeetingsProgress(io.Discard, false, theme.GlyphsFrom(ctx))
	defer progress.stop()
	vault := os.Getenv(envVaultDir)
	result, err := captureJamieTo(ctx, api, vault, jamieRefetchInvocation, []string{id}, progress)
	if err != nil {
		return "", "", err
	}
	keep, held := result.held[id]
	if !held {
		return "", "", corpusapp.Refuse(corpusapp.ErrJamieUnavailable, "Not replaced: Jamie's current answer holds no transcript cappy can read. Nothing changed: cappy keeps the copy it holds.")
	}
	superseded, rebuilt, err := supersedeJamie(ctx, data, vault, keep)
	if err != nil {
		return "", "", err
	}
	if superseded == 0 {
		return "Jamie's current answer is the one cappy holds; the meeting is rebuilt from it.", rebuilt, nil
	}
	return "Replaced cappy's copy with Jamie's current answer; the meeting is rebuilt from it.", rebuilt, nil
}

// supersedeJamie removes every earlier capture of the Jamie meeting keep
// holds, and every assembly whose lineage cites one, then re-assembles the
// meeting from keep and the other captures those assemblies held, and
// answers how many captures went and the meeting rebuilt. Assemblies are
// projections; an earlier capture is custody's sixth exception
// (artifactstore.RemoveSupersededJamie). As a purge, the listing and the
// projection drop them before custody does; an interrupted run is finished
// by the next fetch, which finds what is left and rebuilds the meeting.
func supersedeJamie(ctx context.Context, data objectstore.Store, vault, keep string) (int, string, error) {
	store := artifactstore.New(data, blocklistPepper())
	keys, err := store.SupersededJamie(ctx, keep)
	if err != nil {
		return 0, "", err
	}
	kept, err := store.Capture(ctx, keep)
	if err != nil {
		return 0, "", err
	}
	hashes := make([]string, 0, len(keys))
	for _, key := range keys {
		capture, err := store.Capture(ctx, key)
		if err != nil {
			return 0, "", err
		}
		hashes = append(hashes, capture.Artifact.ContentHash)
	}
	anchors := []string{kept.Artifact.ContentHash}
	var documents []string
	if len(hashes) > 0 {
		lineage, err := purgeLineage(ctx, &purgeStore{data: data, projected: true})
		if err != nil {
			return 0, "", err
		}
		stored, parts, err := lineage(hashes)
		if err != nil {
			return 0, "", err
		}
		for _, document := range stored {
			documents = append(documents, document.Hash)
		}
		for hash := range parts {
			if !slices.Contains(hashes, hash) && !slices.Contains(anchors, hash) {
				anchors = append(anchors, hash)
			}
		}
		slices.Sort(anchors[1:])
	}
	pending := projectionOpen(ctx, append(slices.Clone(anchors), hashes...), "jamie refetch")
	defer projectOrLog(ctx, data, nil, nil, pending, "jamie refetch")
	if err := dropSuperseded(ctx, data, store, keys, hashes, documents, kept.Artifact.ContentHash, keep); err != nil {
		return 0, "", err
	}
	run, err := openJamieRun(vault, jamieRefetchInvocation)
	if err != nil {
		return 0, "", err
	}
	startedAt := time.Now().UTC()
	summary, edges, err := rebuildAffected(ctx, data, vault, anchors)
	run.record(ctx, startedAt, edges, err)
	if err != nil {
		return 0, "", err
	}
	rebuilt := ""
	for _, row := range summary.Assembled {
		if slices.ContainsFunc(row.Meeting.Parts, func(p meetingdomain.Part) bool { return p.ContentHash == kept.Artifact.ContentHash }) {
			rebuilt = row.Document
		}
	}
	return len(keys), rebuilt, nil
}

// dropSuperseded is supersedeJamie's removals: the listing's custody rows,
// the projection's documents, the documents, each earlier capture's
// projection note, and the captures last.
func dropSuperseded(ctx context.Context, data objectstore.Store, store artifactstore.Store, keys, hashes, documents []string, keptHash, keep string) error {
	if len(keys) == 0 {
		return nil
	}
	listing, err := listingIn(ctx, false)
	if err != nil {
		return err
	}
	if listing != nil {
		if err := listing.WriteDocuments(ctx, pgprojection.DocumentChange{Remove: keys}); err != nil {
			return fmt.Errorf("corpus listing: %w", err)
		}
	}
	if err := projectWrite(ctx, data, nil, documents, 0); err != nil {
		return err
	}
	remover, ok := data.(objectstore.Remover)
	if !ok {
		return fmt.Errorf("%T cannot remove", data)
	}
	removals := make([]string, 0, len(documents)+len(hashes))
	for _, document := range documents {
		removals = append(removals, docstore.Key(document))
	}
	// A note is its bytes', so one keep's bytes share stays.
	for _, hash := range hashes {
		if note, err := artifact.ProjectionKey(hash); err == nil && hash != keptHash {
			removals = append(removals, note)
		}
	}
	for _, key := range removals {
		if err := remover.Remove(ctx, key); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
			return fmt.Errorf("remove %s: %w", data.Location(key), err)
		}
	}
	for _, key := range keys {
		if err := store.RemoveSupersededJamie(ctx, key, keep); err != nil {
			return err
		}
	}
	return nil
}
