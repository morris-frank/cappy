package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/gen/contract/consoleresult"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	"github.com/morris-frank/cappy/internal/intake/adapter/onedrive"
	"github.com/morris-frank/cappy/internal/intake/adapter/teams"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/lease"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
	"github.com/morris-frank/cappy/internal/platform/progress"
	"github.com/morris-frank/cappy/internal/platform/quickxor"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// decodeMeetingsResult reads what `cappy-corpus meetings --json` wrote: one console
// result envelope, with the refresh's own payload inside it.
//
// It decodes the envelope through the generated binding rather than into a
// hand-written struct, so every acceptance test below also checks that stdout
// is what schemas/console-result.schema.json promises — the required fields,
// the version const and the status enum are the generated type's own checks.
func decodeMeetingsResult(t *testing.T, stdout []byte) meetingsResult {
	t.Helper()

	var envelope consoleresult.ConsoleResult
	if err := json.Unmarshal(stdout, &envelope); err != nil {
		t.Fatalf("decode the result envelope: %v; stdout = %s", err, stdout)
	}
	if envelope.Operation != "capture-pull-teams" {
		t.Errorf("operation = %q, want capture-pull-teams", envelope.Operation)
	}

	payload, err := json.Marshal(envelope.Data)
	if err != nil {
		t.Fatalf("re-encode the payload: %v", err)
	}
	var result meetingsResult
	if err := json.Unmarshal(payload, &result); err != nil {
		t.Fatalf("decode the meetings payload: %v; payload = %s", err, payload)
	}
	if result.SchemaVersion != meetingsResultVersion {
		t.Errorf("payload schemaVersion = %d, want %d", result.SchemaVersion, meetingsResultVersion)
	}
	return result
}

func TestMeetingsRejectsAnUnknownChangePolicy(t *testing.T) {
	isolateEnvironment(t)
	t.Setenv(envVaultDir, t.TempDir())

	var stdout, stderr bytes.Buffer
	code := execute([]string{"capture", "pull", "teams", "--on-changed=overwrite"}, &stdout, &stderr)

	if code != exitInvalidInvocation {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
	// The refusal has to name the accepted values: "invalid" alone sends the
	// operator to the source.
	if !strings.Contains(stderr.String(), "skip") || !strings.Contains(stderr.String(), "capture") {
		t.Errorf("stderr = %s, want it to name the accepted policies", stderr.String())
	}
}

func TestMeetingsWithoutAVaultIsADependencyFailure(t *testing.T) {
	isolateEnvironment(t)
	t.Setenv(envVaultDir, "")

	var stdout, stderr bytes.Buffer
	code := execute([]string{"capture", "pull", "teams"}, &stdout, &stderr)

	if code != exitDependencyUnavailable {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitDependencyUnavailable, stderr.String())
	}
	if !strings.Contains(stderr.String(), envVaultDir) {
		t.Errorf("stderr = %s, want it to name %s", stderr.String(), envVaultDir)
	}
}

// The vault is checked before anything is fetched, so an unpublishable run
// fails before it costs a few hundred megabytes of downloads.
func TestMeetingsChecksTheVaultBeforeLookingForASource(t *testing.T) {
	isolateEnvironment(t)
	t.Setenv(envVaultDir, "")

	var stdout, stderr bytes.Buffer
	execute([]string{"capture", "pull", "teams"}, &stdout, &stderr)

	if !strings.Contains(stderr.String(), envVaultDir) {
		t.Errorf("stderr = %s, want the vault reported first", stderr.String())
	}
}

// A missing credential is a dependency problem, not a capability failure: exit
// 4 says "check your configuration", exit 1 would say "check the provider".
func TestMeetingsWithoutCredentialsIsADependencyFailure(t *testing.T) {
	isolateEnvironment(t)
	t.Setenv(envVaultDir, t.TempDir())

	var stdout, stderr bytes.Buffer
	code := execute([]string{"capture", "pull", "teams"}, &stdout, &stderr)

	if code != exitDependencyUnavailable {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitDependencyUnavailable, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing: a failed run publishes no paths", stdout.String())
	}
	if !strings.Contains(stderr.String(), "TENANT_ID") {
		t.Errorf("stderr = %q, want it to name the missing credential", stderr.String())
	}
}

