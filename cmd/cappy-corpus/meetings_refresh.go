package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	"github.com/morris-frank/cappy/internal/intake/adapter/onedrive"
	"github.com/morris-frank/cappy/internal/intake/adapter/teams"
	intakeapp "github.com/morris-frank/cappy/internal/intake/app"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/lease"

	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/note"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/publish/adapter/vault"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
)

// Endpoint overrides. Microsoft runs sovereign clouds on different hosts —
// graph.microsoft.us with login.microsoftonline.us, and others — so an operator
// in one of them needs to say so. The two are separate variables because they
// are separate hosts, and a single one would send a bearer token to whichever
// of them the other setting named.
const (
	envGraphBaseURL  = "CAPPY_MSGRAPH_BASE_URL"
	envGraphLoginURL = "CAPPY_MSGRAPH_LOGIN_URL"
)

// refreshMeetings is the composition root's meetings pipeline: discover, take
// custody, assemble, publish.
//
// The order is not arbitrary. Bytes are stored before they are parsed, so a
// transcript cappy cannot understand is still a transcript cappy has. The
// canonical document is written before the note, so the note never points at a
// document that is not there.
func refreshMeetings(ctx context.Context, run meetingsRun) (meetingsResult, error) {
	meter := newSweepMeter()
	// Deferred rather than written at the end of the happy path: a sweep that
	// failed halfway spent its time somewhere too, and that is the run somebody
	// is usually asking about.
	defer meter.report(ctx)

	r, err := openRefresh(run, meter)
	if err != nil {
		return meetingsResult{}, err
	}
	holding, err := r.hold(ctx)
	if err != nil {
		return meetingsResult{}, err
	}
	defer func() {
		// Released even when the run was interrupted: it stopped, so nothing is
		// writing, and the next run should not wait out an expiry to learn that.
		// A release that fails costs one expiry and nothing else.
		_ = holding.Release(context.WithoutCancel(ctx))
	}()

	startedAt := time.Now().UTC()
	zone, cutoffs, err := r.window(ctx, startedAt, run)
	if err != nil {
		return meetingsResult{}, err
	}

	result, edges, err := r.sweep(ctx, run, holding, zone, cutoffs, startedAt)
	if err != nil {
		// Recorded as failed with what it read and wrote so far.
		recordMeetingsRun(ctx, r.recorder, r.runID, startedAt, edges, err)
		return meetingsResult{}, err
	}
	if err := r.advanceWatermark(ctx, result, startedAt); err != nil {
		return meetingsResult{}, err
	}
	recordMeetingsRun(ctx, r.recorder, r.runID, startedAt, edges, nil)
	return result, nil
}

// meetingsRefresh is what one refresh opened before its first write: where it
// reads Graph and keeps custody, the watermark it moves, and the run it records.
type meetingsRefresh struct {
	graph        *msgraph.Client
	tenant       string
	watermarkKey string
	data         objectstore.Store
	recorder     *runlogapp.Recorder
	runID        runlogdomain.RunID
	meter        *sweepMeter
}

// openRefresh opens the Graph client, unless the registered users are each read
// as themselves, then the stores and the recorder.
func openRefresh(run meetingsRun, meter *sweepMeter) (*meetingsRefresh, error) {
	r := &meetingsRefresh{watermarkKey: meetingsWatermarkKey, meter: meter}
	var err error
	if run.registered != nil {
		r.tenant, r.watermarkKey = run.registered.tenant, meetingsRegisteredWatermarkKey
	} else {
		if run.appOnly {
			r.watermarkKey = meetingsAppOnlyWatermarkKey
		}
		if r.graph, r.tenant, err = newGraphClient(meter, run.appOnly); err != nil {
			return nil, err
		}
	}
	if r.data, err = dataStore(); err != nil {
		return nil, err
	}
	if r.recorder, err = newRecorder(); err != nil {
		return nil, err
	}
	// Minted up front: every sidecar records the run that captured it, so the
	// id has to exist before the first fetch and be the same one the run log
	// finally holds.
	if r.runID, err = r.recorder.NewRunID(); err != nil {
		return nil, err
	}
	return r, nil
}

// hold takes the tenant's lease. Taken before the first Graph request and held
// through custody, publication and the watermark, because every one of those
// is a write two runs would make at once. One refresh at a time is the
// command's contract; this is what makes it true rather than hoped for.
func (r *meetingsRefresh) hold(ctx context.Context) (*lease.Lease, error) {
	return lease.Acquire(ctx, r.data, leaseKey(r.tenant), string(r.runID))
}

// window reads the watermark and the operator's zone, and the cutoffs a run
// started at startedAt reads from.
func (r *meetingsRefresh) window(ctx context.Context, startedAt time.Time, run meetingsRun) (*time.Location, teams.Cutoffs, error) {
	watermark, err := readWatermark(ctx, r.data, r.watermarkKey)
	if err != nil {
		return nil, teams.Cutoffs{}, err
	}
	zone, err := operatorZone()
	if err != nil {
		return nil, teams.Cutoffs{}, err
	}
	return zone, refreshCutoffs(startedAt, watermark, run), nil
}

