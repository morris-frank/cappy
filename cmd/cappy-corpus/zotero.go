package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	extractdomain "github.com/morris-frank/cappy/internal/extract/domain"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	"github.com/morris-frank/cappy/internal/intake/adapter/zotero"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/platform/theme"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
)

// envZoteroBaseURL redirects the API endpoint, for a fixture server alone.
const envZoteroBaseURL = "CAPPY_ZOTERO_BASE_URL"

// zoteroWatermarkKey is the capture's own position: a library version every
// change up to has been captured, as far as the last pass got.
const zoteroWatermarkKey = "watermarks/zotero.watermark"

const zoteroResultVersion = 1

type zoteroOptions struct {
	full   bool
	asJSON bool
}

// newZoteroCmd builds `cappy-corpus capture pull zotero`: a read-only mirror of the
// team's Zotero group library.
//
// Custody per item is its attachment's file as downloaded, or its CSL-JSON
// where it has no stored file, with the CSL-JSON and the item's metadata in
// the sidecar either way; a file Zotero's MD5 says is one already held is not
// downloaded again, and a later version of the metadata is held beside the
// capture (zotero.Revisions). The projection is one markdown file per item at
// extractions/sha256-<hex>.md, keyed to the custodied bytes: extract's note,
// the citation's fields and the item's metadata its frontmatter over the
// attachment's content through the converter, or over a line saying why there is
// none; a note over a held file is restated under the item's metadata, never
// converted again. Every pass then
// counts what is held against Zotero's top-level items: see zoteroParity. A
// bare `capture pull` runs it too, as its fifth source: see sweepZotero.
func newZoteroCmd() *cobra.Command {
	var opts zoteroOptions
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "capture-pull-zotero")
	cli.Reads(cmd, string(intakedomain.SourceKindZotero), zotero.KindAttachment, zotero.KindCitation)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		result, err := captureZotero(cmd.Context(), opts.full)
		if err != nil {
			return err
		}
		return renderZotero(cmd.Context(), result, opts, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	cmd.Flags().BoolVar(&opts.full, "full", false,
		"Read every item instead of those modified since the stored watermark")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false,
		"Write one versioned result object to stdout instead of a human summary")
	return cmd
}

// zoteroResult is the --json payload and the human summary's source.
type zoteroResult struct {
	SchemaVersion int `json:"schemaVersion"`
	// Changed is how many items of every type Zotero reported modified.
	Changed int `json:"changed"`
	// Found is how many citable items those came to.
	Found    int            `json:"found"`
	Outcomes map[string]int `json:"outcomes,omitempty"`
	// Projected is how many items' markdown was written, and MetadataOnly how
	// many of those carry no extracted content.
	Projected    int `json:"projected"`
	MetadataOnly int `json:"metadataOnly"`
	Version      int `json:"version,omitempty"`
	// Removed is how many held annotation captures this pass deleted, each
	// with its projection.
	Removed int `json:"removed"`
	// Held is how many distinct items the mirror holds after the pass, and
	// TopLevel how many top-level items Zotero's library has; Unheld and
	// Gone are the two ways they differ.
	Held     int `json:"held"`
	TopLevel int `json:"topLevel"`
	Unheld   int `json:"unheld"`
	Gone     int `json:"gone"`
}

func (r zoteroResult) summary() string {
	created := r.Outcomes[string(artifactstore.OutcomeCreated)] + r.Outcomes[string(artifactstore.OutcomeCaptureNew)]
	return fmt.Sprintf("%d items modified, %d newly captured, %d projected (%d metadata only)",
		r.Found, created, r.Projected, r.MetadataOnly)
}

// parity says whether the mirror holds what Zotero lists at its top level,
// and where it does not, in which direction.
func (r zoteroResult) parity() string {
	if r.Unheld == 0 && r.Gone == 0 {
		return fmt.Sprintf("holds all %d of Zotero's top-level items", r.TopLevel)
	}
	var why []string
	if r.Unheld > 0 {
		why = append(why, fmt.Sprintf("%d of Zotero's not held here", r.Unheld))
	}
	if r.Gone > 0 {
		why = append(why, fmt.Sprintf("%d held that Zotero no longer lists at its top level", r.Gone))
	}
	return fmt.Sprintf("holds %d items where Zotero's library has %d top-level: %s",
		r.Held, r.TopLevel, strings.Join(why, ", and "))
}