// A failed refresh keeps its cause and gains the exit code the contract gives
// it: changed bytes fail closed as 4, another run holding or taking the lease
// is 5, and anything else stays the capability failure it already is.
func TestARefreshFailureExitsByItsCause(t *testing.T) {
	other := errors.New("graph unreachable")
	for _, tc := range []struct {
		err  error
		want int
	}{
		{fmt.Errorf("transcript: %w", artifactstore.ErrChanged), exitDependencyUnavailable},
		{fmt.Errorf("lease: %w", lease.ErrHeld), exitConflict},
		{fmt.Errorf("lease: %w", lease.ErrLost), exitConflict},
		{other, exitCapabilityFailure},
	} {
		got := refreshExit(tc.err)
		if !errors.Is(got, tc.err) {
			t.Errorf("refreshExit(%v) = %v, want it to wrap the cause", tc.err, got)
		}
		if code := cli.ExitCode(t.Context(), got); code != tc.want {
			t.Errorf("refreshExit(%v) exits %d, want %d", tc.err, code, tc.want)
		}
	}
}

// isolateEnvironment clears every variable that could let a developer's real
// tenant answer a test. Without it, this suite would pass or fail depending on
// whose machine it ran on.
func isolateEnvironment(t *testing.T) {
	t.Helper()

	for _, name := range []string{
		"CAPPY_MSGRAPH_TENANT_ID", "CAPPY_MSGRAPH_CLIENT_ID", envGraphRefreshToken,
		"AZURE_TENANT_ID", "AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET",
		envGraphBaseURL, envGraphLoginURL,
	} {
		t.Setenv(name, "")
	}
	t.Setenv(envCloudRunJob, "mario-intake-sweep") // a named source is captured on the hosted job only
	// secrets.Resolve falls back to a .env in the working directory and in
	// $HOME, so both have to point somewhere empty.
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
}

func TestMeetingsAcceptsBothChangePolicies(t *testing.T) {
	isolateEnvironment(t)
	t.Setenv(envVaultDir, t.TempDir())

	for _, policy := range []string{"--on-changed=skip", "--on-changed=capture"} {
		var stdout, stderr bytes.Buffer
		// Exit 4 is the missing credential, not the flag: the flag parsed.
		if code := execute([]string{"capture", "pull", "teams", policy}, &stdout, &stderr); code == exitInvalidInvocation {
			t.Errorf("execute(%s) = %d, want the policy accepted; stderr = %s", policy, code, stderr.String())
		}
	}
}

// The whole table the exit code is decided from, across every profile.
//
// One organizer being throttled must not discard the organizers that worked,
// and at a workstation it must not fail the run either: the daily refresh meets
// a 429 regularly, and failing for it would train the operator to stop reading
// the exit code. The same result under a scheduler has to say so, because
// nothing there reads the summary the operator would have read.
func TestMeetingsExitCodeDependsOnTheProfile(t *testing.T) {
	profiles := []runtime.Profile{runtime.Workstation, runtime.Daemon, runtime.Job}

	cases := []struct {
		name     string
		accounts []meetingsAccount
		// wantFail is per profile, in the order above. Written out rather than
		// derived, so a case that is meant to be uniform says so by repeating
		// itself instead of by a rule this table would then be testing twice.
		wantFail [3]bool
	}{
		{"no organizers at all", nil, [3]bool{false, false, false}},
		{"one read", []meetingsAccount{{Status: accountOK}}, [3]bool{false, false, false}},
		// The measured case. Four of forty failing looked exactly like forty
		// succeeding to the first hosted run's scheduler.
		{
			"one read, one failed",
			[]meetingsAccount{{Status: accountOK}, {Status: accountFailed}},
			[3]bool{false, true, true},
		},
		{
			"every organizer failed",
			[]meetingsAccount{{Status: accountFailed}, {Status: accountFailed}},
			[3]bool{true, true, true},
		},
		// A 404 is a definite answer — that organizer has nothing for cappy —
		// so a tenant where every organizer is out of scope is a correct empty
		// run, not a failed one, wherever it runs.
		{"every organizer skipped", []meetingsAccount{{Status: accountSkipped}}, [3]bool{false, false, false}},
		{
			"skipped and failed, none read",
			[]meetingsAccount{{Status: accountSkipped}, {Status: accountFailed}},
			[3]bool{true, true, true},
		},
	}

	for _, tc := range cases {
		for i, profile := range profiles {
			t.Run(tc.name+" as "+profile.String(), func(t *testing.T) {
				err := meetingsResult{Accounts: tc.accounts}.incomplete(profile)
				if got := err != nil; got != tc.wantFail[i] {
					t.Errorf("incomplete(%s) = %v, want failing = %v", profile, err, tc.wantFail[i])
				}
			})
		}
	}
}

