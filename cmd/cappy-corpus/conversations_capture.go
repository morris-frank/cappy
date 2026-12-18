package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/hubspot"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	runlogidgen "github.com/morris-frank/cappy/internal/runlog/adapter/idgen"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
)

// envHubSpotBaseURL redirects the API endpoint, for an account pinned to the
// legacy api.hubapi.com host and for a fixture server. One variable and not two,
// unlike the Graph pair: a private app token is a bearer credential with no
// token endpoint, so there is no second host to name.
const envHubSpotBaseURL = "CAPPY_HUBSPOT_BASE_URL"

// conversationsWatermarkKey is where the capture's position lives. Every
// capture keeps its position under watermarks/, named source first, and never
// beside its captures: a position is coordination state, not custody, and a
// prefix per source held that one object and nothing else. The source in the
// name is the claim the position makes, how far cappy has read one portal's
// inbox, so a second source's conversations would have their own.
const conversationsWatermarkKey = "watermarks/hubspot-conversations.watermark"

// captureConversations is the composition root's conversations pipeline: sweep
// the inbox, take custody of every message it found, then move the position.
//
// The order is what makes the capture safe to interrupt. Bytes are stored before
// the watermark moves, so a run killed halfway has stored what it stored and the
// next run asks for the whole window again — which costs a re-fetch of bytes the
// store recognises and no lost messages. Moving the position first would trade
// that for a permanent hole.
//
// There is no lease, where the meetings refresh takes one. The refresh holds a
// lease because it publishes: two runs writing the same note is a conflict
// nothing downstream can adjudicate. This command only takes custody, and both
// of its writes already refuse to lose a race — the artifact store's create
// refuses a name that exists and converges on the sidecar beside it, and the
// watermark is a compare-and-swap that tells the loser rather than overwriting.
// The one lease key available would have to be derived from the token, since no
// payload cappy reads carries the portal id, and a lease named after a
// credential is worse than the race it prevents.
func captureConversations(ctx context.Context, run conversationsRun) (conversationsResult, error) {
	client, err := newHubSpotClient()
	if err != nil {
		return conversationsResult{}, err
	}
	data, err := dataStore()
	if err != nil {
		return conversationsResult{}, err
	}
	recorder := runlogapp.NewRecorder(runlogidgen.New(), runstore.New(data))
	// Minted up front: every sidecar records the run that captured it, so the id
	// has to exist before the first message is stored and be the same one the
	// run log finally holds.
	runID, err := recorder.NewRunID()
	if err != nil {
		return conversationsResult{}, err
	}

	startedAt := time.Now().UTC()
	watermark, err := readWatermark(ctx, data, conversationsWatermarkKey)
	if err != nil {
		return conversationsResult{}, err
	}

	run.progress.phase("reading the inbox")

	connector := hubspot.New(client)
	sweep, err := connector.Collect(ctx, hubspot.CutoffFrom(watermark, run.full))
	if err != nil {
		recordConversationsRun(ctx, recorder, runID, startedAt, err)
		return conversationsResult{}, err
	}

	result, err := storeMessages(ctx, custodyOfMessages{
		store:     artifactstore.New(data, blocklistPepper()),
		ids:       intakeidgen.New(),
		runID:     runlogdomain.RunID(runID),
		onChanged: run.onChanged,
		at:        startedAt,
		progress:  run.progress,
		connector: connector,
	}, sweep)
	if err != nil {
		recordConversationsRun(ctx, recorder, runID, startedAt, err)
		return conversationsResult{}, err
	}

	// Moved only now, and only forwards. The sweep read the whole window or
	// returned an error, and every message it found is stored, so the position it
	// reached is a position nothing is left behind. A zero watermark is an empty
	// sweep, which leaves the stored one alone rather than rewinding it to the
	// epoch; a watermark that is not newer than the stored one is a --full run
	// re-reading ground already covered.
	if sweep.Watermark.After(watermark) {
		if err := writeWatermark(ctx, data, conversationsWatermarkKey, sweep.Watermark); err != nil {
			recordConversationsRun(ctx, recorder, runID, startedAt, err)
			return conversationsResult{}, err
		}
		result.Watermark = sweep.Watermark.UTC().Format(time.RFC3339)
	}

	recordConversationsRun(ctx, recorder, runID, startedAt, nil)
	return result, nil
}

// custodyOfMessages is what taking custody of one sweep's messages needs.
type custodyOfMessages struct {
	store     artifactstore.Store
	ids       intakeidgen.Generator
	runID     runlogdomain.RunID
	onChanged artifactstore.OnChanged
	at        time.Time
	progress  *captureProgress
	// connector is the one that made the sweep, and it has to be: a message's
	// bytes came back with the listing that discovered it, so they are held by
	// that connector and by nothing else.
	connector *hubspot.Connector
}

// storeMessages takes custody of every message the sweep found.
//
// The first failure stops the run, and that is the same rule the sweep itself
// obeys rather than a second policy: the whole inbox is read against one
// watermark, so a message quietly skipped here is a hole the position moves past
// and nothing looks behind again. The messages already stored stay stored —
// they are bytes with sidecars beside them, and the next run recognises them.
func storeMessages(ctx context.Context, c custodyOfMessages, sweep hubspot.Sweep) (conversationsResult, error) {
	result := conversationsResult{
		Threads:  sweep.Threads,
		Messages: len(sweep.Found),
		Outcomes: make(map[string]int),
	}

	total := len(sweep.Found)
	c.progress.phase(fmt.Sprintf("storing %d messages", total))

	for i, message := range sweep.Found {
		c.progress.storing(i+1, total, message.Locator)

		outcome, err := storeMessage(ctx, c, message)
		if err != nil {
			return conversationsResult{}, err
		}
		result.Outcomes[string(outcome)]++
	}
	return result, nil
}

// storeMessage hands one message's bytes to the store.
//
// Fetch reads no network: the bytes arrived with the listing that discovered
// them, which is also why a message that reached here from anywhere but a sweep
// is refused rather than stored as zero bytes.
func storeMessage(ctx context.Context, c custodyOfMessages, message hubspot.Discovered) (artifactstore.Outcome, error) {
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
			Kind:    intakedomain.SourceKindHubSpot,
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

func newHubSpotClient() (*hubspot.Client, error) {
	token, err := hubspot.ResolveToken()
	if err != nil {
		return nil, err
	}

	var opts []hubspot.Option
	if base := os.Getenv(envHubSpotBaseURL); base != "" {
		opts = append(opts, hubspot.WithBaseURL(base))
	}
	return hubspot.NewClient(token, opts...), nil
}

func recordConversationsRun(
	ctx context.Context,
	recorder *runlogapp.Recorder,
	runID runlogdomain.RunID,
	startedAt time.Time,
	runErr error,
) {
	record := runlogapp.Record{
		ID:                runID,
		Tool:              "mario conversations",
		InvocationSummary: "cappy-corpus capture pull hubspot",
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