// zoteroExtraction is the converter, or why there is none. An absent one makes
// every projection metadata-only and says so; it never stops the mirror.
type zoteroExtraction struct {
	extractor *extractapp.Extractor
	absent    string
}

// captureZotero sweeps, takes custody and projects item by item, moving the
// watermark only past what is kept, so a pass killed halfway asks again for
// what it had not reached and no more.
func captureZotero(ctx context.Context, full bool) (zoteroResult, error) {
	key, group, err := zotero.ResolveCredentials()
	if err != nil {
		return zoteroResult{}, err
	}
	var opts []zotero.Option
	if base := os.Getenv(envZoteroBaseURL); base != "" {
		opts = append(opts, zotero.WithBaseURL(base))
	}
	data, err := dataStore()
	if err != nil {
		return zoteroResult{}, err
	}
	var extraction zoteroExtraction
	if extraction.extractor, err = newExtractor(); err != nil {
		extraction.absent = "not extracted, because " + err.Error()
	}
	recorder, err := newRecorder()
	if err != nil {
		return zoteroResult{}, err
	}
	runID, err := recorder.NewRunID()
	if err != nil {
		return zoteroResult{}, err
	}
	startedAt := time.Now().UTC()

	connector := zotero.New(zotero.NewClient(key, group, opts...), group)
	result, outputs, err := zoteroPass(ctx, connector, extraction, data, runlogdomain.RunID(runID), startedAt, full)
	recordZoteroRun(ctx, recorder, runID, startedAt, outputs, err)
	return result, err
}

// zoteroCheckpointEvery spaces a pass's watermark writes past GCS's
// one-mutation-a-second limit on a single object.
const zoteroCheckpointEvery = 2 * time.Second

// zoteroPass reads as its steps: list the library and what is held, hold and
// project each item the sweep hands over, checkpointing as it goes, count
// parity, then move the watermark past the whole sweep.
func zoteroPass(ctx context.Context, connector *zotero.Connector, extraction zoteroExtraction, data objectstore.Store, runID runlogdomain.RunID, at time.Time, full bool) (zoteroResult, []runlogapp.Artifact, error) {
	mark, err := readZoteroWatermark(ctx, data)
	if err != nil {
		return zoteroResult{}, nil, err
	}
	held, err := zoteroCaptures(ctx, data, connector)
	if err != nil {
		return zoteroResult{}, nil, err
	}
	items := &zoteroItems{
		connector: connector, extraction: extraction, data: data,
		store: artifactstore.New(data, blocklistPepper()), revisions: zotero.NewRevisions(data),
		ids: intakeidgen.New(), runID: runID, at: at, held: held, mark: mark,
		result: zoteroResult{Outcomes: map[string]int{}},
	}
	sweep, err := connector.Collect(ctx, mark.since(full), items.take)
	if err != nil {
		return zoteroResult{}, nil, mark.flush(ctx, err)
	}
	result := items.result
	result.Changed, result.Found = sweep.Changed, sweep.Found
	if err := zoteroParity(ctx, connector, data, items.held, &result); err != nil {
		return zoteroResult{}, nil, err
	}
	// A sweep whose changes cite nothing still moves past them.
	if err := mark.advance(ctx, sweep.Version); err != nil {
		return zoteroResult{}, nil, err
	}
	result.Version = mark.moved
	return result, items.outputs, nil
}

// zoteroItems holds and projects each item a sweep hands over, counting it
// into result and checkpointing the watermark behind it.
type zoteroItems struct {
	connector  *zotero.Connector
	extraction zoteroExtraction
	data       objectstore.Store
	store      artifactstore.Store
	revisions  zotero.Revisions
	ids        intakeidgen.Generator
	runID      runlogdomain.RunID
	at         time.Time
	held       zoteroHolding
	mark       *zoteroWatermark
	result     zoteroResult
	outputs    []runlogapp.Artifact
}