// The half of the change that is a promise rather than a fix: nothing about a
// profile makes a run that lost nothing report a failure. A scheduler that
// alerted on a clean sweep would be worse than the silence this replaces.
func TestACleanMeetingsRunIsZeroUnderEveryProfile(t *testing.T) {
	clean := meetingsResult{
		Accounts: []meetingsAccount{
			{Account: "fraser@acme.example", Status: accountOK, Artifacts: 2},
			{Account: "guest@acme.example", Status: accountSkipped},
		},
		Meetings: 1,
	}

	for _, profile := range []runtime.Profile{runtime.Workstation, runtime.Daemon, runtime.Job} {
		if err := clean.incomplete(profile); err != nil {
			t.Errorf("incomplete(%s) = %v, want nil", profile, err)
		}
	}
}

// A log-based alert is what makes the workstation's deliberate 0 survivable, so
// the record has to be written under that profile too — and it has to name the
// organizer, or an operator reading it learns only that something failed.
func TestEveryFailedAccountIsLoggedAtError(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	slog.SetDefault(runtime.NewLogger(&logged, runtime.Workstation))

	reportFailedAccounts(t.Context(), meetingsResult{
		Accounts: []meetingsAccount{
			{Account: "fraser@acme.example", Source: "teams", Status: accountOK, Artifacts: 2},
			{Account: "guest@acme.example", Source: "teams", Status: accountFailed, Reason: "429 throttled"},
			{Account: "guest@acme.example", Source: "onedrive", Status: accountSkipped},
		},
	})

	line := logged.String()
	if strings.Count(line, "meetings account failed") != 1 {
		t.Errorf("logged = %q, want exactly one record, for the one failed account", line)
	}
	if !strings.Contains(line, "level=ERROR") {
		t.Errorf("logged = %q, want ERROR severity: a warning is not what an alert attaches to", line)
	}
	for _, want := range []string{"guest@acme.example", "teams", "429 throttled"} {
		if !strings.Contains(line, want) {
			t.Errorf("logged = %q, want it to carry %q", line, want)
		}
	}
}

func TestRenderMeetingsSeparatesPathsFromTheSummary(t *testing.T) {
	result := meetingsResult{
		Accounts: []meetingsAccount{
			{Account: "fraser@acme.example", Source: "teams", Status: accountOK, Artifacts: 2},
			{Account: "guest@acme.example", Source: "teams", Status: accountFailed, Reason: "429 throttled"},
		},
		Meetings:  1,
		Artifacts: map[string]int{"transcript": 2},
		Published: []string{"/vault/meetings/2026-08-04 trial interpretation.md"},
	}

	var stdout, stderr bytes.Buffer
	if err := renderMeetings(context.Background(), result, meetingsOptions{}, theme.PlainWords(), &stdout, &stderr); err != nil {
		t.Fatalf("renderMeetings(ctx, ) error = %v, want nil", err)
	}

	// stdout carries the paths and nothing else, so the output pipes into xargs.
	if stdout.String() != "/vault/meetings/2026-08-04 trial interpretation.md\n" {
		t.Errorf("stdout = %q, want only the published path", stdout.String())
	}
	// No row per account, and no reason beside one. The sweep said which
	// account it was on while it was on it; a table afterwards is the same run
	// described twice, too late to act on either time.
	for _, gone := range []string{"fraser@acme.example", "guest@acme.example", "429 throttled", "2 artifacts"} {
		if strings.Contains(stderr.String(), gone) {
			t.Errorf("stderr = %q, want no per-account row: %q is the live line's and the envelope's", stderr.String(), gone)
		}
	}
	// A funnel and not four counts in a row: every stage narrows the one
	// before it, and the account that failed hangs off the end because it
	// never entered.
	if !strings.Contains(stderr.String(), "1 accounts > 1 meetings > 2 transcript fetched > 1 notes published (1 accounts failed)") {
		t.Errorf("stderr = %q, want a funnel summary", stderr.String())
	}
}