// sweep discovers, takes custody, then assembles and publishes, returning the
// edges it reached even when it failed, for the run log.
func (r *meetingsRefresh) sweep(
	ctx context.Context,
	run meetingsRun,
	holding *lease.Lease,
	zone *time.Location,
	cutoffs teams.Cutoffs,
	startedAt time.Time,
) (meetingsResult, meetingEdges, error) {
	// enter names a phase to the operator and to the meter alike.
	enter := func(phase, source string) {
		run.progress.phase(phase)
		r.meter.phase(phase, source)
	}

	found, err := discoverMeetings(ctx, run, r.graph, zone, cutoffs, startedAt, r.meter, enter)
	if err != nil {
		return meetingsResult{}, meetingEdges{}, err
	}

	result, captures, err := takeCustody(ctx, custody{
		store:     artifactstore.New(r.data, blocklistPepper()),
		ids:       intakeidgen.New(),
		runID:     r.runID,
		appOnly:   run.appOnly,
		onChanged: run.onChanged,
		at:        startedAt,
		progress:  run.progress,
		meter:     r.meter,
		holding:   holding,
	}, found)
	if err != nil {
		return meetingsResult{}, meetingEdges{}, err
	}

	edges, err := assembleAndPublish(ctx, r.data, run.vault, captures, &result, enter)
	if err != nil {
		return meetingsResult{}, edges, err
	}
	return result, edges, nil
}

// advanceWatermark moves the watermark to startedAt, only when nothing failed.
// A failed organizer holds meetings cappy has not seen, and moving the
// watermark past them would mean the next run never asks for them again — the
// two-day overlap covers a slow publish, not a whole missed account.
func (r *meetingsRefresh) advanceWatermark(ctx context.Context, result meetingsResult, startedAt time.Time) error {
	if failed, _ := result.tally(); failed != 0 {
		return nil
	}
	return writeWatermark(ctx, r.data, r.watermarkKey, startedAt)
}

// refreshCutoffs is the window a refresh reads: the watermark's, or --force's
// initial ones.
func refreshCutoffs(startedAt, watermark time.Time, run meetingsRun) teams.Cutoffs {
	if !run.since.IsZero() {
		// An operator-stated cutoff replaces both windows, and it is the only
		// way to reach back past them. --force re-reads the *initial* windows,
		// which are deliberately short for recordings; without this, the first
		// run to write a watermark would put every drive recording older than
		// that window permanently out of reach, since every later run starts
		// from the watermark less the overlap.
		return teams.Cutoffs{Transcripts: run.since, Recordings: run.since}
	}
	return teams.CutoffsFrom(startedAt, watermark, run.force)
}

// discoverMeetings is the refresh's discovery: the registered users each as
// themselves, or the operator's (or app-only tenant's) Teams and then drives.
func discoverMeetings(
	ctx context.Context,
	run meetingsRun,
	graph *msgraph.Client,
	zone *time.Location,
	cutoffs teams.Cutoffs,
	startedAt time.Time,
	meter *sweepMeter,
	enter func(phase, source string),
) ([]sourceAccount, error) {
	enter(phaseTenant, string(intakedomain.SourceKindTeams))

	if run.registered != nil {
		return run.registered.collect(ctx, cutoffs, startedAt, run.progress, graphOptions(meter))
	}
	opts := []teams.Option{teams.WithProgress(run.progress)}
	if run.appOnly {
		opts = append(opts, teams.WithAppOnly())
	}
	connector := teams.New(graph, opts...)
	accounts, err := connector.Collect(ctx, cutoffs)
	if err != nil {
		return nil, err
	}

	enter(phaseDrives, string(intakedomain.SourceKindOneDrive))

	// The same accounts the Teams sweep just read, and deliberately not a
	// second directory query: one run reads one tenant, and asking twice would
	// let the two sweeps disagree about who is in it. A drive is read even for
	// an organizer whose Teams collections failed — the two are separate
	// permissions on separate services, and one being unavailable says nothing
	// about the other.
	drives := onedrive.New(graph, zone, onedrive.WithProgress(run.progress))
	driveAccounts, err := drives.Collect(ctx, organizersOf(accounts), cutoffs.Recordings)
	if err != nil {
		return nil, err
	}
	return append(fromTeams(connector, accounts), fromDrives(drives, driveAccounts)...), nil
}

// assembleAndPublish assembles and publishes this run's captures into result.
// Its edges are what the run read and wrote, failed or not.
func assembleAndPublish(
	ctx context.Context,
	data objectstore.Store,
	vaultDir string,
	captures []meetingdomain.Capture,
	result *meetingsResult,
	enter func(phase, source string),
) (meetingEdges, error) {
	enter(phaseAssemble, "")

	summary, edges, err := assembleEdges(ctx, data, vaultDir, captures)
	if err != nil {
		return edges, err
	}
	result.Meetings = summary.Meetings()
	result.Published = summary.Published()
	result.Notes = summarizeOutcomes(summary.Outcomes())
	return edges, nil
}

// newGraphClient also reports the tenant the credentials resolved to, which is
// what a run excludes another run within.
func newGraphClient(meter *sweepMeter, appOnly bool) (*msgraph.Client, string, error) {
	resolve := msgraph.ResolveCredentials
	if appOnly {
		resolve = msgraph.ResolveAppCredentials
	}
	creds, err := resolve()
	if err != nil {
		return nil, "", err
	}
	if !appOnly {
		if creds.Tokens, err = graphTokens(); err != nil {
			return nil, "", err
		}
	}

	opts := graphOptions(meter)
	if base := os.Getenv(envGraphBaseURL); base != "" {
		opts = append(opts, msgraph.WithBaseURL(base))
	}
	if login := os.Getenv(envGraphLoginURL); login != "" {
		opts = append(opts, msgraph.WithLoginURL(login))
	}
	return msgraph.New(creds, opts...), creds.TenantID, nil
}

// graphOptions wires the meter into a Graph client. It is wired here rather
// than inside the transport: counting calls and the time a 429 held them is
// the composition root's question, and an adapter that reported it would be
// one that had opinions about why it is slow.
func graphOptions(meter *sweepMeter) []msgraph.Option {
	return []msgraph.Option{
		msgraph.WithCallObserver(meter.graphCall),
		msgraph.WithHTTPClient(httpx.New(httpx.WithThrottleObserver(meter.throttled))),
	}
}

