package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/hubspot"
	"github.com/morris-frank/cappy/internal/intake/adapter/zotero"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/theme"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// sweepSources is what a bare `capture pull` runs on the hosted job, in order.
//
// **There is still no `huddles` row, and the huddle notes are still swept.**
// The capture reached the bare sweep on 2026-09-18 by joining the `slack` verb
// rather than by becoming a row of its own — see newMessagesCmd — which keeps
// this list what it has always been: one row per source the job consults, and
// not one row per thing cappy captures. A `huddles` row here would sweep the Slack
// workspace a third time under a second lease against the same rate limit, and
// would make a sweep that failed to reach Slack say so twice.
//
// What the list is no longer is a place anybody argues about huddle notes. The
// decision that kept them out — a summary of a private conversation should not
// start being captured with nobody having chosen it — was answered by the
// operator choosing it, and the argument moved to the verb that now carries
// both halves.
//
// jamie reads the meetings CAPPY_JAMIE_API_KEY reads, a personal key's or a
// workspace key's, and is not consulted where it is unset.
//
// feeds and literature are the rows with no tenant credential: feeds reads
// public documents with none, unless config.toml lists none (sweepFeeds); and
// literature asks public services what config.toml's saved queries name, so a
// host with none did not consult it.
//
// **The `teams` row is `capture pull teams --registered`**: each user who
// opted in at serve's /teams, as themselves, never the tenant-wide app-only
// Graph sweep the organisation retired on 2026-10-20 (archive/tenant-sweep).
// That sweep's artifact half came back on 2026-11-15 as a manual run of this
// job only (`capture pull teams --app-only`, `mise run backfill`), so it is
// still no row here: nothing schedules it.
// A job whose config.toml has no [teams_signin], or no recording domains, did
// not consult it.
//
// hubspot reads the conversations inbox CAPPY_HUBSPOT_TOKEN reads, and is not
// consulted where it is unset. Off the job 2026-10-07 to 2026-11-15, when it
// ran hourly on a workstation; back so the hosted corpus is the only writer.
//
// Extracted from sweep so that list can be asserted without driving its
// sources: the previous shape made "which sources run" checkable only by
// running them.
func sweepSources() []source {
	return []source{
		{verb: "teams", run: sweepTeams},
		{verb: "slack", run: func(ctx context.Context, cmd *cobra.Command, stdout, stderr io.Writer) (*ingestCounts, error) {
			return nil, messages(ctx, cmd, messagesOptions{}, stdout, stderr)
		}},
		{verb: "hubspot", run: sweepHubSpot},
		{verb: "zotero", run: sweepZotero},
		{verb: "jamie", run: sweepJamie},
		{verb: "feeds", run: sweepFeeds},
		{verb: "literature", run: sweepLiterature},
	}
}

// sweepTeams is the registered users' Teams pass as the sweep's first row; a
// host not configured for it did not consult it.
func sweepTeams(ctx context.Context, cmd *cobra.Command, stdout, stderr io.Writer) (*ingestCounts, error) {
	if _, disabled, err := registeredFromConfig(ctx); err != nil {
		return nil, err
	} else if disabled != "" {
		return nil, fmt.Errorf("%w: %s", errNotConsulted, disabled)
	}
	return nil, meetings(ctx, cmd, meetingsOptions{registered: true}, stdout, stderr)
}

// sweepHubSpot is `capture pull hubspot` as a row of the sweep. No token is
// HubSpot not consulted; HubSpot refusing fails this row alone.
func sweepHubSpot(ctx context.Context, cmd *cobra.Command, stdout, stderr io.Writer) (*ingestCounts, error) {
	if _, err := hubspot.ResolveToken(); errors.Is(err, secrets.ErrNotFound) {
		return nil, fmt.Errorf("%w: %w", errNotConsulted, err)
	}
	return nil, conversations(ctx, cmd, conversationsOptions{}, stdout, stderr)
}

// errNotConsulted is a row that read nothing because this host holds no
// credential for it: neither a failure nor a success, so counted as neither.
var errNotConsulted = errors.New("not consulted")