// TestTheSummarysFetchedStageIsAMarkUnderTheFontAndAWordWithoutIt is the
// summary's half of the vocabulary rule, and the --json half of it: what is on
// the other end of that pipe is a parser, so the envelope's summary is words
// whatever the terminal asked for.
func TestTheSummarysFetchedStageIsAMarkUnderTheFontAndAWordWithoutIt(t *testing.T) {
	result := meetingsResult{
		Accounts:  []meetingsAccount{{Account: "fraser@acme.example", Source: "teams", Status: accountOK, Artifacts: 1}},
		Meetings:  1,
		Artifacts: map[string]int{"transcript": 1},
		Published: []string{"/vault/meetings/2026-08-04 trial interpretation.md"},
	}

	if got := result.summary(theme.PlainWords()); got != "1 accounts > 1 meetings > 1 transcript fetched > 1 notes published" {
		t.Errorf("plain summary = %q, want the kind as its own word", got)
	}
	if got := result.summary(theme.NerdFont()); strings.Contains(got, "transcript") {
		t.Errorf("glyphed summary = %q, want the kind drawn as a mark", got)
	}

	var stdout, stderr bytes.Buffer
	if err := renderMeetings(context.Background(), result, meetingsOptions{asJSON: true}, theme.NerdFont(), &stdout, &stderr); err != nil {
		t.Fatalf("renderMeetings(ctx, ) error = %v, want nil", err)
	}
	if !strings.Contains(stdout.String(), "1 transcript fetched") {
		t.Errorf("stdout = %q, want the envelope summary in words", stdout.String())
	}
}

// TestTheSummaryFitsTheTerminalItIsReadingOn drives the funnel at the three
// widths the theme writer is measured at. A summary is the one line of this
// command an operator always reads, and a funnel is longer than the four
// counts it replaced — so the fold is what keeps the last stage on screen in a
// half-width pane rather than off the right-hand edge.
func TestTheSummaryFitsTheTerminalItIsReadingOn(t *testing.T) {
	result := meetingsResult{
		Accounts:  []meetingsAccount{{Account: "fraser@acme.example", Source: "teams", Status: accountOK, Artifacts: 3}},
		Meetings:  14,
		Artifacts: map[string]int{"transcript": 2, "recording": 1},
		Published: []string{"/vault/meetings/2026-08-04 trial interpretation.md"},
	}

	for _, width := range []int{50, 60, 80} {
		t.Setenv("COLUMNS", strconv.Itoa(width))

		var stdout, stderr bytes.Buffer
		if err := renderMeetings(context.Background(), result, meetingsOptions{}, theme.NerdFont(), &stdout, &stderr); err != nil {
			t.Fatalf("renderMeetings(ctx, ) error = %v, want nil", err)
		}
		for _, line := range strings.Split(strings.TrimRight(stderr.String(), "\n"), "\n") {
			if got := ansi.StringWidth(line); got > width {
				t.Errorf("at %d columns, line %q is %d cells wide", width, line, got)
			}
		}
	}
}

func TestRenderMeetingsJSONIsVersionedAndAloneOnStdout(t *testing.T) {
	result := meetingsResult{
		Accounts:  []meetingsAccount{{Account: "fraser@acme.example", Status: accountOK, Artifacts: 2}},
		Published: []string{"/vault/meetings/2026-08-04 trial interpretation.md"},
	}

	var stdout, stderr bytes.Buffer
	if err := renderMeetings(context.Background(), result, meetingsOptions{asJSON: true}, theme.PlainWords(), &stdout, &stderr); err != nil {
		t.Fatalf("renderMeetings(ctx, ) error = %v, want nil", err)
	}

	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want nothing: --json puts the whole result on stdout", stderr.String())
	}

	// A consumer that cannot tell which shape it is holding has to guess, and a
	// guess is how a silent field rename becomes a silent data loss. Two
	// versions answer that here, one per shape: the envelope's, checked by the
	// generated binding, and the payload's, checked inside the helper.
	decoded := decodeMeetingsResult(t, stdout.Bytes())
	if len(decoded.Accounts) != 1 || decoded.Accounts[0].Artifacts != 2 {
		t.Errorf("accounts = %+v, want the organizer's count preserved", decoded.Accounts)
	}
	// An organizer that succeeded has no reason, and an empty string in the
	// object would read as "there was a reason and it was blank".
	if strings.Contains(stdout.String(), "reason") {
		t.Errorf("stdout = %s, want no reason field on a successful organizer", stdout.String())
	}
}