// leaseKey is where one tenant's refreshes exclude each other.
//
// Keyed by tenant, because two tenants sharing a data root have no reason to
// block each other. The storage namespace is not in the key: it is the store the
// key is written into, and a key cannot meaningfully name the place it lives.
//
// The tenant is digested rather than spelled out. It is operator-supplied, a key
// is one path segment, and the holder in the record is a run id the run log can
// be searched for — which is what an operator with a stuck lease actually needs.
func leaseKey(tenant string) string {
	digest := strings.TrimPrefix(contenthash.String(tenant), "sha256:")
	return path.Join("meetings", digest[:16]+".lease")
}

// custody is what taking custody of one tenant's artifacts needs.
type custody struct {
	store     artifactstore.Store
	ids       intakeidgen.Generator
	runID     runlogdomain.RunID
	appOnly   bool
	onChanged artifactstore.OnChanged
	at        time.Time
	progress  *meetingsProgress
	// meter measures the fetch phase: which source's bytes, and how many.
	meter *sweepMeter
	// holding is the run's lease, renewed as the loop goes. A refresh of a large
	// tenant outlives any expiry short enough to make a crashed run cheap.
	holding *lease.Lease
}

// discovered is one artifact from any source, in the shape taking custody
// needs. The connectors keep their own types: this is the seam where two
// adapters' vocabularies become one loop, and adding a third source means
// adding a converter here rather than touching the loop.
type discovered struct {
	sourceKind  intakedomain.SourceKind
	kind        string
	locator     string
	mediaType   string
	association intakedomain.Association
	// quickXorHash is what Graph stated for a drive item before any byte of it
	// moved, and empty for everything else.
	quickXorHash string
	// fetch is bound to the connector that found this artifact, which is what
	// lets one loop stream bytes from two adapters without knowing about
	// either.
	fetch func(context.Context) (io.ReadCloser, error)
}

// sourceAccount is what one source found for one account. One organizer
// therefore appears once per source: Teams answering and the drive failing are
// two different facts about the same person, and folding them into a single row
// would have to discard one of them.
type sourceAccount struct {
	source string
	upn    string
	status string
	reason string
	found  []discovered
}

func fromTeams(connector *teams.Connector, accounts []teams.AccountResult) []sourceAccount {
	rows := make([]sourceAccount, 0, len(accounts))
	for _, account := range accounts {
		row := sourceAccount{
			source: string(intakedomain.SourceKindTeams),
			upn:    account.Organizer.UPN,
			status: statusOf(string(account.Status)),
			reason: account.Reason,
		}
		for _, artifact := range account.Discovered {
			row.found = append(row.found, discovered{
				sourceKind:  intakedomain.SourceKindTeams,
				kind:        artifact.Kind,
				locator:     artifact.Locator,
				mediaType:   artifact.MediaType,
				association: artifact.Association,
				fetch: func(ctx context.Context) (io.ReadCloser, error) {
					return connector.Fetch(ctx, artifact)
				},
			})
		}
		rows = append(rows, row)
	}
	return rows
}

func fromDrives(connector *onedrive.Connector, accounts []onedrive.AccountResult) []sourceAccount {
	rows := make([]sourceAccount, 0, len(accounts))
	for _, account := range accounts {
		row := sourceAccount{
			source: string(intakedomain.SourceKindOneDrive),
			upn:    account.Organizer.UPN,
			status: statusOf(string(account.Status)),
			reason: account.Reason,
		}
		for _, artifact := range account.Discovered {
			row.found = append(row.found, discovered{
				sourceKind:   intakedomain.SourceKindOneDrive,
				kind:         artifact.Kind,
				locator:      artifact.Locator,
				mediaType:    artifact.MediaType,
				association:  artifact.Association,
				quickXorHash: artifact.QuickXorHash,
				fetch: func(ctx context.Context) (io.ReadCloser, error) {
					return connector.Fetch(ctx, artifact)
				},
			})
		}
		rows = append(rows, row)
	}
	return rows
}

// organizersOf names the accounts the drive sweep reads: the ones the Teams
// sweep already resolved, in the same order.
func organizersOf(accounts []teams.AccountResult) []onedrive.Organizer {
	organizers := make([]onedrive.Organizer, 0, len(accounts))
	for _, account := range accounts {
		organizers = append(organizers, onedrive.Organizer{
			ID:   account.Organizer.ID,
			UPN:  account.Organizer.UPN,
			Name: account.Organizer.Name,
		})
	}
	return organizers
}

// takeCustody fetches and stores every discovered artifact, and translates each
// into the meeting context's own vocabulary.
//
// The translation is the composition root's job by design: intake's facts and
// meeting's facts are different types on purpose, and this is the one place
// where "what the source said" becomes "what cappy believes".
//
// The order and the concurrency are deliberately not this function's.
// intakeapp.Register plans them and intakeapp.Fetcher runs them, because they
// are rules rather than wiring and a rule in a main package is a rule nothing
// outside that package can test. What stays here is everything that needs a
// type an adapter owns: which failure is which, and what a stored artifact
// becomes.
func takeCustody(
	ctx context.Context,
	c custody,
	accounts []sourceAccount,
) (meetingsResult, []meetingdomain.Capture, error) {
	rows := accountRows(accounts)
	artifacts, registrations := register(accounts)
	held, outcome, err := fetchRegistered(ctx, c, accounts, artifacts, registrations)
	if err != nil {
		return meetingsResult{}, nil, err
	}
	result, captures := tallyCustody(rows, artifacts, registrations, held, outcome)
	return result, captures, nil
}