// take holds one item, keeps its metadata's revision, projects it and
// checkpoints past it.
func (p *zoteroItems) take(ctx context.Context, item zotero.Checkpointed) error {
	id, err := p.ids.NewIntakeID()
	if err != nil {
		return err
	}
	stored, unextracted, err := zoteroCustody(ctx, p.connector, p.store, p.data, p.held.of(item.Key), item.Item, zoteroRequest(item.Item, id, p.runID, p.at))
	if err != nil {
		return err
	}
	p.held = p.held.with(zoteroHeld{key: stored.Key, item: item.Key, contentHash: stored.Intake.Artifact.ContentHash, intake: stored.Intake})
	if _, err := p.revisions.Keep(ctx, stored.Intake, item.Association.Zotero); err != nil {
		return err
	}
	written, extracted, err := projectZotero(ctx, p.extraction, p.store, p.data, item.Item, stored, unextracted, p.runID)
	if err != nil {
		return err
	}
	// Every item a pass takes is listed again, held bytes or not: its
	// metadata's revision and its note may be all that changed.
	noteArrival(ctx, stored.Key)
	p.result.counted(stored.Outcome, extracted)
	p.outputs = append(p.outputs, written...)
	return p.mark.checkpoint(ctx, item.Through)
}

// zoteroWatermark is the stored watermark as one pass moves it.
type zoteroWatermark struct {
	data objectstore.Store
	// at is the version stored, and moved the last one this pass wrote.
	at, moved int
	written   time.Time
	pending   int
}

func readZoteroWatermark(ctx context.Context, data objectstore.Store) (*zoteroWatermark, error) {
	at, err := readVersion(ctx, data, zoteroWatermarkKey)
	if err != nil {
		return nil, err
	}
	return &zoteroWatermark{data: data, at: at}, nil
}

// since is the version a sweep reads changes after: zero for --full.
func (w *zoteroWatermark) since(full bool) int {
	if full {
		return 0
	}
	return w.at
}

// advance moves the watermark forward to version, never back: --full
// reads from zero past a watermark already further on.
func (w *zoteroWatermark) advance(ctx context.Context, version int) error {
	if version <= w.at {
		return nil
	}
	if err := writePosition(ctx, w.data, zoteroWatermarkKey, []byte(strconv.Itoa(version)+"\n")); err != nil {
		return err
	}
	w.at, w.moved, w.written = version, version, time.Now()
	return nil
}

// checkpoint writes an item's version at most every zoteroCheckpointEvery:
// GCS refuses more than one mutation a second of one object (429), which a
// run of already-held items outpaces. Until then it is pending.
func (w *zoteroWatermark) checkpoint(ctx context.Context, version int) error {
	if time.Since(w.written) < zoteroCheckpointEvery {
		w.pending = max(w.pending, version)
		return nil
	}
	return w.advance(ctx, version)
}

// flush writes the pending checkpoint when the pass fails, past a cancelled
// ctx, so a cut keeps what it kept; it answers err with any write failure.
func (w *zoteroWatermark) flush(ctx context.Context, err error) error {
	if flushErr := w.advance(context.WithoutCancel(ctx), w.pending); flushErr != nil {
		return errors.Join(err, flushErr)
	}
	return err
}

// zoteroRequest is the custody request for one swept item, its body and
// kind left to zoteroCustody.
func zoteroRequest(item zotero.Item, id intakedomain.IntakeID, runID runlogdomain.RunID, at time.Time) artifactstore.Request {
	return artifactstore.Request{
		IntakeID:    id,
		RunID:       intakedomain.RunRef(runID),
		Source:      intakedomain.Source{Kind: intakedomain.SourceKindZotero, Locator: item.Locator},
		CapturedAt:  at,
		Association: item.Association,
		// A changed file is a new capture beside the one held, never a
		// rewrite of it and never a refusal that stops every item behind it.
		OnChanged: artifactstore.OnChangedCapture,
	}
}

// counted adds one stored and projected item to r.
func (r *zoteroResult) counted(outcome artifactstore.Outcome, extracted bool) {
	r.Outcomes[string(outcome)]++
	r.Projected++
	if !extracted {
		r.MetadataOnly++
	}
}

