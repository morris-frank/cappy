package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	"github.com/morris-frank/cappy/internal/intake/adapter/slack"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
)

// envSlackBaseURL redirects the API endpoint, for a fixture server. Slack has no
// per-workspace host and no legacy alias, so unlike HubSpot's there is no
// operator reason to set this — it exists so an acceptance test can drive the
// whole command without reaching the internet.
const envSlackBaseURL = "CAPPY_SLACK_BASE_URL"

// messagesWatermarkKey is where the capture's position lives, under
// watermarks/ as conversationsWatermarkKey says: a claim about how far cappy
// has read one workspace, so a second source's messages would have their own.
const messagesWatermarkKey = "watermarks/slack-messages.watermark"

// captureMessages is the composition root's messages pipeline: sweep the
// joined channels, take custody of every message found, then move the
// position.
//
// The order is what makes the capture safe to interrupt. Bytes are stored before
// the watermark moves, so a run killed halfway has stored what it stored and the
// next run asks for the whole window again — which costs a re-fetch of bytes the
// store recognises and no lost messages. Moving the position first would trade
// that for a permanent hole.
//
// One watermark for the whole workspace and not one per channel, matching the
// sweep's own fail-fast rule: the sweep either read every joined channel it
// can reach or returned an error, so there is never a state where one channel is behind the
// others. A per-channel watermark would be the right shape only for a sweep that
// continued past a failure, and that is precisely the shape this refuses to be.
//
// There is no lease, for the reasons the conversations capture records: both of
// this command's writes already refuse to lose a race — the artifact store's
// create refuses a name that exists, and the watermark is a compare-and-swap
// that tells the loser rather than overwriting.
func captureMessages(ctx context.Context, run messagesRun) (messagesResult, error) {
	c, err := openMessagesCapture(ctx)
	if err != nil {
		return messagesResult{}, err
	}

	startedAt := time.Now().UTC()
	watermark, err := readWatermark(ctx, c.data, messagesWatermarkKey)
	if err != nil {
		return messagesResult{}, err
	}
	fail := func(err error) (messagesResult, error) {
		recordMessagesRun(ctx, c.recorder, c.runID, startedAt, err)
		return messagesResult{}, err
	}

	connector, sweep, err := sweepMessages(ctx, c, run, watermark)
	if err != nil {
		return fail(err)
	}

	result, err := storeSlackMessages(ctx, custodyOfSlackMessages{
		store:     artifactstore.New(c.data, blocklistPepper()),
		ids:       intakeidgen.New(),
		runID:     c.runID,
		onChanged: run.onChanged,
		at:        startedAt,
		progress:  run.progress,
		connector: connector,
	}, sweep)
	if err != nil {
		return fail(err)
	}

	moved, err := advanceMessagesWatermark(ctx, c.data, watermark, sweep.Watermark)
	if err != nil {
		return fail(err)
	}
	if moved {
		result.Watermark = sweep.Watermark.UTC().Format(time.RFC3339)
	}

	snapshotSlackDirectory(ctx, c)

	recordMessagesRun(ctx, c.recorder, c.runID, startedAt, nil)
	return result, nil
}

// messagesCapture is what one messages run holds open from its first step to
// its last.
type messagesCapture struct {
	client   *slack.Client
	channels []string
	data     objectstore.Store
	recorder *runlogapp.Recorder
	runID    runlogdomain.RunID
}

// openMessagesCapture resolves the workspace and the stores and mints the run
// id. Minted up front: every sidecar records the run that captured it, so the
// id has to exist before the first message is stored and be the same one the
// run log finally holds.
func openMessagesCapture(ctx context.Context) (messagesCapture, error) {
	client, channels, err := newSlackConnector(ctx)
	if err != nil {
		return messagesCapture{}, err
	}
	data, err := dataStore()
	if err != nil {
		return messagesCapture{}, err
	}
	recorder, err := newRecorder()
	if err != nil {
		return messagesCapture{}, err
	}
	runID, err := recorder.NewRunID()
	if err != nil {
		return messagesCapture{}, err
	}
	return messagesCapture{client: client, channels: channels, data: data, recorder: recorder, runID: runID}, nil
}

// sweepMessages reads every joined channel from the watermark (or from the
// start, for --full) and warns of each that went away while it was read. The
// connector is returned with the sweep because it holds the swept bytes.
func sweepMessages(ctx context.Context, c messagesCapture, run messagesRun, watermark time.Time) (*slack.Connector, slack.Sweep, error) {
	run.progress.phase(fmt.Sprintf("reading %d channels", len(c.channels)))

	connector := slack.New(c.client, c.channels)
	sweep, err := connector.Collect(ctx, slack.CutoffFrom(watermark, run.full))
	if err != nil {
		return nil, slack.Sweep{}, err
	}
	for _, channel := range sweep.Unreachable {
		slog.WarnContext(ctx, "slack: a joined channel went away while it was read", "channel", channel)
	}
	return connector, sweep, nil
}