// The watermark is the one thing cappy overwrites, and it is a compare-and-swap
// rather than a clobber. A second cappy finishing between this run's read and
// its write holds a position this one knows nothing about, and writing over it
// would silently un-advance the tenant — every meeting between the two
// positions would never be asked for again.
func TestWriteWatermarkRefusesToOverwriteAnotherRun(t *testing.T) {
	at := time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC)

	t.Run("one appeared since the read", func(t *testing.T) {
		store := refusing{Store: objectstoretest.NewMemory(), create: objectstore.ErrExists}

		err := writeWatermark(t.Context(), store, meetingsWatermarkKey, at)
		if err == nil || !strings.Contains(err.Error(), "wrote one first") {
			t.Errorf("writeWatermark() error = %v, want it to report the other run", err)
		}
	})

	t.Run("one moved since the read", func(t *testing.T) {
		seeded := objectstoretest.NewMemory()
		if err := writeWatermark(t.Context(), seeded, meetingsWatermarkKey, at); err != nil {
			t.Fatalf("seed writeWatermark() error = %v, want nil", err)
		}

		err := writeWatermark(t.Context(), refusing{Store: seeded, replace: objectstore.ErrStale}, meetingsWatermarkKey, at)
		if err == nil || !strings.Contains(err.Error(), "moved it first") {
			t.Errorf("writeWatermark() error = %v, want it to report the other run", err)
		}
	})
}

// refusing is a store whose conditional writes lose, which is what happens to
// the loser of a race the store itself resolves. The window is too small to hit
// on purpose, so it is injected.
type refusing struct {
	objectstore.Store
	create  error
	replace error
}

func (r refusing) Create(ctx context.Context, key string, body io.Reader) error {
	if r.create != nil {
		return r.create
	}
	return r.Store.Create(ctx, key, body)
}

func (r refusing) Replace(ctx context.Context, key string, data []byte, generation objectstore.Generation) error {
	if r.replace != nil {
		return r.replace
	}
	return r.Store.Replace(ctx, key, data, generation)
}

// Cheap artifacts are fetched first, across the whole tenant rather than within
// one account. A recording is three orders of magnitude larger than a
// transcript, so on a slow link one of them holds up every transcript
// discovered after it — including transcripts belonging to other people, which
// are the artifacts a note is actually made from.
func TestTakeCustodyFetchesTranscriptsBeforeRecordings(t *testing.T) {
	accounts := []sourceAccount{
		{source: "teams", upn: "a@example.com", status: accountOK, found: []discovered{
			recordingOf("a-recording"), transcriptOf("a-transcript"),
		}},
		{source: "teams", upn: "b@example.com", status: accountOK, found: []discovered{
			recordingOf("b-recording"), transcriptOf("b-transcript"),
		}},
	}

	fetched, result := runTakeCustody(t, accounts)

	// A partition rather than a sequence: within a wave the artifacts are
	// fetched several at a time, so which of the two transcripts started first
	// is the tenant's business. What is asserted here is the rule — both
	// transcripts before either recording — and the within-wave order is the
	// plan's, asserted where the plan is built.
	if len(fetched) != 4 {
		t.Fatalf("fetch order = %v, want all four artifacts", fetched)
	}
	if !strings.HasSuffix(fetched[0], "transcript") || !strings.HasSuffix(fetched[1], "transcript") {
		t.Errorf("fetch order = %v, want both transcripts before either recording", fetched)
	}
	if !strings.HasSuffix(fetched[2], "recording") || !strings.HasSuffix(fetched[3], "recording") {
		t.Errorf("fetch order = %v, want both recordings last", fetched)
	}
	for _, row := range result.Accounts {
		if row.Artifacts != 2 {
			t.Errorf("%s took %d artifacts, want 2", row.Account, row.Artifacts)
		}
	}
}