// sweepZotero is `capture pull zotero` as the sweep's second row. No key or no
// group is Zotero not consulted, which is not Zotero failing; a refused key
// fails this row alone.
//
// An idle library — Zotero's 304, nothing modified — is an ok row reading
// nothing, never a failure.
func sweepZotero(ctx context.Context, _ *cobra.Command, stdout, stderr io.Writer) (*ingestCounts, error) {
	if _, _, err := zotero.ResolveCredentials(); errors.Is(err, secrets.ErrNotFound) {
		return nil, fmt.Errorf("%w: %w", errNotConsulted, err)
	}
	result, err := captureZotero(ctx, false)
	if err != nil {
		return nil, err
	}
	counts := &ingestCounts{read: result.Found, captured: newlyHeld(result.Outcomes)}
	if result.Version > 0 {
		counts.watermark = strconv.Itoa(result.Version)
	}
	return counts, renderZotero(ctx, result, zoteroOptions{}, stdout, stderr)
}

// sweepLiterature is `capture pull literature` as a row of the sweep. A host whose
// config.toml saves no [[literature]] query did not consult it, and an invalid
// one fails this row alone.
func sweepLiterature(ctx context.Context, _ *cobra.Command, stdout, stderr io.Writer) (*ingestCounts, error) {
	queries, err := literatureQueries()
	if err != nil {
		return nil, err
	}
	if len(queries) == 0 {
		return nil, fmt.Errorf("%w: no [[literature]] saved query", errNotConsulted)
	}
	result, err := captureLiterature(ctx, queries, time.Now())
	if err != nil {
		return nil, err
	}
	return &ingestCounts{read: result.Found, captured: result.Captured}, renderLiterature(ctx, result, false, stdout, stderr)
}

// source is one row the sweep consults, named as an operator names it.
type source struct {
	verb string
	run  func(ctx context.Context, cmd *cobra.Command, stdout, stderr io.Writer) (*ingestCounts, error)
}

// ingestCounts is what one source's pass came to, for its ingest_run event:
// items read past its position, how many were newly held, and the position it
// left. A row that does not report them — slack, so far — returns
// nil, and the event carries none: unread, never zero.
type ingestCounts struct {
	read, captured int
	watermark      string
}

// newlyHeld counts a custody pass's outcomes that took new bytes.
func newlyHeld(outcomes map[string]int) int {
	return outcomes[string(artifactstore.OutcomeCreated)] + outcomes[string(artifactstore.OutcomeCaptureNew)]
}

// Outcomes of one source in a sweep, as its ingest_run event and its
// sweepRecordKey record name them.
const (
	ingestOK           = corpusapp.SweepOK
	ingestFailed       = corpusapp.SweepFailed
	ingestNotConsulted = corpusapp.SweepNotConsulted
)

// ingestRun logs one source's pass as one structured record, whatever it came
// to, so Cloud Logging can chart and alert per source without parsing the
// prose lines around it. An error is the record's level as well as its field.
func ingestRun(ctx context.Context, trigger, host, verb, outcome string, err error, counts *ingestCounts, took time.Duration) {
	level, reason := slog.LevelInfo, ""
	if err != nil {
		reason = err.Error()
	}
	if outcome == ingestFailed {
		level = slog.LevelError
	}
	attrs := []slog.Attr{
		slog.String("source", verb), slog.String("trigger", trigger), slog.String("host", host),
		slog.String("outcome", outcome), slog.String("error", reason), slog.Int64("duration_ms", took.Milliseconds()),
	}
	if counts != nil {
		attrs = append(attrs, slog.Int("read", counts.read), slog.Int("captured", counts.captured))
		if counts.watermark != "" {
			attrs = append(attrs, slog.String("watermark", counts.watermark))
		}
	}
	slog.LogAttrs(ctx, level, "ingest_run", attrs...)
}

// sweepTrigger names what made this process the hosted sweep, as hostedSweep
// reads it. Whether Cloud Scheduler or `capture sweep` started the job is not
// visible from inside it.
func sweepTrigger() string {
	if os.Getenv(envCloudRunJob) != "" {
		return "cloud_run_job"
	}
	return "mario_profile"
}