// advanceMessagesWatermark moves the stored position to reached, only after
// every message is stored and only forwards, and reports whether it moved.
//
// The sweep read every reachable channel or returned an error, and every
// message it found is stored, so the position it reached is a position nothing
// is left behind. A zero watermark is an empty sweep, which leaves the stored
// one alone rather than rewinding it to the epoch; a watermark that is not
// newer than the stored one is a --full run re-reading ground already covered.
func advanceMessagesWatermark(ctx context.Context, data objectstore.Store, stored, reached time.Time) (bool, error) {
	if !reached.After(stored) {
		return false, nil
	}
	if err := writeWatermark(ctx, data, messagesWatermarkKey, reached); err != nil {
		return false, err
	}
	return true, nil
}

// snapshotSlackDirectory stores Slack's directory last, and never as the
// capture's failure: the directory only names ids for a reader, and one unread
// leaves the last snapshot drawing them.
func snapshotSlackDirectory(ctx context.Context, c messagesCapture) {
	if names, err := c.client.Directory(ctx); err != nil {
		slog.WarnContext(ctx, "slack: the directory was not read, so names are as last read", "err", err)
	} else if err := writeSlackDirectory(ctx, c.data, names, time.Now(), string(c.runID)); err != nil {
		slog.WarnContext(ctx, "slack: the directory was read and not stored, so names are as last read", "err", err)
	}
}

// custodyOfSlackMessages is what taking custody of one sweep's messages needs.
type custodyOfSlackMessages struct {
	store     artifactstore.Store
	ids       intakeidgen.Generator
	runID     runlogdomain.RunID
	onChanged artifactstore.OnChanged
	at        time.Time
	progress  *captureProgress
	// connector is the one that made the sweep, and it has to be: a message's
	// bytes came back with the listing that discovered it, so they are held by
	// that connector and by nothing else.
	connector *slack.Connector
}

// storeSlackMessages takes custody of every message the sweep found.
//
// The first failure stops the run, and that is the same rule the sweep itself
// obeys rather than a second policy: every channel is read against one
// watermark, so a message quietly skipped here is a hole the position moves past
// and nothing looks behind again. The messages already stored stay stored — they
// are bytes with sidecars beside them, and the next run recognises them.
func storeSlackMessages(ctx context.Context, c custodyOfSlackMessages, sweep slack.Sweep) (messagesResult, error) {
	result := messagesResult{
		Channels: sweep.Channels,
		Messages: len(sweep.Found),
		Outcomes: make(map[string]int),
	}

	total := len(sweep.Found)
	c.progress.phase(fmt.Sprintf("storing %d messages", total))

	for i, message := range sweep.Found {
		c.progress.storing(i+1, total, message.Locator)

		outcome, err := storeSlackMessage(ctx, c, message)
		if err != nil {
			return messagesResult{}, err
		}
		result.Outcomes[string(outcome)]++
	}
	return result, nil
}

// storeSlackMessage hands one message's bytes to the store.
//
// Fetch reads no network: the bytes arrived with the listing that discovered
// them, which is also why a message that reached here from anywhere but a sweep
// is refused rather than stored as zero bytes.
func storeSlackMessage(ctx context.Context, c custodyOfSlackMessages, message slack.Discovered) (artifactstore.Outcome, error) {
	body, err := c.connector.Fetch(ctx, message)
	if err != nil {
		return "", err
	}
	defer func() { _ = body.Close() }()

	intakeID, err := c.ids.NewIntakeID()
	if err != nil {
		return "", err
	}

	stored, err := c.store.Put(ctx, artifactstore.Request{
		IntakeID: intakeID,
		RunID:    intakedomain.RunRef(c.runID),
		Source: intakedomain.Source{
			Kind:    intakedomain.SourceKindSlack,
			Locator: message.Locator,
		},
		ArtifactKind: message.Kind,
		MediaType:    message.MediaType,
		CapturedAt:   c.at,
		Association:  message.Association,
		Body:         body,
		OnChanged:    c.onChanged,
	})
	if err != nil {
		return "", err
	}
	noteStored(ctx, stored)
	return stored.Outcome, nil
}

// newSlackConnector resolves the credential and the channels the bot was
// invited to (slack.Client.Joined), the invitation being the opt-in.
func newSlackConnector(ctx context.Context) (*slack.Client, []string, error) {
	token, err := slack.ResolveToken()
	if err != nil {
		return nil, nil, err
	}
	var opts []slack.Option
	if base := os.Getenv(envSlackBaseURL); base != "" {
		opts = append(opts, slack.WithBaseURL(base))
	}
	client := slack.NewClient(token, opts...)
	channels, err := client.Joined(ctx)
	if err != nil {
		return nil, nil, err
	}
	return client, channels, nil
}

func recordMessagesRun(
	ctx context.Context,
	recorder *runlogapp.Recorder,
	runID runlogdomain.RunID,
	startedAt time.Time,
	runErr error,
) {
	record := runlogapp.Record{
		ID:                runID,
		Tool:              "mario messages",
		InvocationSummary: "cappy-corpus capture pull slack",
		StartedAt:         startedAt,
		FinishedAt:        time.Now().UTC(),
	}

	// A run that cannot be recorded does not undo the work it did: the messages
	// are stored with their sidecars, and failing here would report a successful
	// capture as a failure.
	if runErr != nil {
		_, _ = recorder.RecordFailed(ctx, record, runlogdomain.RunError{Code: "capture_failed", Message: runErr.Error()})
		return
	}
	_, _ = recorder.RecordCompleted(ctx, record)
}