// accountRows starts one summary row per account from what discovery said of
// it, before any bytes move.
func accountRows(accounts []sourceAccount) []meetingsAccount {
	rows := make([]meetingsAccount, len(accounts))
	for i, account := range accounts {
		rows[i] = meetingsAccount{
			Account: account.upn,
			Source:  account.source,
			Status:  account.status,
			Reason:  account.reason,
		}
	}
	return rows
}

// fetchRegistered runs the fetcher over the registered plan and returns what
// it took, indexed by artifact, beside the fetcher's outcome.
func fetchRegistered(
	ctx context.Context,
	c custody,
	accounts []sourceAccount,
	artifacts []discovered,
	registrations []intakeapp.Registration,
) ([]meetingdomain.Capture, intakeapp.Outcome, error) {
	plan := intakeapp.Register(len(accounts), registrations)

	hashes, err := heldQuickXorHashes(ctx, c.store)
	if err != nil {
		return nil, intakeapp.Outcome{}, err
	}

	// Indexed by artifact rather than appended as fetches finish, so what
	// assembly receives is discovery order and not the order a tenant happened
	// to answer in. Fetching several at once would otherwise make two runs over
	// an unchanged tenant assemble from two different orderings.
	held := make([]meetingdomain.Capture, len(artifacts))

	outcome, err := custodyFetcher(c, accounts, artifacts, registrations, held, hashes).Run(ctx, plan)
	if err != nil {
		return nil, intakeapp.Outcome{}, err
	}
	return held, outcome, nil
}

// custodyFetcher wires intakeapp.Fetcher's hooks to this run's custody: Take
// stores an artifact into held at its own index and records its hash, Held
// asks that hash set, and the rest report to the lease, progress and meter.
func custodyFetcher(
	c custody,
	accounts []sourceAccount,
	artifacts []discovered,
	registrations []intakeapp.Registration,
	held []meetingdomain.Capture,
	hashes *quickXorHashes,
) intakeapp.Fetcher {
	return intakeapp.Fetcher{
		Take: func(ctx context.Context, item int) error {
			capture, hash, err := store(ctx, c, artifacts[item])
			if err != nil {
				return err
			}
			// One writer per index, so this needs no lock of its own.
			held[item] = capture
			hashes.add(hash)
			return nil
		},
		// The drive wave is last, so a Teams recording this run took is
		// already in the set when its drive copy is asked about.
		Held: func(item int) bool {
			return hashes.has(artifacts[item].quickXorHash)
		},
		Classify: classifyCustody(c.appOnly),
		// The lease, renewed before each artifact is handed out. A Lease is one
		// run's and is not safe for concurrent use, which is why this is the
		// dispatcher's job and not a worker's.
		Checkpoint: c.holding.Renew,
		Starting: func(started, total, item int) {
			c.progress.fetching(started, total, accounts[registrations[item].Account].upn, artifacts[item])
		},
		EnteringWave: func(wave intakeapp.Wave, items int) {
			c.progress.phase(fmt.Sprintf("fetching %d %s", items, wave))
			// Sourceless, unlike the collection phases. A wave fetches from
			// whichever sources hold artifacts of that cost class, several at
			// once, so a 429 taken during one of them cannot honestly be
			// charged to a service. The bytes still can, and are: store counts
			// them against the source that produced them.
			c.meter.phase(phaseOf(wave), "")
		},
	}
}

// classifyCustody is classifyFetch for one run's access mode: under app-only
// access a Graph 404 fails the organizer rather than vanishing one artifact.
func classifyCustody(appOnly bool) func(error) intakeapp.Fault {
	return func(err error) intakeapp.Fault {
		if appOnly {
			if status, ok := msgraph.Status(err); ok && status == 404 {
				return intakeapp.FaultAccount
			}
		}
		return classifyFetch(err)
	}
}

// tallyCustody reads the fetch's outcome into the run's result: the captures
// in discovery order, each account's row and count, and the per-kind and
// drive-recording totals.
func tallyCustody(
	rows []meetingsAccount,
	artifacts []discovered,
	registrations []intakeapp.Registration,
	held []meetingdomain.Capture,
	outcome intakeapp.Outcome,
) (meetingsResult, []meetingdomain.Capture) {
	var captures []meetingdomain.Capture
	fetched := map[string]int{}
	for item, taken := range outcome.Taken {
		if !taken {
			continue
		}
		captures = append(captures, held[item])
		rows[registrations[item].Account].Artifacts++
		// Counted by kind as well as by account: the summary's funnel says
		// what a note was assembled from, and a per-organizer total cannot
		// tell a transcript from a recording.
		fetched[artifacts[item].kind]++
	}

	for i := range rows {
		if err := outcome.Failed[i]; err != nil {
			rows[i].Status, rows[i].Reason = accountFailed, err.Error()
			continue
		}
		// Said out loud on an otherwise successful organizer. An artifact that
		// silently went missing is indistinguishable from one that never
		// existed, and the operator is the only one who can tell.
		if outcome.Vanished[i] > 0 && rows[i].Status == accountOK {
			rows[i].Reason = fmt.Sprintf("%d artifacts were gone before cappy could fetch them", outcome.Vanished[i])
		}
	}

	split := splitDriveRecordings(artifacts, held, outcome.Taken)
	for _, skipped := range outcome.Held {
		if skipped {
			split.Held++
		}
	}
	return meetingsResult{Accounts: rows, Artifacts: fetched, DriveRecordings: split}, captures
}

