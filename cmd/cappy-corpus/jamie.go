package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/theme"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
)

// envJamieBaseURL redirects the API endpoint, for a fixture server alone.
const envJamieBaseURL = "CAPPY_JAMIE_BASE_URL"

// jamieWatermarkKey is the capture's own position: the latest startTime the
// last completed pass listed.
const jamieWatermarkKey = "watermarks/jamie.watermark"

// newJamieCmd builds `cappy-corpus capture pull jamie`: the meetings the holder
// of CAPPY_JAMIE_API_KEY recorded with Jamie, each held once as Jamie's own
// JSON and assembled as a meeting its attendees read. A bare `capture pull`
// runs it too: see sweepJamie.
func newJamieCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "capture-pull-jamie")
	cli.Reads(cmd, string(intakedomain.SourceKindJamie), jamie.KindTranscript)
	var verbose bool
	var refetch []string
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false,
		"Name every step and meeting as it is held, instead of a progress indicator")
	cmd.Flags().StringSliceVar(&refetch, "refetch", nil,
		"Read these held meeting IDs again, capturing changed bytes beside the held ones")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		_, err := pullJamie(cmd.Context(), cmd.ErrOrStderr(), verbose, refetch)
		return err
	}
	return cmd
}

// pullJamie is one pass reported while it runs, its live line taken back
// before the summary is printed.
func pullJamie(ctx context.Context, stderr io.Writer, verbose bool, refetch []string) (jamieResult, error) {
	progress := newMeetingsProgress(stderr, verbose, theme.GlyphsFrom(ctx))
	defer progress.stop()
	result, err := captureJamie(ctx, refetch, progress)
	if err != nil {
		return result, err
	}
	progress.stop()
	renderJamie(ctx, result, stderr)
	return result, nil
}

// sweepJamie is `capture pull jamie` as a row of the sweep. No key is Jamie
// not consulted; Jamie refusing fails this row alone.
func sweepJamie(ctx context.Context, _ *cobra.Command, _, stderr io.Writer) (*ingestCounts, error) {
	if _, err := jamie.ResolveKey(); errors.Is(err, secrets.ErrNotFound) {
		return nil, fmt.Errorf("%w: %w", errNotConsulted, err)
	}
	result, err := pullJamie(ctx, stderr, false, nil)
	if err != nil {
		return nil, err
	}
	hidden, err := hideWithdrawnJamie(ctx)
	if err != nil {
		return nil, err
	}
	if hidden > 0 {
		cli.Writef(theme.NewWriter(stderr), "%s\n", cliLines(ctx, stderr).Note("cappy-corpus", fmt.Sprintf("hid %d meetings Jamie no longer serves", hidden)))
	}
	counts := &ingestCounts{read: result.listed, captured: result.captured}
	if !result.watermark.IsZero() {
		counts.watermark = result.watermark.Format(time.RFC3339)
	}
	return counts, nil
}

// jamieResult is what one pass came to.
type jamieResult struct {
	listed, captured int
	meetings         []string
	watermark        time.Time
	// skipped names each meeting held behind a transcript that parses into no
	// timed turns, with the reason — data cappy cannot read, reported rather
	// than allowed to fail the pass.
	skipped []string
	// held is the custody key each meeting the pass fetched is held at now,
	// by Jamie id: a skipped one has none.
	held map[string]string
}

// captureJamie takes custody of each meeting not yet held, assembles them,
// and only then moves the watermark, so a pass killed
// halfway lists the same window again.
//
// refetch names held meetings to read again: one captured before Jamie had
// written its transcript is otherwise never asked for again.
func captureJamie(ctx context.Context, refetch []string, progress *meetingsProgress) (jamieResult, error) {
	api, err := jamieClient()
	if err != nil {
		return jamieResult{}, err
	}
	vault, err := vaultRoot()
	if err != nil {
		return jamieResult{}, err
	}
	return captureJamieTo(ctx, api, vault, "cappy-corpus capture pull jamie", refetch, progress)
}

// captureJamieTo is captureJamie's pass with its vault and invocation stated:
// `capture pull jamie`'s, or serve's Jamie webhook's, which states no vault.
func captureJamieTo(ctx context.Context, api jamie.API, vault, invocation string, refetch []string, progress *meetingsProgress) (jamieResult, error) {
	run, err := openJamieRun(vault, invocation)
	if err != nil {
		return jamieResult{}, err
	}
	startedAt := time.Now().UTC()
	ctx, listed := collectArrivals(ctx)
	defer listed()
	result, edges, err := jamiePass(ctx, api, run.data, run.vault, run.id, startedAt, refetch, progress)
	run.record(ctx, startedAt, edges, err)
	return result, err
}

