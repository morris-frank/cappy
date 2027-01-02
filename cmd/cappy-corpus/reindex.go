package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakeapp "github.com/morris-frank/cappy/internal/intake/app"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// reindexResultVersion versions this payload, which travels inside the console
// result envelope.
// Version 3: the meeting index is no longer written, so the result carries the
// extractions object alone.
const reindexResultVersion = 3

func newReindexCmd() *cobra.Command {
	var asJSON, reassembleMarkdown, reassembleDateOnly, reassembleTranscripts bool

	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "corpus-rebuild")
	cmd.Long = `Rebuild the corpus's projections from what custody holds. Every one of
them is generated, never hand-edited and safe to delete, so this needs no
credential and reaches no service but the projection's database — it reads
what cappy has already stored.

First it rewrites every projection under extractions/ still in a shape from
before projections were notes: a page or a paper's full text converted again
from custody. Any other projection in an old shape is listed as left, not
rewritten. A projection already a note, or absent, is left alone.

Then it assembles every held capture no stored meeting document holds yet — a
sweep that took custody and stopped before assembling leaves those behind.
Their notes are ` + "`cappy capture render`" + `'s.

Where $CAPPY_CORPUS_DATABASE_URL names the meeting projection, it then
replays it into a shadow schema beside the active one, which keeps serving
and taking writes, catches the shadow up on what the bucket gained meanwhile,
and cuts over. Run it off-hours: the replay reads every stored document.

Last, on the hosted job, it brings serve's listing to custody
as the hosted pass does, so a field the listing gains shows without a sweep.

With --reassemble-markdown it also re-assembles every meeting holding a
markdown transcript in the custody corpus override writes (hosted, from the
operator's workstation), replacing its stored document: how such a file reads
changed (a summary's bold lead-ins are no speakers), and a document already
written keeps the old reading until it is assembled again. With
--reassemble-date-only it does the same for every meeting holding a Teams or
OneDrive capture dated to the day alone, which assembly now times
approximately. With --reassemble-transcripts it does the same for every
meeting holding a recorder's or a filed transcript, so two captures holding
the same words are joined as one meeting (joinSameWords), which a pass does
only for the days it touches.`

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return reindex(cmd.Context(), asJSON, reassembled{markdown: reassembleMarkdown, dateOnly: reassembleDateOnly, transcripts: reassembleTranscripts}, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}

	cmd.Flags().BoolVar(&asJSON, "json", false,
		"Write one versioned result object to stdout instead of a human summary")
	cmd.Flags().BoolVar(&reassembleMarkdown, "reassemble-markdown", false,
		"Also re-assemble every meeting holding a markdown transcript, overwriting its stored document")
	cmd.Flags().BoolVar(&reassembleDateOnly, "reassemble-date-only", false,
		"Also re-assemble every meeting holding a Teams or OneDrive capture dated to the day alone, overwriting its stored document")
	cmd.Flags().BoolVar(&reassembleTranscripts, "reassemble-transcripts", false,
		"Also re-assemble every meeting holding a recorder's or a filed transcript, joining those holding the same words")

	return cmd
}

// reindex takes no lease: a meeting document is named by its own content hash
// and every other write replaces a regenerable projection, so two rebuilds at
// once waste a pass and nothing more.
// reassembled is which held captures `corpus rebuild` re-assembles the
// meetings of.
type reassembled struct{ markdown, dateOnly, transcripts bool }

func (r reassembled) any() bool { return r.markdown || r.dateOnly || r.transcripts }

func (r reassembled) holds(intake intakedomain.Intake) bool {
	return r.markdown && intake.Artifact.MediaType == markdownMediaType ||
		r.dateOnly && intake.Association.OccurredAtPrecision == intakedomain.DatePrecisionDate &&
			(intake.Source.Kind == intakedomain.SourceKindTeams || intake.Source.Kind == intakedomain.SourceKindOneDrive) ||
		r.transcripts && intake.Artifact.Kind == "transcript" && slices.Contains([]intakedomain.SourceKind{
			intakedomain.SourceKindJamie, intakedomain.SourceKindTeams, intakedomain.SourceKindOneDrive, intakedomain.SourceKindLocalFile,
		}, intake.Source.Kind)
}