// splitDriveRecordings counts what the drive sweep took against what the Teams
// route took, by content hash. It reads what custody recorded and changes none
// of it.
func splitDriveRecordings(artifacts []discovered, held []meetingdomain.Capture, taken []bool) driveRecordings {
	viaTeams := map[string]bool{}
	for item, artifact := range artifacts {
		if taken[item] && artifact.sourceKind == intakedomain.SourceKindTeams && artifact.kind == teams.KindRecording {
			viaTeams[held[item].ContentHash] = true
		}
	}
	var split driveRecordings
	for item, artifact := range artifacts {
		if !taken[item] || artifact.sourceKind != intakedomain.SourceKindOneDrive || artifact.kind != onedrive.KindRecording {
			continue
		}
		if viaTeams[held[item].ContentHash] {
			split.ViaTeams++
		} else {
			split.DriveOnly++
		}
	}
	return split
}

// register is the one pass over everything discovery found, and it happens
// before any bytes move. It flattens both sources' rows into one list and says,
// per artifact, whose it is and what it costs — which is all the plan needs and
// deliberately less than the fetch needs.
//
// The two slices are parallel on purpose: the plan travels in indices, so
// nothing under internal/intake ever holds a connector's closure, and the
// artifact an index names is still the one this function registered.
func register(accounts []sourceAccount) ([]discovered, []intakeapp.Registration) {
	var (
		artifacts     []discovered
		registrations []intakeapp.Registration
	)
	for i, account := range accounts {
		for _, artifact := range account.found {
			artifacts = append(artifacts, artifact)
			registrations = append(registrations, intakeapp.Registration{
				Account: i,
				Wave:    waveOfArtifact(artifact),
			})
		}
	}
	return artifacts, registrations
}

// waveOf asks both connectors' vocabularies rather than one, even though the
// two constants spell the same word today. They are separate adapters and
// either is free to rename its kinds; a comparison against one of them would
// then quietly put the other source's recordings ahead of everybody's
// transcripts.
func waveOf(kind string) intakeapp.Wave {
	if kind == teams.KindRecording || kind == onedrive.KindRecording {
		return intakeapp.WaveRecordings
	}
	return intakeapp.WaveTranscripts
}

// waveOfArtifact puts a drive recording behind every Teams one, so a drive
// copy of a recording Teams already gave cappy is recognised before it is
// downloaded.
func waveOfArtifact(artifact discovered) intakeapp.Wave {
	if artifact.sourceKind == intakedomain.SourceKindOneDrive && artifact.kind == onedrive.KindRecording {
		return intakeapp.WaveDriveRecordings
	}
	return waveOf(artifact.kind)
}

// quickXorHashes is the set of QuickXorHashes custody holds, grown as the run
// takes more: added to by the fetch workers, read by the dispatcher.
type quickXorHashes struct {
	mu   sync.Mutex
	seen map[string]bool
}

func (h *quickXorHashes) add(hash string) {
	if hash == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seen[hash] = true
}