// jamieClient is the Jamie API as the key's holder, at the fixture server
// envJamieBaseURL names where one does.
func jamieClient() (*jamie.Client, error) {
	key, err := jamie.ResolveKey()
	if err != nil {
		return nil, err
	}
	var opts []jamie.Option
	if base := os.Getenv(envJamieBaseURL); base != "" {
		opts = append(opts, jamie.WithBaseURL(base))
	}
	return jamie.NewClient(key, opts...), nil
}

// jamieRun is where one pass writes and the run it is recorded as.
type jamieRun struct {
	data       objectstore.Store
	vault      string
	invocation string
	recorder   *runlogapp.Recorder
	id         runlogdomain.RunID
}

// openJamieRun opens the data store and the run recorder, and mints the
// pass's run ID.
func openJamieRun(vault, invocation string) (jamieRun, error) {
	data, err := dataStore()
	if err != nil {
		return jamieRun{}, err
	}
	recorder, err := newRecorder()
	if err != nil {
		return jamieRun{}, err
	}
	id, err := recorder.NewRunID()
	if err != nil {
		return jamieRun{}, err
	}
	return jamieRun{data: data, vault: vault, invocation: invocation, recorder: recorder, id: id}, nil
}

// record writes the pass as completed, or failed with passErr. A run that
// cannot be recorded does not undo the captures it stored.
func (r jamieRun) record(ctx context.Context, startedAt time.Time, edges meetingEdges, passErr error) {
	record := runlogapp.Record{
		ID:                r.id,
		Tool:              "mario jamie",
		InvocationSummary: r.invocation,
		StartedAt:         startedAt,
		FinishedAt:        time.Now().UTC(),
		Inputs:            edges.Inputs,
		Outputs:           edges.Outputs,
	}
	if passErr != nil {
		_, _ = r.recorder.RecordFailed(ctx, record, runlogdomain.RunError{Code: "capture_failed", Message: passErr.Error()})
		return
	}
	_, _ = r.recorder.RecordCompleted(ctx, record)
}

// jamiePass is one pass: list from the watermark, hold each meeting not yet
// held, assemble what it held, and only then move the watermark.
func jamiePass(ctx context.Context, api jamie.API, data objectstore.Store, vault string, runID runlogdomain.RunID, at time.Time, refetch []string, progress *meetingsProgress) (jamieResult, meetingEdges, error) {
	watermark, err := readWatermark(ctx, data, jamieWatermarkKey)
	if err != nil {
		return jamieResult{}, meetingEdges{}, err
	}
	store := artifactstore.New(data, blocklistPepper())
	sweep, err := collectJamieSweep(ctx, api, store, watermark, runID, at, refetch, progress)
	if err != nil {
		return jamieResult{}, meetingEdges{}, err
	}

	result := jamieResult{listed: sweep.Listed}
	captures, err := holdJamieMeetings(ctx, store, sweep.Meetings, runID, at, progress, &result)
	if err != nil {
		return jamieResult{}, meetingEdges{}, err
	}

	var edges meetingEdges
	if len(captures) > 0 {
		if result.meetings, edges, err = assembleJamie(ctx, data, vault, captures, progress); err != nil {
			return jamieResult{}, edges, err
		}
	}

	if result.watermark, err = advanceJamieWatermark(ctx, data, watermark, sweep.Newest); err != nil {
		return jamieResult{}, edges, err
	}
	return result, edges, nil
}

// collectJamieSweep lists the meetings changed since the watermark that are
// not yet held, fetching each, then appends a fresh read of each refetched
// one. A blocked meeting counts as held, so it is never fetched.
func collectJamieSweep(ctx context.Context, api jamie.API, store artifactstore.Store, watermark time.Time, runID runlogdomain.RunID, at time.Time, refetch []string, progress *meetingsProgress) (jamie.Sweep, error) {
	progress.phase("listing Jamie meetings")
	sweep, err := jamie.Collect(ctx, api, watermark, func(id string) (bool, error) {
		req := jamieRequest(runID, at, id)
		if blocked, err := store.Blocked(ctx, req.Source); err != nil || blocked {
			return blocked, err
		}
		// Latest, so a meeting whose first capture a refetch superseded
		// still counts as held.
		_, held, err := store.HeldLatest(ctx, req)
		return held, err
	})
	if err != nil {
		return jamie.Sweep{}, err
	}
	for _, id := range refetch {
		body, err := api.Meeting(ctx, id)
		if err != nil {
			return jamie.Sweep{}, err
		}
		sweep.Meetings = append(sweep.Meetings, jamie.Fetched{ID: id, Body: body})
	}
	return sweep, nil
}