// zoteroCustody stores an item's attachment file, or its CSL-JSON where it
// has none, and answers why nothing can be extracted when that is so. A file
// already held, as Zotero's MD5 for it says, is not downloaded again: the
// capture holding it is the answer, unchanged.
func zoteroCustody(ctx context.Context, connector *zotero.Connector, store artifactstore.Store, data objectstore.Digester, prior []zoteroHeld, item zotero.Item, req artifactstore.Request) (artifactstore.Result, string, error) {
	if h, ok, err := zoteroHeldFile(ctx, data, prior, item.Attachment); err != nil || ok {
		return artifactstore.Result{Intake: h.intake, Outcome: artifactstore.OutcomeUnchanged, Path: h.intake.Artifact.Location, Key: h.key}, "", err
	}
	req.ArtifactKind, req.MediaType = zotero.KindCitation, zotero.MediaTypeCSL
	req.Body = bytes.NewReader(item.Association.Citation)
	unextracted := "the item has no attachment with a stored file"
	if item.Attachment.Key != "" {
		file, err := connector.Open(ctx, item)
		switch {
		case errors.Is(err, zotero.ErrNoFile):
			unextracted = "Zotero's storage holds no file for the item's attachment"
		case err != nil:
			return artifactstore.Result{}, "", err
		default:
			defer func() { _ = file.Close() }()
			req.ArtifactKind, req.MediaType, req.Body = zotero.KindAttachment, item.Attachment.MediaType, file
			unextracted = ""
		}
	}
	stored, err := store.Put(ctx, req)
	return stored, unextracted, err
}

// zoteroHeldFile is the capture already holding the file of the item's best
// attachment, by the MD5 Zotero states for it: a capture's own sidecar says
// which attachment its bytes are and Zotero's MD5 for it then, and a capture
// from before metadata was held is matched by custody's own MD5 for it, from a
// listing, which downloads nothing from Zotero or the bucket.
func zoteroHeldFile(ctx context.Context, data objectstore.Digester, prior []zoteroHeld, want zotero.Attachment) (zoteroHeld, bool, error) {
	if want.Key == "" || want.MD5 == "" {
		return zoteroHeld{}, false, nil
	}
	sum, err := hex.DecodeString(want.MD5)
	if err != nil {
		return zoteroHeld{}, false, nil
	}
	wanted := objectstore.Digest(base64.StdEncoding.EncodeToString(sum))
	for _, h := range prior {
		if h.intake.Artifact.Kind != zotero.KindAttachment {
			continue
		}
		if meta := h.intake.Association.Zotero; meta != nil {
			if meta.BestAttachment == want.Key && slices.ContainsFunc(meta.Attachments, func(a intakedomain.ZoteroAttachment) bool {
				return a.Key == want.Key && a.MD5 == want.MD5
			}) {
				return h, true, nil
			}
			continue
		}
		digests, err := data.Digests(ctx, h.key)
		if err != nil {
			return zoteroHeld{}, false, err
		}
		if digests[h.key] == wanted {
			return h, true, nil
		}
	}
	return zoteroHeld{}, false, nil
}

