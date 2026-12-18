package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/theme"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
)

type overrideOptions struct {
	anchors []string
	date    string
	time    string
	reason  string
	revokes string
}

func newOverrideCmd() *cobra.Command {
	var opts overrideOptions

	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "corpus-override")
	cmd.Long = `Record an operator correction to how captures group into meetings, or to
whether a capture is one at all.

Automatic grouping merges on identifiers a source asserted, and on Jamie, Teams
and OneDrive captures of one call that resemble each other (one title or most
attendees, a quarter of an hour apart), never across dates. Where it is wrong,
this is how a person says so:

  link      two captures are one meeting, though no source said so
  separate  an asserted or resembled grouping is wrong
  prefer    this capture is the canonical one of its kind
  date      file a capture no source dated under the day --date names, or with
            --time, assert when the meeting started
  exclude   this capture is not a meeting: it leaves the index, kept in custody
  withdraw  take back the override --revokes names, asserting nothing instead

Anchors are captured-artifact content hashes — a part's contentHash, as the
meeting document carries it — never a meeting document's own hash. link and
separate take two, prefer, date and exclude one, withdraw none. A date places
a quarantined meeting only, never outranks a date a capture resolved, and is
never written into the capture's sidecar; with --time it outranks every
capture's.

Nothing is edited or deleted: a change of mind is a new record naming the one
it supersedes with --revokes, and withdraw is that record with no assertion
of its own. The meetings the record touches are re-assembled
from custody and the index rebuilt, so the correction shows at once; captures
not yet held take it on the assembly that brings them.`

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return recordOverride(cmd.Context(), cmd, args[0], opts, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}

	cmd.Flags().StringArrayVar(&opts.anchors, "anchor", nil,
		"A captured artifact's content hash; given twice for link and separate")
	cmd.Flags().StringVar(&opts.date, "date", "",
		"The day a date override files the capture under, as YYYY-MM-DD")
	cmd.Flags().StringVar(&opts.time, "time", "",
		"The start a date override asserts on --date, as HH:MM in the operator's zone; optional")
	cmd.Flags().StringVar(&opts.reason, "reason", "",
		"Why this correction is right, where it helps a later reader; optional")
	cmd.Flags().StringVar(&opts.revokes, "revokes", "",
		"The hash of the override in force this one supersedes")

	return cmd
}

func newOverridesCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "corpus-overrides")
	cmd.Long = `List the overrides in force, one per line: its hash, kind, anchors and
reason, and the record it revoked or withdrew where it names one. Revoked records stay in
the store and are not listed. Writes nothing.`
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return listOverrides(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	return cmd
}

// recordOverride writes the override, re-assembles what it touches, rebuilds
// the index, and records the run last, carrying the record as its output. The
// run id is minted first because the record carries it.
func recordOverride(ctx context.Context, cmd *cobra.Command, kind string, opts overrideOptions, stdout, stderr io.Writer) error {
	assertion, err := validatedAssertion(cmd, kind, opts)
	if err != nil {
		return err
	}
	data, err := operatorCustody()
	if err != nil {
		return err
	}
	vault, err := vaultRoot()
	if err != nil {
		return err
	}
	recorder, err := newRecorder()
	if err != nil {
		return err
	}
	runID, err := recorder.NewRunID()
	if err != nil {
		return err
	}
	assertion.RunID = string(runID)
	rec := runlogapp.Record{
		ID:                runID,
		Tool:              "mario override",
		InvocationSummary: "cappy-corpus corpus override " + kind,
		StartedAt:         time.Now().UTC(),
	}

	recorded, summary, runErr := assertAndRebuild(ctx, data, vault, assertion, &rec)
	rec.FinishedAt = time.Now().UTC()
	recordOverrideRun(ctx, recorder, rec, runErr)
	if err := overrideExit(cmd, runErr); err != nil {
		return err
	}
	reportOverride(ctx, stdout, stderr, kind, recorded, summary)
	return nil
}

// validatedAssertion is the assertion the flags make, validated before
// anything is resolved, so a typo is exit 2 naming the rule rather than a run
// recorded for work that never started.
func validatedAssertion(cmd *cobra.Command, kind string, opts overrideOptions) (meetingapp.Assertion, error) {
	assertion := meetingapp.Assertion{
		Kind:    meetingdomain.OverrideKind(kind),
		Anchors: opts.anchors,
		Date:    opts.date,
		Time:    opts.time,
		Reason:  opts.reason,
		Revokes: opts.revokes,
	}
	shape := meetingdomain.Override{Kind: assertion.Kind, Anchors: assertion.Anchors, Date: assertion.Date, Time: assertion.Time, Reason: assertion.Reason, Revokes: assertion.Revokes}
	if err := shape.Validate(); err != nil {
		return meetingapp.Assertion{}, cli.InvalidInvocation(cmd, "%s", err)
	}
	return assertion, nil
}

// assertAndRebuild writes the override and rebuilds the meetings it touches,
// adding the record and every edge of the rebuild to rec as it goes, so a run
// failing part way still names what it wrote.
func assertAndRebuild(ctx context.Context, data objectstore.Store, vault string, assertion meetingapp.Assertion, rec *runlogapp.Record) (meetingapp.Recorded, meetingapp.Summary, error) {
	recorded, err := meetingapp.NewOverrides(overrideLedger{overridestore.New(data)}).Assert(ctx, assertion, rec.StartedAt)
	if err != nil {
		return recorded, meetingapp.Summary{}, err
	}
	rec.Outputs = []runlogapp.Artifact{{
		Ref: artifact.Ref{Kind: "meeting-override", Location: recorded.Location, ContentHash: recorded.Override.Hash, MediaType: "application/json"},
	}}
	summary, edges, err := rebuildAffected(ctx, data, vault, recorded.Affected())
	rec.Inputs = edges.Inputs
	rec.Outputs = append(rec.Outputs, edges.Outputs...)
	return recorded, summary, err
}