// Reordering must not spread one account's failure over the tenant: the
// artifacts an account has already given up stay taken, its remaining ones are
// abandoned, and everybody else is fetched to completion.
//
// The failure is in the transcript wave and the artifact it must abandon is in
// the recording wave, which is the only version of this the change left
// deterministic: artifacts inside one wave are fetched several at a time, so a
// sibling already in flight when its account fails runs to completion rather
// than being torn down. What the run stops handing out is everything not yet
// started — see intake/app's FaultAccount.
func TestTakeCustodyKeepsAFailureToItsOwnAccount(t *testing.T) {
	failing := transcriptOf("a-transcript")
	failing.fetch = func(context.Context) (io.ReadCloser, error) { return nil, errors.New("drive unavailable") }

	accounts := []sourceAccount{
		{source: "teams", upn: "a@example.com", status: accountOK, found: []discovered{
			failing, recordingOf("a-recording"),
		}},
		{source: "teams", upn: "b@example.com", status: accountOK, found: []discovered{
			transcriptOf("b-transcript"), recordingOf("b-recording"),
		}},
	}

	fetched, result := runTakeCustody(t, accounts)

	if slices.Contains(fetched, "a-recording") {
		t.Errorf("fetch order = %v, want the failed account's remaining artifacts abandoned", fetched)
	}
	if !slices.Contains(fetched, "b-recording") {
		t.Errorf("fetch order = %v, want the other account fetched to completion", fetched)
	}
	if got := result.Accounts[0]; got.Status != accountFailed || !strings.Contains(got.Reason, "drive unavailable") {
		t.Errorf("account a = %+v, want it failed with the fetch error", got)
	}
	if got := result.Accounts[1]; got.Status != accountOK || got.Artifacts != 2 {
		t.Errorf("account b = %+v, want both artifacts taken", got)
	}
}

func runTakeCustody(t *testing.T, accounts []sourceAccount) ([]string, meetingsResult) {
	t.Helper()

	var (
		mu      sync.Mutex
		fetched []string
	)
	for i := range accounts {
		for j := range accounts[i].found {
			artifact := accounts[i].found[j]
			if artifact.fetch != nil {
				continue
			}
			accounts[i].found[j].fetch = func(context.Context) (io.ReadCloser, error) {
				mu.Lock()
				fetched = append(fetched, artifact.locator)
				mu.Unlock()
				return io.NopCloser(strings.NewReader(bodyFor(artifact))), nil
			}
		}
	}

	data := objectstoretest.NewMemory()
	holding, err := lease.Acquire(t.Context(), data, "meetings/test.lease", "test-run")
	if err != nil {
		t.Fatalf("lease.Acquire() error = %v, want nil", err)
	}

	result, _, err := takeCustody(t.Context(), custody{
		store:    artifactstore.New(data, nil),
		ids:      intakeidgen.New(),
		runID:    "test-run",
		at:       time.Date(2026, 8, 21, 9, 0, 0, 0, time.UTC),
		progress: newMeetingsProgress(io.Discard, false, theme.NerdFont()),
		meter:    newSweepMeter(),
		holding:  holding,
	}, accounts)
	if err != nil {
		t.Fatalf("takeCustody() error = %v, want nil", err)
	}

	mu.Lock()
	defer mu.Unlock()
	return slices.Clone(fetched), result
}

// Teams sweeps first: a recording the Teams route takes this run is measured
// as it is stored, and the drive copy of the same bytes is then never fetched.
func TestADriveCopyOfARecordingTeamsTookThisRunIsNotFetched(t *testing.T) {
	teamsRecording := discovered{
		sourceKind: intakedomain.SourceKindTeams,
		kind:       teams.KindRecording,
		locator:    "teams-recording",
		mediaType:  "video/mp4",
	}
	driveCopy := recordingOf("drive-copy")
	driveCopy.quickXorHash = quickxor.String(bodyFor(driveCopy))
	driveOnly := recordingOf("drive-only")
	driveOnly.quickXorHash = quickxor.String("some other call")

	fetched, result := runTakeCustody(t, []sourceAccount{
		{source: "onedrive", upn: "ada@example.com", status: accountOK, found: []discovered{driveCopy, driveOnly}},
		{source: "teams", upn: "ada@example.com", status: accountOK, found: []discovered{teamsRecording}},
	})

	if want := []string{"teams-recording", "drive-only"}; !slices.Equal(fetched, want) {
		t.Errorf("fetched = %v, want %v", fetched, want)
	}
	if result.DriveRecordings.Held != 1 {
		t.Errorf("driveRecordings = %+v, want the drive copy held", result.DriveRecordings)
	}
}

func transcriptOf(locator string) discovered {
	return discovered{
		sourceKind: intakedomain.SourceKindTeams,
		kind:       teams.KindTranscript,
		locator:    locator,
		mediaType:  "text/vtt",
	}
}

func recordingOf(locator string) discovered {
	return discovered{
		sourceKind: intakedomain.SourceKindOneDrive,
		kind:       onedrive.KindRecording,
		locator:    locator,
		mediaType:  "video/mp4",
	}
}