// projectZotero writes an item's note under its capture's content hash, its
// facts the citation and the item's latest metadata read back from custody,
// so the projection is of what is held: the converter's markdown where there is
// one, extract writing it, and otherwise a line saying why there is none. A
// file held unchanged under a note the converter made keeps that note's text,
// restated under the facts. A conversion that fails is said in the note
// rather than stopping the mirror; --full asks again.
func projectZotero(ctx context.Context, extraction zoteroExtraction, store artifactstore.Store, data objectstore.Store, item zotero.Item, stored artifactstore.Result, unextracted string, runID runlogdomain.RunID) ([]runlogapp.Artifact, bool, error) {
	meta, err := zotero.NewRevisions(data).Latest(ctx, stored.Intake)
	if err != nil {
		return nil, false, err
	}
	facts, err := zoteroFacts(stored.Intake, meta)
	if err != nil {
		return nil, false, err
	}
	if stored.Outcome == artifactstore.OutcomeUnchanged && unextracted == "" {
		written, ok, err := restateZotero(ctx, data, stored.Intake.Artifact.ContentHash, facts)
		if err != nil || ok {
			return written, ok, err
		}
	}
	if unextracted == "" {
		unextracted = extraction.absent
	}
	if unextracted == "" {
		projection, err := extraction.extractor.Extract(ctx, extractapp.Source{
			Name:        item.Attachment.Name,
			MediaType:   stored.Intake.Artifact.MediaType,
			ContentHash: stored.Intake.Artifact.ContentHash,
			RunID:       string(runID),
			Facts:       facts,
			Open: func() (io.ReadCloser, error) {
				raw, err := store.Read(ctx, stored.Key)
				return io.NopCloser(bytes.NewReader(raw)), err
			},
			URL: custodyURL(data, stored.Key),
		})
		switch {
		case errors.Is(err, extractapp.ErrNotConvertible):
			unextracted = "the attachment is " + stored.Intake.Artifact.MediaType + ", which is not converted"
		case err != nil:
			unextracted = "could not convert the attachment: " + err.Error()
		default:
			return []runlogapp.Artifact{
				{Ref: artifact.Ref{Kind: "markdown", Location: projection.Location, ContentHash: projection.MarkdownHash, MediaType: "text/markdown"}},
				{Ref: artifact.Ref{Kind: "markdown", Location: projection.Raw.Location, ContentHash: projection.Raw.MarkdownHash, MediaType: "text/markdown"}},
			}, true, nil
		}
	}

	key, err := artifact.ProjectionKey(stored.Intake.Artifact.ContentHash)
	if err != nil {
		return nil, false, err
	}
	note := unextractedNote(facts, stored.Intake.Artifact.ContentHash, unextracted)
	location, err := projectionStore{data}.Put(ctx, key, note)
	if err != nil {
		return nil, false, err
	}
	return []runlogapp.Artifact{{Ref: artifact.Ref{Kind: "markdown", Location: location, ContentHash: contenthash.String(note), MediaType: "text/markdown"}}}, false, nil
}