func reindex(ctx context.Context, asJSON bool, reassemble reassembled, stdout, stderr io.Writer) error {
	// Progress goes to stderr whatever --json says, and is taken back before
	// the summary: the result stream stays the result stream.
	progress := newMeetingsProgress(stderr, false, theme.GlyphsFrom(ctx))
	defer progress.stop()

	data, err := dataStore()
	if err != nil {
		return err
	}

	extractions, err := regenerateExtractions(ctx, data, progress.counting(rebuildExtractions))
	if err != nil {
		return err
	}

	if err := recoverMeetings(ctx, data); err != nil {
		return err
	}

	var rebuiltMeetings meetingapp.Summary
	if reassemble.any() {
		if rebuiltMeetings, err = reassembleMeetings(ctx, reassemble); err != nil {
			return err
		}
	}

	rebuilt, err := rebuildProjection(ctx, data)
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, fmt.Errorf("meeting projection: %w", err))
	}

	progress.stop()
	if rebuilt {
		cli.Writef(theme.NewWriter(stderr), "%s\n", cliLines(ctx, stderr).Note("cappy-corpus", "meeting projection replayed beside the active one and cut over"))
	}
	if reassemble.any() {
		out, lines := theme.NewWriter(stderr), cliLines(ctx, stderr)
		cli.Writef(out, "%s\n", lines.Note("cappy-corpus", fmt.Sprintf("re-assembled %d meetings", len(rebuiltMeetings.Assembled))))
		for _, row := range rebuiltMeetings.Assembled {
			cli.Writef(out, "%s\n", lines.Note("cappy-corpus", "rebuilt "+row.Meeting.Label()))
		}
	}
	// Serve's listing is a projection too, brought to custody whole here,
	// what arrivals alone leave behind; hosted only, as the sweep is.
	if hostedSweep() {
		corpus, err := passCorpus(ctx, stderr)
		if err == nil {
			err = writeListingChanges(ctx, corpus)
		}
		if err != nil {
			return err
		}
	}
	return renderReindex(ctx, &extractions, asJSON, stdout, stderr)
}

// recoverMeetings writes a document for every held capture no stored document
// holds (meetingapp's Recovering), so serve's index lists it. Documents only:
// the notes are `cappy capture render`'s, run where the vault is.
func recoverMeetings(ctx context.Context, data objectstore.Store) error {
	zone, err := operatorZone()
	if err != nil {
		return err
	}
	documents := docstore.New(data)
	projecting := &projectingDocuments{documentStore: documentStore{documents}}
	_, err = meetingapp.New(
		projecting,
		noNotes{},
		overridestore.New(data),
		&heldCaptures{store: artifactstore.New(data, blocklistPepper())},
		zone,
	).Recovering(documentReader{documents}).Assemble(ctx, nil)
	projectOrLog(ctx, data, projecting.written, nil, 0, "corpus rebuild")
	return err
}

// reassembleMeetings re-assembles every meeting holding a capture reassemble
// holds, through rebuildAffected, the override verb's own rebuild
// over the custody it writes: hosted custody from the operator's workstation.
// It publishes no note: those are the desk's `cappy capture render`'s, and
// one written here is outside the desk's record, so the desk takes it for an
// edit and stops updating it. The documents the re-assembly replaces are
// removed: the same captures under the same overrides leave domain.Index two
// documents ordered by hash alone, so the old reading would win half the time.
func reassembleMeetings(ctx context.Context, reassemble reassembled) (meetingapp.Summary, error) {
	data, err := operatorCustody()
	if err != nil {
		return meetingapp.Summary{}, err
	}
	stored, err := storedMeetingCaptures(ctx, artifactstore.New(data, blocklistPepper()))
	if err != nil {
		return meetingapp.Summary{}, err
	}
	var anchors []string
	for _, row := range stored {
		if reassemble.holds(row.intake) {
			anchors = append(anchors, row.intake.Artifact.ContentHash)
		}
	}
	if len(anchors) == 0 {
		return meetingapp.Summary{}, nil
	}
	summary, _, err := rebuildAffected(ctx, data, "", anchors)
	if err != nil || !reassemble.markdown && !reassemble.transcripts {
		// A timed assembly supersedes its untimed one (domain.Index), so
		// date-only leaves the old view addressable, as any re-assembly does.
		return summary, err
	}
	return summary, removeReplaced(ctx, data, summary.Assembled)
}

// removeReplaced removes every stored document whose captures one of
// assembled holds, save the documents assembled wrote.
func removeReplaced(ctx context.Context, data objectstore.Store, assembled []meetingapp.Assembled) error {
	remover, ok := data.(objectstore.Remover)
	if !ok {
		return fmt.Errorf("%T cannot remove", data)
	}
	stored, err := readStoredMeetings(ctx, data)
	if err != nil {
		return err
	}
	written := map[string]bool{}
	for _, row := range assembled {
		written[row.Document] = true
	}
	for _, document := range stored {
		if written[document.Hash] || !slices.ContainsFunc(assembled, func(row meetingapp.Assembled) bool { return holdsParts(row.Meeting, document.Meeting) }) {
			continue
		}
		key := path.Join("meetings/store", strings.TrimPrefix(document.Hash, "sha256:")+".meeting.json")
		if err := remover.Remove(ctx, key); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
			return fmt.Errorf("remove %s: %w", data.Location(key), err)
		}
	}
	return nil
}