func (h *quickXorHashes) has(hash string) bool {
	if hash == "" {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.seen[hash]
}

// heldQuickXorHashes reads the hash of every Teams and OneDrive capture in
// custody, its sidecars read concurrently by readCaptures. A capture taken
// before the hash was recorded carries none, so its drive twin is still
// downloaded once more.
func heldQuickXorHashes(ctx context.Context, store artifactstore.Store) (*quickXorHashes, error) {
	held := &quickXorHashes{seen: map[string]bool{}}
	for _, kind := range []intakedomain.SourceKind{intakedomain.SourceKindTeams, intakedomain.SourceKindOneDrive} {
		keys, err := store.List(ctx, kind)
		if err != nil {
			return nil, err
		}
		read, err := readCaptures(ctx, store, keys)
		if err != nil {
			return nil, err
		}
		for _, row := range read {
			held.add(row.intake.Artifact.QuickXorHash)
		}
	}
	return held, nil
}

// classifyFetch reads a failed fetch. Telling the three apart needs msgraph's
// and the artifact store's own error types, which is exactly why it is here:
// intake/app owns what each fault does and could not own what each one looks
// like without importing an adapter.
func classifyFetch(err error) intakeapp.Fault {
	status, ok := msgraph.Status(err)
	switch {
	case errors.Is(err, artifactstore.ErrBlocked):
		// Purged on purpose: one artifact skipped, as a vanished one is.
		return intakeapp.FaultVanished
	case errors.Is(err, artifactstore.ErrChanged):
		// Changed bytes are a decision for the operator, not for one
		// organizer's share of the plan: the whole run stops and says so.
		return intakeapp.FaultRun
	case ok && status == 404:
		// A 404 between discovery and fetch is one artifact that Teams deleted
		// while cappy was working — retention expiring on an old transcript,
		// most often. It says nothing about the organizer, so failing them for
		// it would discard the artifacts that are still there and hold the
		// watermark back for the whole tenant.
		return intakeapp.FaultVanished
	default:
		// Anything else is this organizer's problem.
		return intakeapp.FaultAccount
	}
}

// store takes custody of one artifact and answers the QuickXorHash custody now
// holds for it: Graph's for a drive item, measured over the bytes for a Teams
// recording, so the drive copy of that recording is not downloaded after it.
func store(ctx context.Context, c custody, artifact discovered) (meetingdomain.Capture, string, error) {
	// A blocked artifact is never fetched; classifyFetch counts it as vanished.
	if blocked, err := c.store.Blocked(ctx, intakedomain.Source{Kind: artifact.sourceKind, Locator: artifact.locator}); err != nil || blocked {
		if err == nil {
			err = artifactstore.ErrBlocked
		}
		return meetingdomain.Capture{}, "", err
	}
	body, err := artifact.fetch(ctx)
	if err != nil {
		return meetingdomain.Capture{}, "", err
	}
	defer func() { _ = body.Close() }()
	body = c.meter.count(string(artifact.sourceKind), artifact.kind, body)

	intakeID, err := c.ids.NewIntakeID()
	if err != nil {
		return meetingdomain.Capture{}, "", err
	}

	stored, err := c.store.Put(ctx, artifactstore.Request{
		IntakeID:            intakeID,
		RunID:               intakedomain.RunRef(c.runID),
		Source:              intakedomain.Source{Kind: artifact.sourceKind, Locator: artifact.locator},
		ArtifactKind:        artifact.kind,
		MediaType:           artifact.mediaType,
		CapturedAt:          c.at,
		Association:         artifact.association,
		Body:                body,
		OnChanged:           c.onChanged,
		QuickXorHash:        artifact.quickXorHash,
		MeasureQuickXorHash: artifact.sourceKind == intakedomain.SourceKindTeams && artifact.kind == teams.KindRecording,
	})
	if err != nil {
		return meetingdomain.Capture{}, "", err
	}
	noteStored(ctx, stored)
	if c.appOnly && artifact.sourceKind == intakedomain.SourceKindTeams &&
		(stored.Outcome == artifactstore.OutcomeUnchanged || stored.Outcome == artifactstore.OutcomeSkipped) {
		held := stored.Intake.Readers(slackid.Directory{})
		current := (intakedomain.Intake{Association: artifact.association}).Readers(slackid.Directory{})
		slices.Sort(held)
		slices.Sort(current)
		// A held complete roster is the occurrence's own and is kept: Graph
		// answers a recurring meeting with the series' current roster. Only a
		// held capture with no readers needs a correction.
		switch {
		case len(held) == 0 && len(current) > 0:
			return meetingdomain.Capture{}, "", errors.New("teams: held capture has no reader identities; a correction is required")
		case !slices.Equal(held, current):
			slog.WarnContext(ctx, "teams: held capture keeps its readers", "locator", artifact.locator,
				"held", held, "current", current)
		}
	}

	capture, err := toCapture(ctx, c, stored, artifact)
	return capture, stored.Intake.Artifact.QuickXorHash, err
}

// toCapture is fromIntake over the intake custody just wrote, with a
// transcript's words read back through the store that holds it.
func toCapture(ctx context.Context, c custody, stored artifactstore.Result, artifact discovered) (meetingdomain.Capture, error) {
	capture := fromIntake(stored.Intake)
	if artifact.kind != teams.KindTranscript {
		// A recording is retained, not read. Reading it here would pull
		// hundreds of megabytes back off disk to learn nothing.
		return capture, nil
	}

	utterances, err := parseTranscript(ctx, c.store, stored)
	if err != nil {
		return meetingdomain.Capture{}, err
	}
	capture.Utterances = utterances
	return capture, nil
}

// parseTranscript reads the transcript back through the store that holds it.
//
// Through the store and not off stored.Path: hosted, the path is a gs:// URL
// that no file reader can open, and a run that read it off the filesystem would
// fail every transcript while still storing every one of them — which is exactly
// what it did until the hosted acceptance run caught it.
func parseTranscript(ctx context.Context, store artifactstore.Store, stored artifactstore.Result) ([]meetingdomain.Utterance, error) {
	data, err := store.Read(ctx, stored.Key)
	if err != nil {
		return nil, fmt.Errorf("read transcript %s: %w", stored.Path, err)
	}
	utterances, err := vttUtterances(data)
	if err != nil {
		return nil, fmt.Errorf("parse transcript %s: %w", stored.Path, err)
	}
	return utterances, nil
}

// operatorZone is the zone a calendar date resolves in. Two callers need it —
// assembly, and the drive connector reading a wall clock out of a filename —
// and they must agree, or a recording and its transcript could land on
// different days.
//
// A missing zone database is not a reason to file meetings in UTC without
// saying so: this binary embeds tzdata, so this only fails if the name itself
// is wrong, and then it should be loud.
func operatorZone() (*time.Location, error) {
	zone, err := time.LoadLocation(meetingdomain.DefaultZone)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", meetingdomain.DefaultZone, err)
	}
	return zone, nil
}

func assemble(ctx context.Context, data objectstore.Store, vaultDir string, captures []meetingdomain.Capture) (meetingapp.Summary, error) {
	summary, _, err := assembleEdges(ctx, data, vaultDir, captures)
	return summary, err
}

// assembleEdges is assemble, also answering what it read and wrote.
func assembleEdges(ctx context.Context, data objectstore.Store, vaultDir string, captures []meetingdomain.Capture) (meetingapp.Summary, meetingEdges, error) {
	return assembleFrom(ctx, data, vaultDir, captures, &heldCaptures{store: artifactstore.New(data, blocklistPepper())})
}