// restateZotero rewrites the held note the converter made for contentHash under
// facts, its text and provenance kept, and answers false where the note held
// is no such note: absent, from before notes, or saying nothing was extracted.
func restateZotero(ctx context.Context, data objectstore.Store, contentHash string, facts extractapp.Facts) ([]runlogapp.Artifact, bool, error) {
	key, err := artifact.ProjectionKey(contentHash)
	if err != nil {
		return nil, false, err
	}
	held, err := data.Get(ctx, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if zotero.MetadataOnly(extractapp.Text(string(held.Data))) {
		return nil, false, nil
	}
	note, ok := extractapp.Restate(string(held.Data), facts)
	if !ok {
		return nil, false, nil
	}
	location, err := projectionStore{data}.Put(ctx, key, note)
	if err != nil {
		return nil, false, err
	}
	return []runlogapp.Artifact{{Ref: artifact.Ref{Kind: "markdown", Location: location, ContentHash: contenthash.String(note), MediaType: "text/markdown"}}}, true, nil
}

// zoteroFacts are what a Zotero capture's projection states: its citation's
// fields and the item's metadata, meta, over the sidecar's, the sidecar
// naming where custody holds it.
func zoteroFacts(intake intakedomain.Intake, meta *intakedomain.ZoteroItem) (extractapp.Facts, error) {
	cited, err := zotero.Cite(intake.Association.Citation)
	if err != nil {
		return extractapp.Facts{}, err
	}
	ref := cited.Describe(meta)
	facts := extractapp.Facts{
		Title: ref.Title, Date: ref.Date, URL: ref.URL, Authors: ref.Authors, DOI: ref.DOI, Citation: ref.Citation,
		ItemType: ref.ItemType, Publication: ref.Publication, Abstract: ref.Abstract, Extra: ref.Extra, Modified: ref.Modified,
		Tags: ref.Tags, Collections: ref.Collections, Notes: ref.Notes,
	}
	for _, a := range ref.Annotations {
		facts.Annotations = append(facts.Annotations, extractapp.Annotation(a))
	}
	return facts.Or(captureFacts(intake)), nil
}

// unextractedNote is an item's note where nothing was extracted: its facts
// over why, derived from the captured bytes alone and unstamped, as a page's
// is, so the same capture projects the same note under every release.
func unextractedNote(facts extractapp.Facts, contentHash, why string) string {
	return extractapp.RenderNote(extractapp.Note{
		Facts:      facts,
		Body:       zotero.Unextracted(why),
		Provenance: provenance.Block{Claim: provenance.Derived, Inputs: []string{contentHash}},
	})
}

// zoteroHeld is one held capture, as the pass and its parity read it.
type zoteroHeld struct {
	key, item, contentHash string
	intake                 intakedomain.Intake
}

// zoteroHolding is every held capture of the group's items.
type zoteroHolding []zoteroHeld

// of is the captures held of one item.
func (h zoteroHolding) of(item string) []zoteroHeld {
	var out []zoteroHeld
	for _, c := range h {
		if c.item == item {
			out = append(out, c)
		}
	}
	return out
}

// with is h holding c, once however often a pass stores it.
func (h zoteroHolding) with(c zoteroHeld) zoteroHolding {
	if slices.ContainsFunc(h, func(held zoteroHeld) bool { return held.key == c.key }) {
		return h
	}
	return append(h, c)
}

// zoteroParity deletes the annotation captures held from before Collect
// skipped them, each with its projection, and counts what is held against
// Zotero's items/top.
//
// Only a held item Zotero does not list at its top level is asked about, so a
// library at parity costs the key listing and no more; and only what Zotero
// answers is an annotation is deleted, so an item the library deleted stays
// held.
func zoteroParity(ctx context.Context, connector *zotero.Connector, data objectstore.Store, held zoteroHolding, result *zoteroResult) error {
	topKeys, err := connector.TopLevel(ctx)
	if err != nil {
		return err
	}
	top := keySet(topKeys)
	annotationKeys, err := connector.Annotations(ctx, held.unlisted(top))
	if err != nil {
		return err
	}
	kept, removed, err := removeZoteroAnnotations(ctx, data, held, keySet(annotationKeys))
	if err != nil {
		return err
	}
	result.Removed = len(removed)
	result.Held, result.TopLevel = len(kept), len(top)
	result.Unheld, result.Gone = missingFrom(top, kept), missingFrom(kept, top)
	return nil
}

// unlisted is each item h holds that top does not list, once.
func (h zoteroHolding) unlisted(top map[string]bool) []string {
	asked := map[string]bool{}
	var out []string
	for _, c := range h {
		if !top[c.item] && !asked[c.item] {
			asked[c.item] = true
			out = append(out, c.item)
		}
	}
	return out
}

// removeZoteroAnnotations deletes each held capture of an annotation item,
// then the projections no kept capture shares, and answers the items kept.
func removeZoteroAnnotations(ctx context.Context, data objectstore.Store, held zoteroHolding, annotation map[string]bool) (map[string]bool, []zoteroHeld, error) {
	store := artifactstore.New(data, blocklistPepper())
	kept := map[string]bool{}
	keptHashes := map[string]bool{}
	var removed []zoteroHeld
	for _, h := range held {
		if !annotation[h.item] {
			kept[h.item] = true
			keptHashes[h.contentHash] = true
			continue
		}
		if err := store.RemoveZoteroAnnotation(ctx, h.key); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
			return nil, nil, err
		}
		noteGone(ctx, h.key, h.intake.Source)
		removed = append(removed, h)
	}
	if err := removeZoteroProjections(ctx, data, removed, keptHashes); err != nil {
		return nil, nil, err
	}
	return kept, removed, nil
}

func keySet(keys []string) map[string]bool {
	set := make(map[string]bool, len(keys))
	for _, key := range keys {
		set[key] = true
	}
	return set
}

// missingFrom is how many keys of from other lacks.
func missingFrom(from, other map[string]bool) int {
	n := 0
	for key := range from {
		if !other[key] {
			n++
		}
	}
	return n
}

