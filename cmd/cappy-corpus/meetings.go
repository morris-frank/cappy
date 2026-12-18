package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/onedrive"
	"github.com/morris-frank/cappy/internal/intake/adapter/teams"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/lease"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// envVaultDir names the Obsidian vault meeting notes are published into.
const envVaultDir = "CAPPY_VAULT_DIR"

// Which subdirectory inside the vault they land in belongs to the projection, in
// internal/meeting/adapter/note — it is the same key prefix in a bucket, and
// naming it here too would be the fact in two places.

// meetingsResultVersion versions this payload, which travels inside the console
// result envelope (schemas/console-result.schema.json) rather than alone on
// stdout. The envelope is schema'd because every operation shares it; the
// payload is still a hand-written struct, because its fields are this
// operation's and nothing outside cappy reads them yet.
//
// 2 adds index: the refresh rebuilds the meeting index over the whole store
// before it moves the watermark, and a run that did that and said nothing would
// leave the operator to guess whether the index they are reading is this run's.
//
// 3 adds artifacts: the summary's funnel names what was fetched by kind, and a
// per-account total cannot say whether one note came from a transcript or a
// recording.
//
// 4 adds driveRecordings: whether the drive sweep reached anything the Teams
// route had not is the question its sweep time is answerable to.
//
// 5 adds driveRecordings.held: a drive recording whose QuickXorHash custody
// already held, and which was therefore never downloaded.
//
// 6 adds disabled: why a --registered run read nothing.
//
// 7 drops index: the meeting index it reported is no longer written.
const meetingsResultVersion = 7

type meetingsOptions struct {
	force     bool
	since     string
	onChanged string
	asJSON    bool
	verbose   bool
	// registered reads every user on the consent register, each as
	// themselves, instead of the signed-in operator.
	registered bool
	appOnly    bool
}

func newMeetingsCmd() *cobra.Command {
	var opts meetingsOptions

	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "capture-pull-teams")
	cli.Reads(cmd, string(intakedomain.SourceKindTeams), teams.KindRecording, teams.KindTranscript)
	cli.Reads(cmd, string(intakedomain.SourceKindOneDrive), onedrive.KindRecording)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return meetings(cmd.Context(), cmd, opts, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}

	cmd.Flags().BoolVar(&opts.force, "force", false,
		"Ignore the stored watermark and refetch every meeting in the window")
	cmd.Flags().StringVar(&opts.since, "since", "",
		"Read from this date (YYYY-MM-DD) instead of the watermark or the initial window")
	cmd.Flags().StringVar(&opts.onChanged, "on-changed", "",
		"What to do when a source revises bytes cappy already stored: skip, or capture")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false,
		"Write one versioned result object to stdout instead of a human summary")
	cmd.Flags().BoolVarP(&opts.verbose, "verbose", "v", false,
		"Name every organizer and artifact as it is read, instead of a progress indicator")
	cmd.Flags().BoolVar(&opts.registered, "registered", false,
		"Read every user on the Graph consent register, each with their own token, and only the meetings they organise whose every invitee registered too")

	cmd.Flags().BoolVar(&opts.appOnly, "app-only", false,
		"Sweep every enabled member's meeting artifacts and drives with application credentials")
	cmd.MarkFlagsMutuallyExclusive("app-only", "registered")

	return cmd
}