// advanceJamieWatermark writes newest as the watermark when it is past the
// one the pass listed from, and returns what it wrote: the zero time when the
// watermark stays.
func advanceJamieWatermark(ctx context.Context, data objectstore.Store, watermark, newest time.Time) (time.Time, error) {
	if !newest.After(watermark) {
		return time.Time{}, nil
	}
	if err := writePosition(ctx, data, jamieWatermarkKey, []byte(newest.UTC().Format(time.RFC3339)+"\n")); err != nil {
		return time.Time{}, err
	}
	return newest, nil
}

// jamieRequest is the custody request naming one Jamie meeting. Changed bytes
// capture beside the held ones rather than failing the pass: Jamie's meeting
// JSON carries fields that move between reads, and a listing that overlaps a
// page boundary fetches one meeting twice — an unattended pull that refused
// would abort behind bytes it already holds a version of.
func jamieRequest(runID runlogdomain.RunID, at time.Time, id string) artifactstore.Request {
	return artifactstore.Request{
		RunID:        intakedomain.RunRef(runID),
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindJamie, Locator: jamie.Locator(id)},
		ArtifactKind: jamie.KindTranscript,
		MediaType:    jamie.MediaType,
		CapturedAt:   at,
		OnChanged:    artifactstore.OnChangedCapture,
	}
}

// holdJamieMeetings takes custody of each fetched meeting, a meeting that
// does not decode failing the pass before it is stored, and returns each as
// a capture with its turns, counting into result how many it newly captured,
// which it skipped and where each is held.
//
// A meeting whose transcript parses but holds no timed turns is skipped and
// named, not failed: the bytes are Jamie's own data defect (a bare "@" is a
// real one), and failing the pass would store nothing behind it and re-fetch
// every meeting on every retry. A decode failure still fails the pass — that
// is Jamie's envelope changing, which the adapter must hear about.
func holdJamieMeetings(ctx context.Context, store artifactstore.Store, fetched []jamie.Fetched, runID runlogdomain.RunID, at time.Time, progress *meetingsProgress, result *jamieResult) ([]meetingdomain.Capture, error) {
	ids := intakeidgen.New()
	var captures []meetingdomain.Capture
	result.held = map[string]string{}
	for n, f := range fetched {
		progress.holding(n+1, len(fetched), intakedomain.SourceKindJamie, f.ID)
		meeting, err := jamie.Decode(f.Body)
		if err != nil {
			return nil, fmt.Errorf("meeting %s: %w", f.ID, err)
		}
		utterances, err := jamieUtterances(meeting)
		if err != nil {
			result.skipped = append(result.skipped, fmt.Sprintf("%s (%v)", f.ID, err))
			continue
		}
		req := jamieRequest(runID, at, f.ID)
		if req.IntakeID, err = ids.NewIntakeID(); err != nil {
			return nil, err
		}
		req.Association = meeting.Association()
		req.Body = bytes.NewReader(f.Body)
		stored, err := store.Put(ctx, req)
		if err != nil {
			return nil, err
		}
		noteStored(ctx, stored)
		if stored.Outcome == artifactstore.OutcomeCreated || stored.Outcome == artifactstore.OutcomeCaptureNew {
			result.captured++
		}
		result.held[f.ID] = stored.Key
		capture := fromIntake(stored.Intake)
		capture.Utterances = utterances
		captures = append(captures, capture)
	}
	return captures, nil
}

// assembleJamie assembles the captures into meetings and returns each
// assembled meeting's label.
func assembleJamie(ctx context.Context, data objectstore.Store, vault string, captures []meetingdomain.Capture, progress *meetingsProgress) ([]string, meetingEdges, error) {
	progress.phase(fmt.Sprintf("assembling %d meetings", len(captures)))
	summary, edges, err := assembleEdges(ctx, data, vault, captures)
	if err != nil {
		return nil, edges, err
	}
	var labels []string
	for _, row := range summary.Assembled {
		labels = append(labels, row.Meeting.Label())
	}
	return labels, edges, nil
}

// jamieUtterances is a Jamie meeting's transcript as the meeting reads it,
// every turn timed.
func jamieUtterances(meeting jamie.Meeting) ([]meetingdomain.Utterance, error) {
	turns, err := jamie.Turns(meeting.Transcript)
	if err != nil {
		return nil, err
	}
	utterances := make([]meetingdomain.Utterance, 0, len(turns))
	for _, turn := range turns {
		utterances = append(utterances, meetingdomain.Utterance{Speaker: turn.Speaker, Text: turn.Text, Timed: true, Start: turn.Start, End: turn.End})
	}
	return utterances, nil
}

