package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/theme"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
)

// newTranscriptCmd builds `cappy-corpus corpus transcript`: the operator filing
// a transcript made of a recording custody holds, `cappy recording
// transcribe`'s note as it wrote it. This binary transcribes nothing
// (TestBinaryLinks): the worker does, and the note's frontmatter carries its
// model and the recording's hash, so the bytes filed say what they are.
func newTranscriptCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "corpus-transcript")
	cmd.Long = `File a transcript of a recording hosted custody holds, and rebuild its meeting.

  cappy recording transcribe call.mp4 > call.md
  cappy-corpus corpus transcript sha256:<recording> call.md

The recording is named by its content hash, a part's contentHash as the
meeting document carries it. The transcript is taken into custody under the
recording's date and the keys it carries, so it joins the recording's
meeting as the keys say; a recording no source keyed (a local file) is joined
by a link override naming the two, recorded beside it. Either way the meeting
is re-assembled and the index rebuilt.`
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return fileRecordingTranscript(cmd.Context(), cmd, args[0], args[1], cmd.ErrOrStderr())
	}
	return cmd
}

// fileRecordingTranscript takes path into custody beside recording, links the
// two where no key will, and rebuilds what they touch, recording one run.
func fileRecordingTranscript(ctx context.Context, cmd *cobra.Command, recording, path string, stderr io.Writer) error {
	body, err := os.ReadFile(path) //nolint:gosec // the operator's own file, named on the command line
	if err != nil {
		return cli.InvalidInvocation(cmd, "%s", err)
	}
	read, err := readTranscript(path, body, time.Now().UTC())
	if err != nil {
		return cli.InvalidInvocation(cmd, "%s", err)
	}
	data, err := operatorCustody()
	if err != nil {
		return err
	}
	vault, err := vaultRoot()
	if err != nil {
		return err
	}
	store := artifactstore.New(data, blocklistPepper())
	stored, err := storedMeetingCaptures(ctx, store)
	if err != nil {
		return err
	}
	var held *intakedomain.Intake
	for _, row := range stored {
		if row.intake.Artifact.ContentHash == recording && row.intake.Artifact.Kind == string(meetingdomain.KindRecording) {
			held = &row.intake
			break
		}
	}
	if held == nil {
		return cli.InvalidInvocation(cmd, "custody holds no recording %s", recording)
	}
	if held.Association.OccurredAt.IsZero() {
		return cli.InvalidInvocation(cmd, "recording %s resolves no date: date its meeting first (corpus override date)", recording)
	}

	recorder, err := newRecorder()
	if err != nil {
		return err
	}
	runID, err := recorder.NewRunID()
	if err != nil {
		return err
	}
	rec := runlogapp.Record{
		ID:                runID,
		Tool:              "mario transcript",
		InvocationSummary: "cappy-corpus corpus transcript " + recording + " " + filepath.Base(path),
		StartedAt:         time.Now().UTC(),
	}
	ctx, listed := collectArrivals(ctx)
	labels, runErr := takeRecordingTranscript(ctx, store, data, vault, *held, path, read.mediaType, body, &rec)
	listed()
	rec.FinishedAt = time.Now().UTC()
	if runErr != nil {
		_, _ = recorder.RecordFailed(ctx, rec, runlogdomain.RunError{Code: "transcript_refused", Message: runErr.Error()})
		return overrideExit(cmd, runErr)
	}
	_, _ = recorder.RecordCompleted(ctx, rec)
	out, lines := theme.NewWriter(stderr), cliLines(ctx, stderr)
	for _, label := range labels {
		cli.Writef(out, "%s\n", lines.Note("cappy-corpus", "rebuilt "+label))
	}
	return nil
}

// takeRecordingTranscript puts the bytes into custody under the recording's
// date and keys, the restatement takeTranscript makes, links a keyless
// recording to them, and rebuilds the meetings either touches.
func takeRecordingTranscript(ctx context.Context, store artifactstore.Store, data objectstore.Store, vault string, held intakedomain.Intake, path, mediaType string, body []byte, rec *runlogapp.Record) ([]string, error) {
	keyed := held.Association.PairKey != "" || held.Association.OccurrenceKey != ""
	filed, err := takeTranscript(ctx, store, rec.ID, path, mediaType, body, meetingHeld{dated: intakedomain.Association{
		PairKey:             held.Association.PairKey,
		OccurrenceKey:       held.Association.OccurrenceKey,
		OccurredAt:          held.Association.OccurredAt,
		OccurredAtSource:    held.Association.OccurredAtSource,
		OccurredAtPrecision: held.Association.OccurredAtPrecision,
	}})
	if err != nil {
		return nil, err
	}
	noteStored(ctx, filed)
	anchors := []string{held.Artifact.ContentHash, filed.Intake.Artifact.ContentHash}
	if !keyed {
		_, err := meetingapp.NewOverrides(overrideLedger{overridestore.New(data)}).Assert(ctx, meetingapp.Assertion{
			Kind:    meetingdomain.OverrideLink,
			Anchors: anchors,
			Reason:  fmt.Sprintf("the transcript %s was made of this recording", filepath.Base(path)),
			RunID:   string(rec.ID),
		}, rec.StartedAt)
		if err != nil {
			return nil, err
		}
	}
	summary, edges, err := rebuildAffected(ctx, data, vault, anchors)
	rec.Inputs, rec.Outputs = edges.Inputs, edges.Outputs
	var labels []string
	for _, row := range summary.Assembled {
		labels = append(labels, row.Meeting.Label())
	}
	return labels, err
}