// meetings reads top-down as its steps: refuse what cannot run, resolve the
// readers and the run, refresh, then say what happened and decide the exit.
func meetings(ctx context.Context, cmd *cobra.Command, opts meetingsOptions, stdout, stderr io.Writer) error {
	registered, disabled, err := opts.registeredReaders(ctx)
	if err != nil {
		return err
	}
	if disabled != "" {
		return renderMeetings(ctx, meetingsResult{Accounts: []meetingsAccount{}, Disabled: disabled}, opts, theme.GlyphsFrom(ctx), stdout, stderr)
	}
	run, err := opts.meetingsRun(cmd, registered)
	if err != nil {
		return err
	}
	// What the refresh captures is listed in its assemblies' transactions
	// (drainArrivals) and the rest at its end, as the pass lists the sweep's.
	ctx, arrivals := withArrivals(ctx)
	result, err := refreshWithProgress(ctx, run, opts.verbose, stderr)
	if err != nil {
		return errors.Join(refreshExit(err), listArrivals(ctx, arrivals))
	}
	if err := renderMeetings(ctx, result, opts, theme.GlyphsFrom(ctx), stdout, stderr); err != nil {
		return err
	}
	reportFailedAccounts(ctx, result)
	if err := listArrivals(ctx, arrivals); err != nil {
		return err
	}
	if opts.appOnly {
		if err := ensureMeiliIndex(ctx, stderr); err != nil {
			return err
		}
	}
	return result.incomplete(runtime.Detect())
}

// registeredReaders is the consent register's users under --registered, nil
// otherwise, and why a --registered run reads nothing when it is disabled.
func (o meetingsOptions) registeredReaders(ctx context.Context) (*registeredGraph, string, error) {
	if !o.registered {
		return nil, "", nil
	}
	return registeredFromConfig(ctx)
}

// meetingsRun validates the rest of the invocation into what a refresh needs.
func (o meetingsOptions) meetingsRun(cmd *cobra.Command, registered *registeredGraph) (meetingsRun, error) {
	onChanged, err := changePolicy(cmd, o.onChanged)
	if err != nil {
		return meetingsRun{}, err
	}
	if o.appOnly && onChanged == artifactstore.OnChangedCapture {
		return meetingsRun{}, cli.InvalidInvocation(cmd, "--on-changed capture is unavailable with --app-only: revised reader identities cannot yet be verified")
	}

	since, err := o.readFrom(cmd)
	if err != nil {
		return meetingsRun{}, err
	}

	// Checked before any fetching: discovering there is nowhere to publish after
	// pulling a few hundred megabytes of recordings is a worse way to find out.
	vault, err := vaultRoot()
	if err != nil {
		return meetingsRun{}, err
	}

	return meetingsRun{
		vault:      vault,
		onChanged:  onChanged,
		force:      o.force,
		since:      since,
		registered: registered,
		appOnly:    o.appOnly,
	}, nil
}

// refreshWithProgress runs the refresh under a progress indicator.
//
// Progress goes to stderr whatever --json says: the result stream stays the
// result stream, and a four-minute silence is the thing this removes. It is
// stopped on return, before the summary, so the spinner's line is cleared
// rather than left with the first line of output printed over it.
func refreshWithProgress(ctx context.Context, run meetingsRun, verbose bool, stderr io.Writer) (meetingsResult, error) {
	run.progress = newMeetingsProgress(stderr, verbose, theme.GlyphsFrom(ctx))
	defer run.progress.stop()
	return refreshMeetings(ctx, run)
}