func renderJamie(ctx context.Context, result jamieResult, stderr io.Writer) {
	out := theme.NewWriter(stderr)
	lines := cliLines(ctx, stderr)
	cli.Writef(out, "%s\n", lines.Result("cappy-corpus", fmt.Sprintf("%d meetings listed, %d newly captured", result.listed, result.captured), ""))
	for _, s := range result.skipped {
		cli.Writef(out, "%s\n", lines.Note("cappy-corpus", "skipped meeting "+s))
	}
	for _, label := range result.meetings {
		cli.Writef(out, "%s\n", lines.Note("cappy-corpus", "assembled "+label))
	}
	if result.watermark.IsZero() {
		cli.Writef(out, "%s\n", lines.Note("cappy-corpus", "the watermark did not move"))
		return
	}
	cli.Writef(out, "%s\n", lines.Note("cappy-corpus", "watermark at "+result.watermark.Format(time.RFC3339)))
}

// withdrawnReason is the exclude a meeting Jamie withdrew is hidden under.
const withdrawnReason = "withdrawn in Jamie: absent from its listing, and meetings.get answers 404"

// hideWithdrawnJamie hides each held meeting Jamie no longer serves behind an
// exclude override per capture, so it leaves the corpus while its bytes stay
// in custody, and a withdraw of the override brings it back. It answers how
// many meetings it hid. The sweep runs it, not every pass: it lists all of
// Jamie.
func hideWithdrawnJamie(ctx context.Context) (int, error) {
	api, err := jamieClient()
	if err != nil {
		return 0, err
	}
	vault, err := vaultRoot()
	if err != nil {
		return 0, err
	}
	run, err := openJamieRun(vault, "cappy-corpus capture pull (Jamie withdrawals)")
	if err != nil {
		return 0, err
	}
	startedAt := time.Now().UTC()
	hidden, edges, err := hideWithdrawn(ctx, api, run.data, run.vault, run.id, startedAt)
	if err != nil || hidden > 0 {
		run.record(ctx, startedAt, edges, err)
	}
	return hidden, err
}

func hideWithdrawn(ctx context.Context, api jamie.API, data objectstore.Store, vault string, runID runlogdomain.RunID, at time.Time) (int, meetingEdges, error) {
	ledger := overrideLedger{overridestore.New(data)}
	shown, err := shownJamieCaptures(ctx, data, ledger)
	if err != nil {
		return 0, meetingEdges{}, err
	}
	gone, err := jamie.Withdrawn(ctx, api, slices.Sorted(maps.Keys(shown)))
	if err != nil || len(gone) == 0 {
		return 0, meetingEdges{}, err
	}
	anchors, err := excludeWithdrawn(ctx, meetingapp.NewOverrides(ledger), gone, shown, runID, at)
	if err != nil {
		return 0, meetingEdges{}, err
	}
	_, edges, err := rebuildAffected(ctx, data, vault, anchors)
	return len(gone), edges, err
}

// shownJamieCaptures answers each held Jamie meeting's captures still in the
// corpus, by Jamie id: those no in-force exclude hides.
func shownJamieCaptures(ctx context.Context, data objectstore.Store, ledger overrideLedger) (map[string][]string, error) {
	store := artifactstore.New(data, blocklistPepper())
	keys, err := store.List(ctx, intakedomain.SourceKindJamie)
	if err != nil {
		return nil, err
	}
	held, err := readCaptures(ctx, store, keys)
	if err != nil {
		return nil, err
	}
	overrides, err := ledger.List(ctx)
	if err != nil {
		return nil, err
	}
	excluded := map[string]bool{}
	for _, o := range meetingdomain.InForce(overrides) {
		if o.Kind == meetingdomain.OverrideExclude {
			excluded[o.Anchors[0]] = true
		}
	}
	shown := map[string][]string{}
	for _, c := range held {
		id, ok := strings.CutPrefix(c.intake.Source.Locator, "jamie/meetings/")
		if hash := c.intake.Artifact.ContentHash; ok && !excluded[hash] {
			shown[id] = append(shown[id], hash)
		}
	}
	return shown, nil
}

// excludeWithdrawn asserts one exclude per shown capture of each gone
// meeting, in Jamie's order, and answers the captures it hid.
func excludeWithdrawn(ctx context.Context, overridesFor meetingapp.Overrides, gone []string, shown map[string][]string, runID runlogdomain.RunID, at time.Time) ([]string, error) {
	var anchors []string
	for _, id := range gone {
		for _, hash := range shown[id] {
			assertion := meetingapp.Assertion{Kind: meetingdomain.OverrideExclude, Anchors: []string{hash}, Reason: withdrawnReason, RunID: string(runID)}
			if _, err := overridesFor.Assert(ctx, assertion, at); err != nil {
				return nil, fmt.Errorf("hide withdrawn meeting %s: %w", id, err)
			}
			anchors = append(anchors, hash)
		}
	}
	return anchors, nil
}