// assembleFrom is assembleEdges over held, custody as this pass reads it.
func assembleFrom(ctx context.Context, data objectstore.Store, vaultDir string, captures []meetingdomain.Capture, held *heldCaptures) (meetingapp.Summary, meetingEdges, error) {
	zone, err := operatorZone()
	if err != nil {
		return meetingapp.Summary{}, meetingEdges{}, err
	}
	notes, err := noteStore(vaultDir)
	if err != nil {
		return meetingapp.Summary{}, meetingEdges{}, err
	}

	lexicon, err := teamLexicon()
	if err != nil {
		return meetingapp.Summary{}, meetingEdges{}, err
	}

	documents := docstore.New(data)
	written := &writtenNotes{}
	var publisher meetingapp.NotePublisher = noNotes{}
	if notes != nil {
		written.Store = notes
		publisher = notePublisher{note.New(vault.New(written)).WithLexicon(lexicon)}
	}
	projecting := &projectingDocuments{documentStore: documentStore{documents}}
	assembler := meetingapp.New(
		projecting,
		publisher,
		overridestore.New(data),
		held,
		zone,
	)
	if !servedArrival(ctx) {
		assembler = recoveringStored(assembler, documents)
	}
	pending := projectionOpen(ctx, captureHashes(captures), "assembly")
	// Edges from a failed pass too: what it wrote before failing is still bytes
	// this run produced, and projected too.
	summary, err := assembler.Assemble(ctx, captures)
	projectOrLog(ctx, data, projecting.written, nil, pending, "assembly")
	edges := meetingEdges{Inputs: held.inputs(summary.Assembled)}
	for _, row := range summary.Assembled {
		if row.Created {
			edges.Outputs = append(edges.Outputs, documentRef(documents.Reader, row.Document))
		}
	}
	edges.Outputs = append(edges.Outputs, written.refs...)
	return summary, edges, err
}

// servedKey marks a context as serve's, a request's or its webhook's.
type servedKey struct{}

// withServedArrivals is ctx marked as serve's: its arrivals skip the
// corpus-wide recovery (recoveringStored).
func withServedArrivals(ctx context.Context) context.Context {
	return context.WithValue(ctx, servedKey{}, true)
}

// servedArrival is whether ctx is serve's, which withServedArrivals marks.
func servedArrival(ctx context.Context) bool {
	served, _ := ctx.Value(servedKey{}).(bool)
	return served
}

// recoveringStored is assembler also repairing what every stored document
// says needs assembling again (Assembler.Recovering), which reads them all:
// a command's and the sweep's pass. An arrival serve takes skips it, as a
// request must not read the corpus; the next sweep repairs.
func recoveringStored(assembler *meetingapp.Assembler, documents docstore.Store) *meetingapp.Assembler {
	return assembler.Recovering(documentReader{documents})
}

// meetingEdges is what a meetings or publish run read and wrote, which its run
// record carries as the derivation edge (runlog/domain's Run).
type meetingEdges struct {
	Inputs  []runlogapp.Artifact
	Outputs []runlogapp.Artifact
}

// documentRef names one canonical meeting document as a run's artifact.
func documentRef(documents docstore.Reader, hash string) runlogapp.Artifact {
	return runlogapp.Artifact{Ref: artifact.Ref{Kind: "meeting-document", Location: documents.Location(hash), ContentHash: hash, MediaType: "application/json"}}
}

// writtenNotes is a note store that remembers what was written through it: a
// run's outputs are bytes, and the publisher reports a path and an outcome.
type writtenNotes struct {
	objectstore.Store
	refs []runlogapp.Artifact
}

func (w *writtenNotes) Create(ctx context.Context, key string, body io.Reader) error {
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	if err := w.Store.Create(ctx, key, bytes.NewReader(data)); err != nil {
		return err
	}
	w.wrote(key, data)
	return nil
}

func (w *writtenNotes) Replace(ctx context.Context, key string, data []byte, generation objectstore.Generation) error {
	if err := w.Store.Replace(ctx, key, data, generation); err != nil {
		return err
	}
	w.wrote(key, data)
	return nil
}

func (w *writtenNotes) wrote(key string, data []byte) {
	w.refs = append(w.refs, runlogapp.Artifact{
		Ref: artifact.Ref{Kind: "meeting-note", Location: w.Location(key), ContentHash: contenthash.String(string(data)), MediaType: "text/markdown"},
	})
}

// heldCaptures is custody as the meeting assembler reads it: every sidecar
// once, and a transcript's bytes only when asked for its words.
type heldCaptures struct {
	store artifactstore.Store
	rows  map[string]storedCapture
}

func (h *heldCaptures) Held(ctx context.Context) ([]meetingdomain.Capture, error) {
	stored, err := storedMeetingCaptures(ctx, h.store)
	if err != nil {
		return nil, err
	}
	h.rows = make(map[string]storedCapture, len(stored))
	captures := make([]meetingdomain.Capture, 0, len(stored))
	for _, row := range stored {
		h.rows[string(row.intake.ID)] = row
		captures = append(captures, fromIntake(row.intake))
	}
	return captures, nil
}

// inputs is every held capture the assembled meetings were made from, once.
func (h *heldCaptures) inputs(rows []meetingapp.Assembled) []runlogapp.Artifact {
	var refs []runlogapp.Artifact
	seen := map[string]bool{}
	for _, row := range rows {
		for _, part := range row.Meeting.Parts {
			held, ok := h.rows[part.IntakeID]
			if !ok || seen[part.IntakeID] {
				continue
			}
			seen[part.IntakeID] = true
			refs = append(refs, runlogapp.Artifact{
				Ref: artifact.Ref{Kind: string(part.Kind), Location: held.intake.Artifact.Location, ContentHash: part.ContentHash, MediaType: part.MediaType},
			})
		}
	}
	return refs
}

func (h *heldCaptures) Words(ctx context.Context, capture meetingdomain.Capture) ([]meetingdomain.Utterance, error) {
	row, ok := h.rows[capture.IntakeID]
	if !ok {
		return nil, fmt.Errorf("capture %s is not one custody listed", capture.IntakeID)
	}
	read, err := toStoredCapture(ctx, h.store, row)
	if err != nil {
		return nil, err
	}
	return read.Utterances, nil
}

// documentStore and notePublisher adapt the concrete adapters to the ports
// internal/meeting/app declares. The ports are narrower than the adapters —
// they carry no path, no directory, no filesystem — which is what makes the
// application layer testable without one.
type documentStore struct{ store docstore.Store }

