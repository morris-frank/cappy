package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	"github.com/morris-frank/cappy/internal/intake/adapter/slack"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
)

// huddlesResultVersion versions the nested huddle payload, on the same terms as
// the messages capture's: the envelope around it is shared and schema'd, this is not.
const huddlesResultVersion = 1

// huddlesWatermarkKey is where this capture's position lives — beside the
// message watermark and deliberately not the same key. The two sweeps read the
// same channels and answer different questions about them, and one shared
// position would mean enabling huddle capture could never reach a huddle older
// than the day it was enabled.
const huddlesWatermarkKey = "watermarks/slack-huddles.watermark"

type huddlesRun struct {
	onChanged artifactstore.OnChanged
	full      bool
	progress  *captureProgress
	// invocation is what an operator typed, recorded as the run's invocation
	// summary: the run record is the only place it survives.
	invocation string
}

// huddlesResult is the huddle half of `capture pull slack`'s result, nested
// under its own version (renderMessages).
type huddlesResult struct {
	SchemaVersion int `json:"schemaVersion"`
	Channels      int `json:"channels"`
	// Huddles is every finished huddle the sweep saw, and Notes is how many of
	// them had notes to take. The gap between the two is not a failure: a huddle
	// nobody started notes on, and every huddle held before the feature existed,
	// states no canvas at all.
	Huddles      int            `json:"huddles"`
	Notes        int            `json:"notes"`
	WithoutNotes int            `json:"withoutNotes"`
	Outcomes     map[string]int `json:"outcomes,omitempty"`
	Watermark    string         `json:"watermark,omitempty"`
}

func (r huddlesResult) summary() string {
	return fmt.Sprintf("%d channels read, %d huddles, %d with notes, %d newly captured",
		r.Channels, r.Huddles, r.Notes, r.created())
}

func (r huddlesResult) created() int {
	return r.Outcomes[string(artifactstore.OutcomeCreated)] +
		r.Outcomes[string(artifactstore.OutcomeCaptureNew)]
}

// captureHuddles sweeps the joined channels for finished huddles, takes
// custody of every notes canvas found, then moves the position.
//
// The order is the messages capture's, for the messages capture's reason: bytes
// are stored before the watermark moves, so a run killed halfway re-reads a
// window it already holds rather than leaving a permanent hole.
func captureHuddles(ctx context.Context, run huddlesRun) (huddlesResult, error) {
	client, channels, err := newSlackConnector(ctx)
	if err != nil {
		return huddlesResult{}, err
	}
	data, err := dataStore()
	if err != nil {
		return huddlesResult{}, err
	}
	recorder, err := newRecorder()
	if err != nil {
		return huddlesResult{}, err
	}
	runID, err := recorder.NewRunID()
	if err != nil {
		return huddlesResult{}, err
	}

	startedAt := time.Now().UTC()
	watermark, err := readWatermark(ctx, data, huddlesWatermarkKey)
	if err != nil {
		return huddlesResult{}, err
	}

	run.progress.phase(fmt.Sprintf("reading %d channels for huddles", len(channels)))

	connector := slack.New(client, channels)
	sweep, err := connector.CollectHuddleNotes(ctx, slack.CutoffFrom(watermark, run.full))
	if err != nil {
		recordHuddlesRun(ctx, recorder, runID, startedAt, run.invocation, err)
		return huddlesResult{}, err
	}
	for _, channel := range sweep.Unreachable {
		slog.WarnContext(ctx, "slack: a joined channel went away while it was read", "channel", channel)
	}

	result, err := storeHuddleNotes(ctx, custodyOfSlackMessages{
		store:     artifactstore.New(data, blocklistPepper()),
		ids:       intakeidgen.New(),
		runID:     runlogdomain.RunID(runID),
		onChanged: run.onChanged,
		at:        startedAt,
		progress:  run.progress,
		connector: connector,
	}, sweep)
	if err != nil {
		recordHuddlesRun(ctx, recorder, runID, startedAt, run.invocation, err)
		return huddlesResult{}, err
	}

	if sweep.Watermark.After(watermark) {
		if err := writeWatermark(ctx, data, huddlesWatermarkKey, sweep.Watermark); err != nil {
			recordHuddlesRun(ctx, recorder, runID, startedAt, run.invocation, err)
			return huddlesResult{}, err
		}
		result.Watermark = sweep.Watermark.UTC().Format(time.RFC3339)
	}

	recordHuddlesRun(ctx, recorder, runID, startedAt, run.invocation, nil)
	return result, nil
}

// storeHuddleNotes takes custody of every notes canvas the sweep found.
//
// It hands each one to storeSlackMessage rather than to a loop of its own: the
// custody rules are the artifact store's and the source is the same source, so
// the only thing that differs between a message and a notes canvas is the kind
// and the media type — both of which travel on the Discovered itself.
func storeHuddleNotes(ctx context.Context, c custodyOfSlackMessages, sweep slack.HuddleSweep) (huddlesResult, error) {
	result := huddlesResult{
		Channels:     sweep.Channels,
		Huddles:      sweep.Huddles,
		Notes:        len(sweep.Found),
		WithoutNotes: sweep.WithoutNotes,
		Outcomes:     make(map[string]int),
	}

	total := len(sweep.Found)
	c.progress.phase(fmt.Sprintf("storing %d huddle notes", total))

	for i, notes := range sweep.Found {
		c.progress.storing(i+1, total, notes.Locator)

		outcome, err := storeSlackMessage(ctx, c, notes)
		if err != nil {
			return huddlesResult{}, err
		}
		result.Outcomes[string(outcome)]++
	}
	return result, nil
}

// recordHuddlesRun writes the one run this capture owes.
//
// Its own Tool string, and not `mario messages`: the run log is the only record
// that a capture happened, and two operations reading the same channels under
// one name would make "when were huddle notes last captured" unanswerable. So
// `cappy-corpus capture pull slack`, which runs this capture after its messages,
// writes `mario huddles` beside its own record, and the two questions stay two
// answers.
func recordHuddlesRun(
	ctx context.Context,
	recorder *runlogapp.Recorder,
	runID runlogdomain.RunID,
	startedAt time.Time,
	invocation string,
	runErr error,
) {
	record := runlogapp.Record{
		ID:                runID,
		Tool:              "mario huddles",
		InvocationSummary: invocation,
		StartedAt:         startedAt,
		FinishedAt:        time.Now().UTC(),
	}

	if runErr != nil {
		_, _ = recorder.RecordFailed(ctx, record, runlogdomain.RunError{Code: "capture_failed", Message: runErr.Error()})
		return
	}
	_, _ = recorder.RecordCompleted(ctx, record)
}