// sweep captures from every source, in turn, and reports what it could not
// reach.
//
// **In turn and not concurrently**, which is the one decision in here. Each
// source holds a lease and spends a rate limit that is the service's rather than
// cappy's, and concurrent sweeps make a throttle on one indistinguishable
// from a throttle caused by the others. Serial is also what makes the
// progress output readable, since each source draws its own.
//
// **A failed source does not stop the others.** They are independent sources:
// Zotero being down is not a reason to leave Slack uncaptured, and a sweep
// that stopped at the first failure would make the last source in the list the
// one that never runs. Every failure is named on stderr as it happens, then
// counted.
//
// The exit code is the partial-success rule read one level up — the same rule
// meetingsResult.incomplete applies across a refresh's accounts, applied here
// across the sources. A run that lost some of its work is 0 under
// runtime.Workstation and 1 under Job and Daemon: failing an operator's
// terminal because one source was throttled trains them to stop
// reading exit codes, and not failing it under a scheduler makes most
// sources dark look like a clean sweep. A run where *every* source failed is 1
// under every profile, because that is not partial — nothing happened.
func sweep(ctx context.Context, cmd *cobra.Command, sources []source, stdout, stderr io.Writer) error {
	out := theme.NewWriter(stderr)
	lines := cliLines(ctx, stderr)

	var failed []string
	var first error
	consulted := len(sources)
	trigger, started := sweepTrigger(), time.Now()
	host, _ := os.Hostname()
	record := corpusapp.SweepRecord{StartedAt: started}
	for _, src := range sources {
		// Cancellation is the operator or the host asking, not a source
		// failing, so it stops the sweep rather than counting as one more
		// failure and reporting the rest.
		if err := ctx.Err(); err != nil {
			return err
		}

		cli.Writef(out, "%s\n", lines.Heading("— "+src.verb))
		began := time.Now()
		run, stop := sweepSource(ctx, cmd, src, stdout, stderr)
		if stop != nil {
			return stop
		}
		if run.outcome == ingestNotConsulted {
			consulted--
		}
		// One ERROR record per source cappy could not read, under every
		// profile — including the one whose exit code deliberately stays 0.
		// The exit code answers one audience and the log answers the other;
		// an alert attaches here.
		ingestRun(ctx, trigger, host, src.verb, run.outcome, run.err, run.counts, time.Since(began))
		record.Sources = append(record.Sources, corpusapp.SweptSource{Source: src.verb, Outcome: run.outcome})
		if run.outcome != ingestFailed {
			continue
		}
		cli.Writef(out, "%s\n", lines.Caution("cappy-corpus", src.verb+": "+run.err.Error()))
		failed = append(failed, src.verb)
		if first == nil {
			first = run.err
		}
	}

	// The heartbeat: one record per finished sweep, so a sweep that never ran
	// — a job not scheduled, a container that never started — is an absence
	// an alert on its age can see, where per-source records only say what ran.
	slog.InfoContext(ctx, "ingest_heartbeat", "trigger", trigger, "host", host,
		"sources", len(sources), "consulted", consulted, "failed", len(failed),
		"duration_ms", time.Since(started).Milliseconds())
	record.FinishedAt = time.Now()
	recordSweep(ctx, record)

	return sweepVerdict(failed, consulted, first)
}

// sourceRun is what one source's pass came to: its outcome, the counts it
// reported, and the error it returned, if any.
type sourceRun struct {
	outcome string
	counts  *ingestCounts
	err     error
}

// sweepSource runs one source and classifies what it came to: ok, not
// consulted or failed. A non-nil stop is the sweep's own context ending the
// sweep while the source ran, and is no outcome of the source's.
func sweepSource(ctx context.Context, cmd *cobra.Command, src source, stdout, stderr io.Writer) (run sourceRun, stop error) {
	counts, err := src.run(ctx, cmd, stdout, stderr)
	run = sourceRun{outcome: ingestOK, counts: counts, err: err}
	switch {
	case err == nil:
	case errors.Is(err, errNotConsulted):
		run.outcome = ingestNotConsulted
	case ctx.Err() != nil:
		// Only the sweep's own context stops it. A source's request timing
		// out wraps DeadlineExceeded too, and is that source failing.
		return sourceRun{}, err
	default:
		run.outcome = ingestFailed
	}
	return run, nil
}

// sweepVerdict is the sweep's exit error, from the sources that failed — in
// order, first's error being the first of them — out of those consulted.
func sweepVerdict(failed []string, consulted int, first error) error {
	switch {
	case len(failed) == 0:
		return nil
	case len(failed) == consulted:
		// The first source's own error, unchanged, rather than a count. A
		// sweep where every consulted source failed almost always failed for
		// one reason — no credentials on this host, no network — and the
		// classifier's answer to that reason is more use than "3 of 3" (a
		// source not consulted is in neither count): a missing token stays
		// exit 4 and names the variable, where a counted error would flatten
		// every cause to exit 1.
		return first
	default:
		// A partial loss is a warning, not a failed run: one flaky outside
		// feed should not turn the whole sweep red.
		slog.Warn(fmt.Sprintf("%d of %d sources failed (%s)", len(failed), consulted, strings.Join(failed, ", ")))
		return nil
	}
}