func (d documentStore) Put(ctx context.Context, document []byte) (string, bool, error) {
	result, err := d.store.Put(ctx, document)
	return result.Hash, result.Created, err
}

type notePublisher struct{ publisher note.Publisher }

// teamLexicon is config.toml's [[lexicon]], the names a note's transcript is
// read against beside each meeting's attendees.
func teamLexicon() ([]meetingdomain.LexiconEntry, error) {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return nil, err
	}
	entries := make([]meetingdomain.LexiconEntry, 0, len(cfg.Lexicon))
	for _, term := range cfg.Lexicon {
		entries = append(entries, meetingdomain.LexiconEntry{
			ID: cmp.Or(term.ID, term.Name), Canonical: term.Name, Kind: meetingdomain.LexiconKind(term.Kind), Aliases: term.Aliases,
		})
	}
	return entries, nil
}

func (n notePublisher) Publish(ctx context.Context, meeting meetingdomain.Meeting, documentHash string, kin []string) (meetingdomain.PublishOutcome, string, []string, error) {
	result, err := n.publisher.Publish(ctx, meeting, documentHash, kin)
	return result.Outcome, result.Path, result.Duplicates, err
}

// noNotes publishes nothing, for custody with no vault beside it (noteStore).
type noNotes struct{}

func (noNotes) Publish(context.Context, meetingdomain.Meeting, string, []string) (meetingdomain.PublishOutcome, string, []string, error) {
	return "", "", nil, nil
}

// statusOf maps a connector's outcome onto the command's vocabulary. It takes a
// plain string because the two connectors spell the same three outcomes in
// their own types, and a shared enum between two adapters would be a coupling
// bought for nothing.
func statusOf(status string) string {
	switch status {
	case string(teams.StatusSkipped):
		return accountSkipped
	case string(teams.StatusFailed):
		return accountFailed
	default:
		return accountOK
	}
}

func summarizeOutcomes(outcomes map[meetingdomain.PublishOutcome]int) map[string]int {
	counts := make(map[string]int, len(outcomes))
	for outcome, n := range outcomes {
		if outcome == "" { // noNotes: no note was asked for
			continue
		}
		counts[string(outcome)] = n
	}
	return counts
}

// The watermark is where the next run starts reading from. A plain RFC 3339
// timestamp in a file: one fact, and a format an operator can read and correct
// with an editor when a backfill needs forcing.
//
// The key is a parameter rather than a constant because two commands keep a
// position now — the meetings refresh and the conversations capture — over
// different sources whose positions have nothing to say to each other. What is
// not duplicated is the compare-and-swap below, which is the part that is
// subtle.
const (
	meetingsWatermarkKey        = "watermarks/meetings.watermark"
	meetingsAppOnlyWatermarkKey = "watermarks/meetings-app-only.watermark"
)

func readWatermark(ctx context.Context, store objectstore.Store, key string) (time.Time, error) {
	object, err := store.Get(ctx, key)
	if err != nil {
		if errors.Is(err, objectstore.ErrNotFound) {
			// No watermark is a first run, which is a normal state and not an
			// error: teams.CutoffsFrom turns a zero time into the initial
			// windows.
			return time.Time{}, nil
		}
		return time.Time{}, fmt.Errorf("read watermark: %w", err)
	}

	at, err := time.Parse(time.RFC3339, strings.TrimSpace(string(object.Data)))
	if err != nil {
		return time.Time{}, fmt.Errorf("parse watermark: %w", err)
	}
	return at, nil
}

// writeWatermark moves the position, and is the one thing cappy overwrites:
// everywhere else a name is claimed by bytes that must never change, while a
// watermark is a position whose whole point is that it moves.
//
// It is a compare-and-swap against what was there a moment ago, not a
// clobber. A second cappy finishing between this run's read and its write
// holds a position this run knows nothing about, and writing over it would
// silently un-advance the tenant.
func writeWatermark(ctx context.Context, store objectstore.Store, key string, at time.Time) error {
	return writePosition(ctx, store, key, []byte(at.UTC().Format(time.RFC3339)+"\n"))
}

// writePosition is writeWatermark for a position that is not a time.
func writePosition(ctx context.Context, store objectstore.Store, key string, data []byte) error {
	current, err := store.Get(ctx, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		if err := store.Create(ctx, key, bytes.NewReader(data)); err != nil {
			if errors.Is(err, objectstore.ErrExists) {
				return fmt.Errorf("write watermark: another run wrote one first")
			}
			return fmt.Errorf("write watermark: %w", err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("read watermark: %w", err)
	}

	if err := store.Replace(ctx, key, data, current.Generation); err != nil {
		if errors.Is(err, objectstore.ErrStale) {
			return fmt.Errorf("write watermark: another run moved it first")
		}
		return fmt.Errorf("write watermark: %w", err)
	}
	return nil
}

func recordMeetingsRun(ctx context.Context, recorder *runlogapp.Recorder, runID runlogdomain.RunID, startedAt time.Time, edges meetingEdges, runErr error) {
	record := runlogapp.Record{
		ID:                runID,
		Tool:              "mario meetings",
		InvocationSummary: "cappy-corpus capture pull teams",
		StartedAt:         startedAt,
		FinishedAt:        time.Now().UTC(),
		Inputs:            edges.Inputs,
		Outputs:           edges.Outputs,
	}

	// A run that cannot be recorded does not undo the work it did. The captures
	// are on disk with their sidecars, and failing here would report a
	// successful refresh as a failure.
	if runErr != nil {
		_, _ = recorder.RecordFailed(ctx, record, runlogdomain.RunError{Code: "refresh_failed", Message: runErr.Error()})
		return
	}
	_, _ = recorder.RecordCompleted(ctx, record)
}