// holdsParts is whether every capture of inner is one of outer's.
func holdsParts(outer, inner meetingdomain.Meeting) bool {
	for _, part := range inner.Parts {
		if !slices.ContainsFunc(outer.Parts, func(p meetingdomain.Part) bool { return p.ContentHash == part.ContentHash }) {
			return false
		}
	}
	return len(inner.Parts) > 0
}

// documentReader adapts the document store to the port internal/meeting/app
// declares, which is narrower: it speaks content hashes and knows nothing about
// keys, directories or buckets.
type documentReader struct{ store docstore.Store }

func (d documentReader) List(ctx context.Context) ([]string, error) {
	return d.store.List(ctx)
}

func (d documentReader) Read(ctx context.Context, hash string) ([]byte, error) {
	return d.store.Read(ctx, hash)
}

type unreadableDocument struct {
	MeetingHash string
	Reason      string
}

// reindexResult is the --json object.
type reindexResult struct {
	SchemaVersion int `json:"schemaVersion"`
	// Extractions is the projections under extractions/ rewritten as notes.
	Extractions *extractionsOutcome `json:"extractions"`
}

func (o extractionsOutcome) summary() string {
	return fmt.Sprintf("%d extractions rewritten as notes, %d Zotero notes restated, %d left in an old shape",
		o.Rewritten, o.Restated, len(o.Left))
}

func renderReindex(ctx context.Context, extractions *extractionsOutcome, asJSON bool, stdout, stderr io.Writer) error {
	if asJSON {
		return console.Result{
			Operation: "corpus-rebuild",
			Status:    console.StatusOK,
			Summary:   extractions.summary(),
			Data:      reindexResult{SchemaVersion: reindexResultVersion, Extractions: extractions},
		}.WriteJSON(stdout)
	}

	out := theme.NewWriter(stderr)
	lines := cliLines(ctx, stderr)
	cli.Writef(out, "%s\n", lines.Result("cappy-corpus", extractions.summary(), ""))
	extractions.render(out, lines)
	return nil
}

// writeUnreadable names every document that produced nothing, wherever the pass
// was asked for. Shared by `search` and `serve`, because a document cappy cannot read is the same finding for each
// and whichever one did not carry its own copy would be the one that stayed
// silent. The projection
// is the argument: the document is missing from the index or from the vault, and
// the sentence says which.
func writeUnreadable(out io.Writer, lines theme.Components, documents []unreadableDocument, projection string) {
	// Sorted so two runs over one store report the same list in the same order.
	unreadable := append([]unreadableDocument{}, documents...)
	sort.Slice(unreadable, func(i, j int) bool { return unreadable[i].MeetingHash < unreadable[j].MeetingHash })
	for _, document := range unreadable {
		cli.Writef(out, "%s\n", lines.Caution("cappy-corpus",
			fmt.Sprintf("%s is in the store and not in the %s: %s", document.MeetingHash, projection, document.Reason)))
	}
}

// unreadableIn adapts the projection's findings to the shape writeUnreadable
// reports.
func unreadableIn(projection meetingapp.Projection) []unreadableDocument {
	documents := make([]unreadableDocument, 0, len(projection.Unreadable))
	for _, document := range projection.Unreadable {
		documents = append(documents, unreadableDocument{MeetingHash: document.Hash, Reason: document.Reason})
	}
	return documents
}

// writeUnreadableCaptures reports the captures that produced no row.
//
// Its own function rather than reindex's writeUnreadable, which reports a
// meeting document missing from a projection somebody can rebuild. This is a
// capture in custody whose record will not decode, which is a different thing
// to be told, and one sentence covering both would say neither.
func writeUnreadableCaptures(out io.Writer, lines theme.Components, captures []intakeapp.UnreadableCapture) {
	// Sorted so two passes over one store report the same list in the same
	// order.
	unreadable := append([]intakeapp.UnreadableCapture{}, captures...)
	sort.Slice(unreadable, func(i, j int) bool { return unreadable[i].Key < unreadable[j].Key })
	for _, capture := range unreadable {
		cli.Writef(out, "%s\n", lines.Caution("cappy-corpus",
			fmt.Sprintf("%s is in custody and its record will not read: %s", capture.Key, capture.Reason)))
	}
}