// zoteroCaptures reads every held capture of this connector's group,
// in parallel.
func zoteroCaptures(ctx context.Context, data objectstore.Store, connector *zotero.Connector) (zoteroHolding, error) {
	reader := artifactstore.NewReader(data)
	keys, err := reader.List(ctx, intakedomain.SourceKindZotero)
	if err != nil {
		return nil, err
	}
	captures := make([]zoteroHeld, len(keys))
	errs := make([]error, len(keys))
	inParallel(len(keys), func(i int) {
		intake, err := reader.Capture(ctx, keys[i])
		if err != nil {
			errs[i] = err
			return
		}
		item, ok := connector.KeyOf(intake.Source.Locator)
		if !ok {
			return
		}
		captures[i] = zoteroHeld{key: keys[i], item: item, contentHash: intake.Artifact.ContentHash, intake: intake}
	})
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	held := captures[:0]
	for _, c := range captures {
		if c.item != "" {
			held = append(held, c)
		}
	}
	return held, nil
}

// removeZoteroProjections deletes the markdown projected from removed
// captures, unless a capture still held shares its bytes and so its
// projection. A projection is derived and may be regenerated, so its removal
// takes no exception of custody's.
func removeZoteroProjections(ctx context.Context, data objectstore.Store, removed []zoteroHeld, keptHashes map[string]bool) error {
	if len(removed) == 0 {
		return nil
	}
	remover, ok := data.(objectstore.Remover)
	if !ok {
		return fmt.Errorf("%T cannot remove a projection", data)
	}
	for _, h := range removed {
		if keptHashes[h.contentHash] {
			continue
		}
		for _, projection := range []func(string) (string, error){artifact.ProjectionKey, extractdomain.RawProjectionKey} {
			key, err := projection(h.contentHash)
			if err != nil {
				return err
			}
			if err := remover.Remove(ctx, key); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
				return fmt.Errorf("remove %s: %w", data.Location(key), err)
			}
		}
	}
	return nil
}

// readVersion is readWatermark for a library version: zero is a first run.
func readVersion(ctx context.Context, store objectstore.Store, key string) (int, error) {
	object, err := store.Get(ctx, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read watermark: %w", err)
	}
	version, err := strconv.Atoi(strings.TrimSpace(string(object.Data)))
	if err != nil {
		return 0, fmt.Errorf("parse watermark: %w", err)
	}
	return version, nil
}

func renderZotero(ctx context.Context, result zoteroResult, opts zoteroOptions, stdout, stderr io.Writer) error {
	result.SchemaVersion = zoteroResultVersion
	if opts.asJSON {
		return console.Result{
			Operation: "capture-pull-zotero",
			Status:    console.StatusOK,
			Summary:   result.summary(),
			Data:      result,
		}.WriteJSON(stdout)
	}
	out := theme.NewWriter(stderr)
	cli.Writef(out, "%s\n", cliLines(ctx, stderr).Result("cappy-corpus", result.summary(), ""))
	if result.Removed > 0 {
		cli.Writef(out, "%s\n", cliLines(ctx, stderr).Note("cappy-corpus",
			fmt.Sprintf("deleted %d annotation captures with their projections: an annotation is part of an item, not one", result.Removed)))
	}
	cli.Writef(out, "%s\n", cliLines(ctx, stderr).Note("cappy-corpus", result.parity()))
	if result.Version == 0 {
		cli.Writef(out, "%s\n", cliLines(ctx, stderr).Note("cappy-corpus", "the watermark did not move"))
		return nil
	}
	cli.Writef(out, "%s\n", cliLines(ctx, stderr).Note("cappy-corpus", fmt.Sprintf("watermark at library version %d", result.Version)))
	return nil
}

func recordZoteroRun(ctx context.Context, recorder *runlogapp.Recorder, runID runlogdomain.RunID, startedAt time.Time, outputs []runlogapp.Artifact, runErr error) {
	record := runlogapp.Record{
		ID:                runID,
		Tool:              "mario zotero",
		InvocationSummary: "cappy-corpus capture pull zotero",
		StartedAt:         startedAt,
		FinishedAt:        time.Now().UTC(),
		Outputs:           outputs,
	}
	// A run that cannot be recorded does not undo the captures it stored.
	if runErr != nil {
		_, _ = recorder.RecordFailed(ctx, record, runlogdomain.RunError{Code: "capture_failed", Message: runErr.Error()})
		return
	}
	_, _ = recorder.RecordCompleted(ctx, record)
}