// A transcript is read back and parsed, so its bytes have to be WebVTT; a
// recording is retained unread, so its bytes are whatever.
func bodyFor(artifact discovered) string {
	if artifact.kind == teams.KindTranscript {
		return "WEBVTT\n\n00:00:00.000 --> 00:00:01.000\n<v Ada>hello\n"
	}
	return "not really a video"
}

func TestMeetingsProgressNamesTheArtifactItIsAboutToFetch(t *testing.T) {
	// A count alone cannot say what a run is waiting on. The artifact is named
	// before the fetch, so the last line of a stalled run is the culprit.
	//
	// The source and the kind are drawn in the vocabulary the invocation
	// resolved: a mark under the font, and the same two words as before
	// without it. Both halves are asserted here, because a fetch line that
	// silently kept the words would leave the opt-out looking like it worked.
	var glyphed, plain bytes.Buffer
	artifact := discovered{
		sourceKind: intakedomain.SourceKindOneDrive,
		kind:       onedrive.KindRecording,
		locator:    strings.Repeat("A", 200) + "trailing1234",
	}
	newMeetingsProgress(&glyphed, true, theme.NerdFont()).fetching(2, 99, "someone@example.com", artifact)
	newMeetingsProgress(&plain, true, theme.PlainWords()).fetching(2, 99, "someone@example.com", artifact)

	for _, want := range []string{"2/99", "someone@example.com", "…trailing1234"} {
		if !strings.Contains(plain.String(), want) {
			t.Errorf("output = %q, want it to contain %q", plain.String(), want)
		}
	}
	for _, want := range []string{"onedrive", "recording"} {
		if !strings.Contains(plain.String(), want) {
			t.Errorf("plain output = %q, want it to name %q", plain.String(), want)
		}
		if strings.Contains(glyphed.String(), want) {
			t.Errorf("glyphed output = %q, want %q drawn as a mark", glyphed.String(), want)
		}
	}
	for _, want := range []string{
		theme.NerdFont().Source(string(intakedomain.SourceKindOneDrive)),
		theme.NerdFont().FileKind(onedrive.KindRecording),
	} {
		if !strings.Contains(glyphed.String(), want) {
			t.Errorf("glyphed output = %q, want it to contain %q", glyphed.String(), want)
		}
	}
}

// TestMeetingsProgressServesBothSweepsDirectly is U12's composition-root half. A
// refresh sweeps the same accounts twice — Teams collections, then drives — and
// both sweeps now report to this one value, with nothing standing in between
// bridging one adapter's types to the other's. The two WithProgress calls are
// the assertion: a wrapper would be needed for one of them if the ports had not
// converged, and the counters would not add up across the two if they had not.
func TestMeetingsProgressServesBothSweepsDirectly(t *testing.T) {
	var out bytes.Buffer
	reporter := newMeetingsProgress(&out, true, theme.NerdFont())

	teams.New(nil, teams.WithProgress(reporter))
	onedrive.New(nil, time.UTC, onedrive.WithProgress(reporter))

	// Two sweeps of two accounts each: the second must add to the first rather
	// than reset it, or the indicator counts backwards halfway through a run.
	reporter.Accounts(2)
	reporter.Accounts(2)
	reporter.AccountRead(progress.Account{UPN: "fraser@acme.test", Status: progress.StatusOK, Found: 3})
	reporter.AccountRead(progress.Account{UPN: "vos@acme.test", Status: progress.StatusSkipped, Reason: "no recordings folder"})

	for _, want := range []string{"[1/4] fraser@acme.test — 3 artifacts", "[2/4] vos@acme.test — skipped: no recordings folder"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output = %q, want it to contain %q", out.String(), want)
		}
	}
}