// refreshExit maps a failed refresh onto the interaction contract's exit codes.
func refreshExit(err error) error {
	if errors.Is(err, artifactstore.ErrChanged) {
		// Changed bytes are the fail-closed outcome a non-TTY gets: without
		// an --on-changed policy a refresh will not pick skip or capture on
		// the operator's behalf, and 4 is what that path returns. Note that
		// the interaction contract's own name for 4 is "dependency
		// unavailable" and its name for 5 is "conflict"; changed bytes read
		// more like the latter. The fail-closed rule wins over the closer
		// name, and it is the rule every adapter implements.
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	// Another refresh of this tenant is running, or took over mid-run. Not a
	// failure — the work is being done — which is what exit 5 says.
	if errors.Is(err, lease.ErrHeld) || errors.Is(err, lease.ErrLost) {
		return cli.NewExitError(exitConflict, err)
	}
	return err
}

// reportFailedAccounts emits one ERROR record per organizer cappy could not
// read, under every profile — including the one whose exit code deliberately
// stays 0.
//
// That is the point of it. The exit code answers one audience and a log answers
// the other, so an operator who wants to be told about a throttled organizer at
// their workstation has somewhere to attach an alert without also making the
// terminal run fail. A row in the summary cannot carry that: it is rendered
// text, and nothing greps a themed table.
func reportFailedAccounts(ctx context.Context, result meetingsResult) {
	for _, account := range result.Accounts {
		if account.Status != accountFailed {
			continue
		}
		slog.ErrorContext(ctx, "meetings account failed",
			"account", account.Account,
			"source", account.Source,
			"reason", account.Reason)
	}
}

// incomplete is the error a refresh that finished with lost work returns, and
// nil for one that should exit 0. It is where the same result becomes two
// different exit codes, keyed on who is reading them.
//
// The original reasoning holds at a workstation and only there: failing a whole
// refresh because one organizer was throttled would train the operator to stop
// reading the exit code, and they can see the failed row in the summary anyway.
// Under runtime.Job or runtime.Daemon nobody reads the summary. The first hosted
// run exited 0 with four of forty organizers failing on a permissions error, and
// a scheduler had no way to tell that from a clean sweep — 39 of 40 throttled
// would have looked the same.
//
// It is exitCapabilityFailure and not a sixth exit code: some of what the run
// set out to do did not happen, which is what 1 already means. A new code would
// be a new decision, and this unit needs none — the contract in AGENTS.md gains
// a condition, not a number.
//
// The profile decides and not the binary: runtime.Detect reads the
// environment, and `cappy-worker watch` declares Daemon (cli.ProfileFor).
func (r meetingsResult) incomplete(profile runtime.Profile) error {
	failed, ok := r.tally()
	if failed == 0 {
		return nil
	}
	if ok == 0 {
		return fmt.Errorf("every account failed (%d)", failed)
	}
	if profile == runtime.Workstation {
		return nil
	}
	// Counted rather than proportional: a skipped organizer is neither of these
	// two numbers, so "n of m" would have to pick a denominator that means
	// something different from the one in the summary line.
	return fmt.Errorf("%d accounts failed, %d read", failed, ok)
}

// changePolicy validates --on-changed. The store's own type is the vocabulary,
// so a third policy cannot be accepted here and then be unknown downstream.
//
// Shared by every command that takes custody rather than a method on one
// command's options: two of them offer the flag now, and a second copy of this
// switch is how the two would come to accept different words for the same
// three outcomes.
func changePolicy(cmd *cobra.Command, stated string) (artifactstore.OnChanged, error) {
	policy := artifactstore.OnChanged(stated)
	switch policy {
	case artifactstore.OnChangedFail, artifactstore.OnChangedSkip, artifactstore.OnChangedCapture:
		return policy, nil
	default:
		return "", cli.InvalidInvocation(cmd, "--on-changed accepts %q or %q, not %q",
			artifactstore.OnChangedSkip, artifactstore.OnChangedCapture, stated)
	}
}

// messagePolicy is changePolicy for HubSpot and Slack, where no stated policy
// means capture rather than fail (operator decision of 2026-09-25): a message
// revised upstream — HubSpot rewriting createdBy after a contact merge, a Slack
// edit — is kept beside the one held, so the sweep goes on and nothing held is
// replaced; failing closed had stopped every capture behind it. pull hubspot
// and pull slack (both its halves) take it. Pinned by
// TestARevisedMessageIsCapturedBesideTheOneHeld and
// TestAnEditedSlackMessageIsCapturedBesideTheOneHeld. A meeting's bytes still fail closed, because a revised recording or
// transcript is one an operator should look at.
func messagePolicy(cmd *cobra.Command, stated string) (artifactstore.OnChanged, error) {
	policy, err := changePolicy(cmd, stated)
	if policy == artifactstore.OnChangedFail {
		policy = artifactstore.OnChangedCapture
	}
	return policy, err
}

// readFrom parses --since. A bare calendar date rather than an instant: an
// operator backfilling a tenant thinks in days, and resolving it in the
// operator's own zone is what makes "since the first of August" mean the day
// they meant rather than the day UTC did.
func (o meetingsOptions) readFrom(cmd *cobra.Command) (time.Time, error) {
	if o.since == "" {
		return time.Time{}, nil
	}

	zone, err := operatorZone()
	if err != nil {
		return time.Time{}, err
	}

	at, err := time.ParseInLocation("2006-01-02", o.since, zone)
	if err != nil {
		return time.Time{}, cli.InvalidInvocation(cmd, "--since wants a date as YYYY-MM-DD, not %q", o.since)
	}
	return at, nil
}

// vaultRoot resolves the vault notes are published into. An unset vault is a
// missing dependency rather than a reason to invent a default: writing a
// meeting note into whatever directory cappy happened to start in is worse than
// declining to write it.
//
// Hosted, there is no vault and this is not consulted — the bucket holds the
// notes under the same key the publisher would have used here.
func vaultRoot() (string, error) {
	if runtime.Detect() == runtime.Job {
		return "", nil
	}
	vault := os.Getenv(envVaultDir)
	if vault == "" {
		return "", cli.NewExitError(exitDependencyUnavailable,
			fmt.Errorf("%s is not set, so there is nowhere to publish meeting notes", envVaultDir))
	}
	return vault, nil
}

// meetingsRun is what a refresh needs from the invocation.
type meetingsRun struct {
	vault     string
	onChanged artifactstore.OnChanged
	force     bool
	// since, when set, is an operator-stated cutoff that replaces both
	// collection windows. Zero means the ordinary watermark path.
	since    time.Time
	progress *meetingsProgress
	// registered, when set, reads the consent register's users in place of
	// the signed-in operator, and no drive.
	registered *registeredGraph
	appOnly    bool
}

// meetingsResult is the --json object, and the human summary's source too, so
// the two modes cannot describe different runs.
type meetingsResult struct {
	SchemaVersion int               `json:"schemaVersion"`
	Accounts      []meetingsAccount `json:"accounts"`
	// Meetings is how many distinct meetings this run's captures assembled
	// into, which is not the sum of the per-organizer artifact counts: one
	// meeting can hold a transcript and a recording, and assembly is what
	// decides that.
	Meetings int `json:"meetings"`
	// Published lists the notes written this run — the paths, and only the
	// paths, that go to stdout in human mode so the output pipes into xargs.
	Published []string `json:"published"`
	// Notes counts every meeting by what publishing it did, so a stale or
	// quarantined meeting is reported rather than silently missing from
	// Published.
	Notes map[string]int `json:"notes,omitempty"`
	// Artifacts counts what this run took custody of, keyed by the artifact
	// kind — the same vocabulary theme.Glyphs draws a mark for. It is not the
	// sum of the per-account counts read back: those are per organizer, and
	// this is per kind, which is what the funnel's middle stage needs.
	Artifacts map[string]int `json:"artifacts,omitempty"`
	// DriveRecordings splits the drive's recordings by whether the Teams route
	// holds the same bytes. It is what says whether the drive sweep earns its
	// time on a real tenant.
	DriveRecordings driveRecordings `json:"driveRecordings"`
	// Disabled is why a --registered run read nothing, absent when it ran.
	Disabled string `json:"disabled,omitempty"`
}

// meetingsAccount is one organizer's outcome. Every organizer appears, including
// the ones that produced nothing: "mario asked and there was nothing" and "mario
// never asked" are different facts and an absent row cannot tell them apart.
type meetingsAccount struct {
	Account string `json:"account"`
	// Source is which connector this row is about. One organizer therefore
	// appears once per source: Teams answering and their drive being throttled
	// are two facts about one person, and a single row would have to drop one.
	Source string `json:"source"`
	Status string `json:"status"`
	// Artifacts is what cappy took custody of for this organizer — transcripts
	// and recordings, not meetings. Meetings are a property of the whole run,
	// because assembly can join two organizers' captures into one.
	Artifacts int `json:"artifacts"`
	// Reason explains a failure, a skip, or an otherwise-successful organizer
	// that lost an artifact. A Graph error carries the requested URL with its
	// query string stripped and Graph's own message truncated, so no token and
	// no response body reach it — but the path does, and a Graph path names the
	// user and the meeting.
	Reason string `json:"reason,omitempty"`
}

// driveRecordings counts the recordings the drive sweep took custody of this
// run, by content hash against the recordings the Teams route took this run —
// the identity custody already keys on, and never a filename or a parsed date,
// which a renamed file or a zone would move. Both routes read one recordings
// cutoff, so a twin inside the window is listed by both; a drive file whose
// Teams twin only an earlier run held counts as drive only.
//
// Held counts the drive recordings not downloaded at all, because Graph's
// QuickXorHash for the file is one custody already holds — a Teams recording
// this run or an earlier one took, or the same file an earlier sweep did.
type driveRecordings struct {
	ViaTeams  int `json:"viaTeams"`
	DriveOnly int `json:"driveOnly"`
	Held      int `json:"held"`
}

const (
	// accountOK is an organizer cappy reached and read.
	accountOK = "ok"
	// accountSkipped is one that answered definitively that it has nothing for
	// cappy — a 404 from its listing. Not a failure: it is an answer.
	accountSkipped = "skipped"
	// accountFailed is one cappy could not read: 403, 429, 5xx, timeout.
	accountFailed = "failed"
)

// tally counts the two statuses the exit code depends on. A skip is neither:
// a tenant where every organizer is out of scope is a correct empty run, not a
// failed one.
// summary is the one counted line the run is described by. The human summary
// and the --json envelope's summary are the same string, so a reader and an
// operator cannot be told two different things about one run.
// It is drawn as a funnel rather than as four counts in a row, because every
// stage narrows the one before it: a run that read sixty-three accounts and
// published one note is saying where the other sixty-two went, and four counts
// side by side leave that subtraction to the reader.
//
// g decides whether the fetched stage names a kind as a mark or as its own
// word. The --json envelope is handed PlainWords, because what is on the other
// end of that pipe is a parser rather than a person with a patched font.
func (r meetingsResult) summary(g theme.Glyphs) string {
	if r.Disabled != "" {
		return "per-user Teams capture is disabled: " + r.Disabled
	}
	rungs, tail := r.funnel(g)
	parts := make([]string, len(rungs))
	for i, rung := range rungs {
		parts[i] = strings.TrimSpace(rung.N + " " + rung.Label)
	}
	if tail != "" {
		return strings.Join(parts, " > ") + " " + tail
	}
	return strings.Join(parts, " > ")
}

// funnel is the summary's rungs, each narrowing the last, and what hangs off
// the end: failures are not a stage, since an account that could not be read
// never entered the funnel. The tail is absent at zero, because a clean sweep
// has nothing to say about failure and the rows above already name every
// account either way.
func (r meetingsResult) funnel(g theme.Glyphs) ([]theme.Count, string) {
	failed, ok := r.tally()
	rungs := []theme.Count{
		{N: strconv.Itoa(ok), Label: "accounts"},
		{N: strconv.Itoa(r.Meetings), Label: "meetings"},
		{Label: r.fetched(g)},
		{N: strconv.Itoa(len(r.Published)), Label: "notes published"},
	}
	if failed > 0 {
		return rungs, fmt.Sprintf("(%d accounts failed)", failed)
	}
	return rungs, ""
}

// fetched is the funnel's middle stage: what this run took custody of, one
// count per kind, sorted so two runs over the same tenant read the same way.
//
// A run that fetched nothing still draws the stage. A funnel with a rung left
// out is a funnel somebody has to count the rungs of.
func (r meetingsResult) fetched(g theme.Glyphs) string {
	fetched := make([]string, 0, len(r.Artifacts))
	for _, kind := range slices.Sorted(maps.Keys(r.Artifacts)) {
		fetched = append(fetched, fmt.Sprintf("%d %s", r.Artifacts[kind], g.FileKind(kind)))
	}
	if len(fetched) == 0 {
		return "0 fetched"
	}
	stage := strings.Join(fetched, ", ") + " fetched"
	// Said only when the drive took a recording: a run where it reached nothing
	// has no split to report, and the envelope still carries the zeros.
	if d := r.DriveRecordings; d.ViaTeams+d.DriveOnly+d.Held > 0 {
		stage += fmt.Sprintf(" (drive recordings: %d already via Teams, %d drive only, %d held and not fetched)", d.ViaTeams, d.DriveOnly, d.Held)
	}
	return stage
}

// status is how completely the refresh did what it set out to do. An organizer
// cappy could not read is lost work, and a run that lost some is partial rather
// than ok. This has always been the honest answer, and it sat in the --json
// envelope beside an exit code that said otherwise; incomplete() is what now
// makes the two agree wherever the exit code is the only thing being read.
//
// Note outcomes (stale, foreign, quarantined) deliberately do not decide this.
// They are reported, in the payload and in the human summary, and what they mean
// for a run's completeness is the projection's question rather than this line's.
func (r meetingsResult) status() console.Status {
	if failed, _ := r.tally(); failed > 0 {
		return console.StatusPartial
	}
	return console.StatusOK
}

func (r meetingsResult) tally() (failed, ok int) {
	for _, account := range r.Accounts {
		switch account.Status {
		case accountOK:
			ok++
		case accountFailed:
			failed++
		}
	}
	return failed, ok
}

func renderMeetings(ctx context.Context, result meetingsResult, opts meetingsOptions, glyphs theme.Glyphs, stdout, stderr io.Writer) error {
	result.SchemaVersion = meetingsResultVersion

	if opts.asJSON {
		return console.Result{
			Operation: "capture-pull-teams",
			Status:    result.status(),
			Summary:   result.summary(theme.PlainWords()),
			Data:      result,
		}.WriteJSON(stdout)
	}

	for _, path := range result.Published {
		cli.Writef(stdout, "%s\n", path)
	}

	// No row per account. The sweep says which account it is on while it is on
	// it — meetingsProgress holds the line and clears it — so a table printed
	// afterwards is the same run described twice, once too late to act on, and
	// on a real tenant it is sixty-odd lines of scrollback between the operator
	// and the summary they came for.
	//
	// What the rows carried is not lost, and the three readers are named
	// deliberately: a failure or a skip is said as it happens under -v, every
	// account is in the --json envelope with its reason, and every failure is
	// one ERROR record whatever the profile. The summary's own funnel still
	// counts the failures. What a non-verbose terminal no longer gets is the
	// reason text for a failure it can re-run with -v.
	out := theme.NewWriter(stderr)
	lines := cliLines(ctx, stderr)
	if result.Disabled != "" {
		cli.Writef(out, "%s\n", lines.Note("cappy-corpus", result.summary(glyphs)))
		return nil
	}

	rungs, tail := result.funnel(glyphs)
	cli.Writef(out, "%s\n", lines.Funnel("cappy-corpus", rungs, tail))

	// Anything assembled but not published is named here. A meeting that
	// silently produced no note is the one failure mode this command could have
	// that looks exactly like success.
	for _, outcome := range []string{"stale", "foreign", "quarantined"} {
		if n := result.Notes[outcome]; n > 0 {
			cli.Writef(out, "%s\n", lines.Caution("cappy-corpus", fmt.Sprintf("%d %s", n, outcome)))
		}
	}
	return nil
}