// recordOverrideRun records the run as completed or failed. A run that cannot
// be recorded does not undo the record, and a failure here must not replace
// the one the operator is being told about.
func recordOverrideRun(ctx context.Context, recorder *runlogapp.Recorder, rec runlogapp.Record, runErr error) {
	if runErr != nil {
		_, _ = recorder.RecordFailed(ctx, rec, runlogdomain.RunError{Code: "override_refused", Message: runErr.Error()})
		return
	}
	_, _ = recorder.RecordCompleted(ctx, rec)
}

// overrideExit maps the run's error to its exit code: a revocation naming no
// held record is exit 2, a record colliding with one in force or a store
// write lost to a race exit 5, anything else returned as it came.
func overrideExit(cmd *cobra.Command, runErr error) error {
	switch {
	case errors.Is(runErr, meetingapp.ErrOverrideRevokesUnknown):
		return cli.InvalidInvocation(cmd, "%s", runErr)
	case errors.Is(runErr, meetingapp.ErrOverrideInForce),
		errors.Is(runErr, meetingapp.ErrOverrideRevoked),
		errors.Is(runErr, objectstore.ErrStale),
		errors.Is(runErr, objectstore.ErrExists):
		return cli.NewExitError(exitConflict, runErr)
	}
	return runErr
}

// reportOverride writes the record's hash alone on stdout, since it is what a
// later --revokes names, and the meetings rebuilt on stderr.
func reportOverride(ctx context.Context, stdout, stderr io.Writer, kind string, recorded meetingapp.Recorded, summary meetingapp.Summary) {
	cli.Writef(stdout, "%s\n", recorded.Override.Hash)
	out, lines := theme.NewWriter(stderr), cliLines(ctx, stderr)
	cli.Writef(out, "%s\n", lines.Result("cappy-corpus", "recorded "+kind+" override", recorded.Override.Hash))
	if len(summary.Assembled) == 0 {
		cli.Writef(out, "%s\n", lines.Note("cappy-corpus", "no capture it names is held yet, so no meeting was rebuilt"))
	}
	for _, row := range summary.Assembled {
		cli.Writef(out, "%s\n", lines.Note("cappy-corpus", "rebuilt "+row.Meeting.Label()))
	}
}

// rebuildAffected re-assembles every meeting holding one of anchors, through
// the refresh's own assembly. Held
// captures only: an anchor custody lacks is applied when it arrives.
func rebuildAffected(ctx context.Context, data objectstore.Store, vault string, anchors []string) (meetingapp.Summary, meetingEdges, error) {
	wanted := make(map[string]bool, len(anchors))
	for _, anchor := range anchors {
		wanted[anchor] = true
	}
	store := artifactstore.New(data, blocklistPepper())
	stored, err := storedMeetingCaptures(ctx, store)
	if err != nil {
		return meetingapp.Summary{}, meetingEdges{}, err
	}
	var captures []meetingdomain.Capture
	for _, row := range stored {
		if !wanted[row.intake.Artifact.ContentHash] {
			continue
		}
		capture, err := toStoredCapture(ctx, store, row)
		if err != nil {
			return meetingapp.Summary{}, meetingEdges{}, err
		}
		captures = append(captures, capture)
	}
	if len(captures) == 0 {
		return meetingapp.Summary{}, meetingEdges{}, nil
	}
	return assembleEdges(ctx, data, vault, captures)
}

func listOverrides(ctx context.Context, stdout, stderr io.Writer) error {
	data, err := operatorCustody()
	if err != nil {
		return err
	}
	entries, err := meetingapp.NewOverrides(overrideLedger{overridestore.New(data)}).InForce(ctx)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		cli.Writef(theme.NewWriter(stderr), "%s\n", cliLines(ctx, stderr).Note("cappy-corpus", "no override is in force"))
		return nil
	}
	for _, entry := range entries {
		o := entry.Override
		line := fmt.Sprintf("%s\t%s\t%s\t%s", o.Hash, strings.TrimSpace(string(o.Kind)+" "+o.Date+" "+o.Time), strings.Join(o.Anchors, ","), o.Reason)
		verb := "revokes"
		if o.Kind == meetingdomain.OverrideWithdraw {
			verb = "withdraws"
		}
		switch {
		case entry.Revoked != nil:
			line += fmt.Sprintf("\t%s %s (%s)", verb, entry.Revoked.Hash, entry.Revoked.Kind)
		case o.Revokes != "":
			line += fmt.Sprintf("\t%s %s (not held)", verb, o.Revokes)
		}
		cli.Writef(stdout, "%s\n", line)
	}
	return nil
}

// overrideLedger adapts the override store to meeting/app's port, which knows
// no path and no adapter's sentinel.
type overrideLedger struct{ store overridestore.Store }

func (l overrideLedger) List(ctx context.Context) ([]meetingdomain.Override, error) {
	return l.store.List(ctx)
}

func (l overrideLedger) Put(ctx context.Context, override meetingdomain.Override) (meetingapp.OverrideWritten, error) {
	result, err := l.store.Put(ctx, override)
	if errors.Is(err, overridestore.ErrExists) {
		err = fmt.Errorf("%w: %w", meetingapp.ErrOverrideInForce, err)
	}
	return meetingapp.OverrideWritten{Hash: result.Hash, Location: result.Path}, err
}