// TestNoAccountIsGivenARowOfItsOwnAndTheEnvelopeStillHasThemAll is the other
// half of the rows going: what they carried has to be somewhere an operator can
// still reach. The --json envelope is that place for a run nobody watched, and
// it keeps the reason the terminal no longer prints.
func TestNoAccountIsGivenARowOfItsOwnAndTheEnvelopeStillHasThemAll(t *testing.T) {
	result := meetingsResult{
		Accounts: []meetingsAccount{
			{Account: "fraser@acme.example", Source: "teams", Status: accountOK, Artifacts: 2},
			{Account: "guest@acme.example", Source: "onedrive", Status: accountSkipped, Reason: "no recordings folder"},
			{Account: "guest@acme.example", Source: "teams", Status: accountFailed, Reason: "429 throttled"},
		},
		Meetings:  1,
		Artifacts: map[string]int{"transcript": 2},
	}

	var stdout, stderr bytes.Buffer
	if err := renderMeetings(context.Background(), result, meetingsOptions{asJSON: true}, theme.PlainWords(), &stdout, &stderr); err != nil {
		t.Fatalf("renderMeetings(ctx, ) error = %v, want nil", err)
	}

	decoded := decodeMeetingsResult(t, stdout.Bytes())
	if len(decoded.Accounts) != 3 {
		t.Fatalf("accounts = %+v, want all three, skipped and failed included", decoded.Accounts)
	}
	for _, want := range []string{"no recordings folder", "429 throttled"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout = %s, want it to carry %q", stdout.String(), want)
		}
	}
}

// TestTheLiveLineCountsFailuresWhileTheSweepRuns is what the rows cost a
// non-verbose terminal, and what it gets back. A failure used to be legible
// only once every account had been read; the line the operator is already
// watching now carries the count, so a tenant going wrong is visible while
// stopping the run is still worth doing.
func TestTheLiveLineCountsFailuresWhileTheSweepRuns(t *testing.T) {
	if got := sweepLabel(7, 38, 12, 0); strings.Contains(got, "failed") {
		t.Errorf("label = %q, want no failure count on a clean sweep", got)
	}
	got := sweepLabel(7, 38, 12, 2)
	for _, want := range []string{"7/38 accounts", "12 artifacts found", "2 failed"} {
		if !strings.Contains(got, want) {
			t.Errorf("label = %q, want it to contain %q", got, want)
		}
	}
}

// TestAFailureAndASkipAreSaidAsTheyHappenUnderV keeps the reason reachable from
// a terminal at all: -v is where it lives now that no row is printed afterwards,
// and every line of it fits the pane it is read in.
func TestAFailureAndASkipAreSaidAsTheyHappenUnderV(t *testing.T) {
	for _, width := range []int{50, 60, 80} {
		t.Setenv("COLUMNS", strconv.Itoa(width))

		var out bytes.Buffer
		reporter := newMeetingsProgress(&out, true, theme.NerdFont())
		reporter.Accounts(2)
		reporter.AccountRead(progress.Account{UPN: "guest@acme.example", Status: progress.StatusFailed, Reason: "429 throttled"})
		reporter.AccountRead(progress.Account{UPN: "fraser@acme.example", Status: progress.StatusSkipped, Reason: "no recordings folder"})
		reporter.stop()

		// Measured against the lines joined: a reason is folded rather than cut,
		// so at 50 columns it legitimately arrives across two of them.
		lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
		whole := strings.Join(lines, " ")
		for _, want := range []string{"429 throttled", "no recordings folder"} {
			if !strings.Contains(whole, want) {
				t.Errorf("at %d columns, output = %q, want it to carry %q", width, out.String(), want)
			}
		}
		for _, line := range lines {
			if got := ansi.StringWidth(line); got > width {
				t.Errorf("at %d columns, line %q is %d cells wide", width, line, got)
			}
		}
	}
}

// TestAQuietSweepLeavesNoResidueBehindIt is the promise the live line rests on:
// what it draws is held on one line and taken back, so what a run piped into a
// file or a log holds is the phases and the summary — never a line per account
// and never a carriage return.
func TestAQuietSweepLeavesNoResidueBehindIt(t *testing.T) {
	var out bytes.Buffer
	reporter := newMeetingsProgress(&out, false, theme.NerdFont())
	reporter.phase("reading the tenant")
	reporter.Accounts(3)
	for _, upn := range []string{"a@acme.example", "b@acme.example", "c@acme.example"} {
		reporter.AccountRead(progress.Account{UPN: upn, Status: progress.StatusOK, Found: 1})
	}
	reporter.stop()

	if strings.ContainsAny(out.String(), "\r\x1b") {
		t.Errorf("output = %q, want nothing held in place where there is no terminal", out.String())
	}
	for _, upn := range []string{"a@acme.example", "b@acme.example", "c@acme.example"} {
		if strings.Contains(out.String(), upn) {
			t.Errorf("output = %q, want no line per account without -v", out.String())
		}
	}
}
