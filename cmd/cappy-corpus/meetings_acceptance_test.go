package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/gen/contract/runenvelope"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/lease"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// backfillFrom is the cutoff every acceptance run states.
//
// The fixtures carry fixed dates in August 2026, and the drive connector —
// unlike the Teams one, whose window is a $filter the fixture tenant ignores —
// applies its cutoff to what it reads. Without a stated cutoff these tests
// would assert whatever a seven-day window happens to include on the day they
// run, which is not a property worth having. Stating it also means the
// acceptance suite exercises the operator's backfill path rather than working
// around it. TestMeetingsDefaultWindowDoesNotReachBack pins the other side.
const backfillFrom = "2026-08-01"

func TestMeetingsAppOnlyRefusesChangedCaptures(t *testing.T) {
	env := newFixtureTenant(t)
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_ID", "fixture-app-client")
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_SECRET", "fixture-app-secret")

	var stdout, stderr bytes.Buffer
	code := execute([]string{"capture", "pull", "teams", "--app-only", "--on-changed", "capture"}, &stdout, &stderr)
	if code != exitInvalidInvocation || !strings.Contains(stderr.String(), "--on-changed") || env.tenant.requests() != 0 {
		t.Fatalf("app-only changed capture must be refused before fetching: exit %d, stderr %q, requests %d", code, stderr.String(), env.tenant.requests())
	}
}

// The direct app-only sweep uses no user token and keeps its own watermark.
func TestMeetingsAppOnlySweepsTheTenantWithoutAUserToken(t *testing.T) {
	env := newFixtureTenant(t)
	t.Setenv(envGraphRefreshToken, "")
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_ID", "fixture-app-client")
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_SECRET", "fixture-app-secret")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--app-only", "--since", backfillFrom, "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}
	result := decodeMeetingsResult(t, stdout.Bytes())
	if len(result.Accounts) != 4 || result.Meetings != 3 || result.Artifacts["transcript"] != 1 {
		t.Fatalf("result = %+v, want two enabled members' Teams and drives, three meetings and a transcript", result)
	}
	if !env.tenant.requested("/users") || env.tenant.requested("/me") {
		t.Fatal("app-only capture must enumerate users, never read /me")
	}
	if !env.tenant.requested("/users/user-vos/drive/root/children") {
		t.Fatal("the second member's drive was not read")
	}
	if env.tenant.requested("/users/guest/drive/root/children") || env.tenant.requested("/users/disabled/drive/root/children") {
		t.Fatal("a guest or disabled account was swept")
	}
	if _, err := os.ReadFile(filepath.Join(env.data, meetingsWatermarkKey)); !os.IsNotExist(err) {
		t.Fatalf("app-only capture touched the delegated watermark: %v", err)
	}
	if _, err := os.ReadFile(filepath.Join(env.data, meetingsAppOnlyWatermarkKey)); err != nil {
		t.Fatalf("app-only watermark: %v", err)
	}
}

// Unknown readers must not become an immutable capture; a later complete roster can be retried.
func TestMeetingsAppOnlyRetriesAnIncompleteRoster(t *testing.T) {
	for name, detail := range map[string]string{
		"missing roster":            `{"id":"meeting-trial-review-series","participants":{}}`,
		"organizer without address": `{"id":"meeting-trial-review-series","participants":{"organizer":{"identity":{"user":{"displayName":"Organizer"}}},"attendees":[{"upn":"attendee@acme.test"}]}}`,
		"different organizer":       `{"id":"meeting-trial-review-series","participants":{"organizer":{"upn":"other@acme.test"},"attendees":[{"upn":"attendee@acme.test"}]}}`,
		"attendee without address":  `{"id":"meeting-trial-review-series","participants":{"organizer":{"upn":"fraser@acme.test"},"attendees":[{"identity":{"user":{"displayName":"Attendee"}}}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			env := newFixtureTenant(t)
			t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_ID", "fixture-app-client")
			t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_SECRET", "fixture-app-secret")
			env.tenant.mu.Lock()
			env.tenant.detailOverride = detail
			env.tenant.mu.Unlock()

			var stdout, stderr bytes.Buffer
			if code := execute([]string{"capture", "pull", "teams", "--app-only", "--since", backfillFrom, "--json"}, &stdout, &stderr); code != exitOK {
				t.Fatalf("partial execute() = %d; stderr = %s", code, stderr.String())
			}
			result := decodeMeetingsResult(t, stdout.Bytes())
			if !slices.ContainsFunc(result.Accounts, func(a meetingsAccount) bool {
				return a.Account == "fraser@acme.test" && a.Source == "teams" && a.Status == accountFailed
			}) {
				t.Fatalf("incomplete roster did not fail the Teams account: %+v", result.Accounts)
			}
			store := artifactstore.New(localfs.New(env.data), nil)
			keys, err := store.List(t.Context(), intakedomain.SourceKindTeams)
			if err != nil || len(keys) != 0 {
				t.Fatalf("incomplete roster captured Teams artifacts: %v, %v", keys, err)
			}
			if _, err := os.Stat(filepath.Join(env.data, meetingsAppOnlyWatermarkKey)); !os.IsNotExist(err) {
				t.Fatalf("incomplete roster advanced the watermark: %v", err)
			}

			env.tenant.mu.Lock()
			env.tenant.detailOverride = ""
			env.tenant.mu.Unlock()
			stdout.Reset()
			stderr.Reset()
			if code := execute([]string{"capture", "pull", "teams", "--app-only", "--since", backfillFrom, "--json"}, &stdout, &stderr); code != exitOK {
				t.Fatalf("retry execute() = %d; stderr = %s", code, stderr.String())
			}
			keys, err = store.List(t.Context(), intakedomain.SourceKindTeams)
			if err != nil || len(keys) == 0 {
				t.Fatalf("complete roster was not captured on retry: %v, %v", keys, err)
			}
		})
	}
}

func TestMeetingsAppOnlyRetriesAnUnavailableArtifact(t *testing.T) {
	env := newFixtureTenant(t)
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_ID", "fixture-app-client")
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_SECRET", "fixture-app-secret")
	env.tenant.missing["transcript-trial-review"] = true

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--app-only", "--since", backfillFrom, "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("partial execute() = %d; stderr = %s", code, stderr.String())
	}
	result := decodeMeetingsResult(t, stdout.Bytes())
	if !slices.ContainsFunc(result.Accounts, func(a meetingsAccount) bool {
		return a.Account == "fraser@acme.test" && a.Source == "teams" && a.Status == accountFailed
	}) {
		t.Fatalf("unavailable artifact did not fail the account: %+v", result.Accounts)
	}
	if _, err := os.Stat(filepath.Join(env.data, meetingsAppOnlyWatermarkKey)); !os.IsNotExist(err) {
		t.Fatalf("unavailable artifact advanced the watermark: %v", err)
	}
}

// Re-reading identical bytes cannot silently substitute a stale sidecar's readers.
func TestMeetingsAppOnlyReportsAnIncompleteHeldSidecar(t *testing.T) {
	env := newFixtureTenant(t)
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_ID", "fixture-app-client")
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_SECRET", "fixture-app-secret")
	id, err := intakeidgen.New().NewIntakeID()
	if err != nil {
		t.Fatal(err)
	}
	const body = "WEBVTT\r\n\r\n" +
		"00:00:01.000 --> 00:00:04.000\r\n<v Mara Fraser>The lower block responded to the inoculant.</v>\r\n\r\n" +
		"00:00:03.500 --> 00:00:09.000\r\n<v Tess Vos>Only where the phosphorus was already low.</v>\r\n"
	store := artifactstore.New(localfs.New(env.data), nil)
	seed, err := store.Put(t.Context(), artifactstore.Request{
		IntakeID: id, RunID: intakedomain.RunRef(id),
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindTeams, Locator: "transcript-trial-review"},
		ArtifactKind: "transcript", MediaType: "text/vtt", CapturedAt: time.Date(2026, 8, 4, 11, 0, 0, 0, time.UTC),
		Body: strings.NewReader(body),
	})
	if err != nil {
		t.Fatalf("seed copied capture: %v", err)
	}
	sidecar := filepath.Join(env.data, filepath.FromSlash(artifactstore.SidecarKey(seed.Key)))
	before, err := os.ReadFile(sidecar)
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--app-only", "--since", backfillFrom, "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("partial execute() = %d; stderr = %s", code, stderr.String())
	}
	result := decodeMeetingsResult(t, stdout.Bytes())
	if !slices.ContainsFunc(result.Accounts, func(a meetingsAccount) bool {
		return a.Account == "fraser@acme.test" && a.Source == "teams" && a.Status == accountFailed
	}) {
		t.Fatalf("stale sidecar was reported as a successful Teams account: %+v", result.Accounts)
	}
	after, err := os.ReadFile(sidecar)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("immutable copied sidecar changed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.data, meetingsAppOnlyWatermarkKey)); !os.IsNotExist(err) {
		t.Fatalf("stale sidecar advanced the watermark: %v", err)
	}
}

// A held capture's complete roster is its occurrence's own: a recurring
// meeting's roster read later is the series', so a difference keeps what is
// held and does not fail the organizer.
func TestMeetingsAppOnlyKeepsAHeldCompleteRoster(t *testing.T) {
	env := newFixtureTenant(t)
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_ID", "fixture-app-client")
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_SECRET", "fixture-app-secret")
	id, err := intakeidgen.New().NewIntakeID()
	if err != nil {
		t.Fatal(err)
	}
	const body = "WEBVTT\r\n\r\n" +
		"00:00:01.000 --> 00:00:04.000\r\n<v Mara Fraser>The lower block responded to the inoculant.</v>\r\n\r\n" +
		"00:00:03.500 --> 00:00:09.000\r\n<v Tess Vos>Only where the phosphorus was already low.</v>\r\n"
	store := artifactstore.New(localfs.New(env.data), nil)
	seed, err := store.Put(t.Context(), artifactstore.Request{
		IntakeID: id, RunID: intakedomain.RunRef(id),
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindTeams, Locator: "transcript-trial-review"},
		ArtifactKind: "transcript", MediaType: "text/vtt", CapturedAt: time.Date(2026, 8, 4, 11, 0, 0, 0, time.UTC),
		Association: intakedomain.Association{Participants: []intakedomain.Participant{
			{Handle: "fraser@acme.test", Role: "organizer"},
			{Handle: "former-attendee@acme.test", Role: "attendee"},
		}},
		Body: strings.NewReader(body),
	})
	if err != nil {
		t.Fatalf("seed held capture: %v", err)
	}
	sidecar := filepath.Join(env.data, filepath.FromSlash(artifactstore.SidecarKey(seed.Key)))
	before, err := os.ReadFile(sidecar)
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--app-only", "--since", backfillFrom, "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}
	result := decodeMeetingsResult(t, stdout.Bytes())
	if slices.ContainsFunc(result.Accounts, func(a meetingsAccount) bool { return a.Status == accountFailed }) {
		t.Fatalf("a held complete roster failed an account: %+v", result.Accounts)
	}
	after, err := os.ReadFile(sidecar)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("held sidecar changed: %v", err)
	}
}

// The T1 acceptance test: a whole `cappy-corpus meetings` run against a fixture
// tenant, with no credential of consequence and no network.
//
// It asserts the meaning of the result — which meetings came out, what they
// say, and what a second run does — rather than the shape of the plumbing.
// Every unit test below it can pass while the wiring between them is wrong;
// this is the one that cannot.
func TestMeetingsEndToEndAgainstAFixtureTenant(t *testing.T) {
	env := newFixtureTenant(t)

	var stdout, stderr bytes.Buffer
	code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom, "--json"}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("execute() = %d, want 0; stderr = %s", code, stderr.String())
	}

	result := decodeMeetingsResult(t, stdout.Bytes())

	// Three transcripts and four recordings become five meetings. The trial
	// review holds its transcript, the Teams recording, and the drive's copy of
	// that same recording; the two standups are separate occurrences of one
	// series; and the partner briefing and the weekly leadership exist only as
	// files in the drive.
	if result.Meetings != 5 {
		t.Errorf("Meetings = %d, want 5; accounts = %+v", result.Meetings, result.Accounts)
	}
	if len(result.Published) != 5 {
		t.Errorf("Published = %v, want five notes", result.Published)
	}

	// The signed-in operator, read twice: once for Teams and once for their
	// drive.
	if len(result.Accounts) != 2 {
		t.Errorf("Accounts = %+v, want the operator once per source", result.Accounts)
	}

	notes := notesByName(t, env.vault)

	review, ok := notes["2026-08-04 Soil trial interpretation — Lower Saxony block.md"]
	if !ok {
		t.Fatalf("the trial review note is missing; the vault holds %v", names(notes))
	}
	for _, want := range []string{
		// The meeting's own start, not the transcript's creation time an hour
		// later, and the calendar date that start falls on in Berlin.
		"date: 2026-08-04",
		"occurredAt: 2026-08-04T09:30:00Z",
		`datePrecision: "datetime"`,
		`seriesKey: "meeting-trial-review-series"`,
		// The Graph roster, not the transcript's speakers: the guest agronomist
		// was in the meeting and said nothing.
		`  - "Partner Agronomist"`,
		// The two-line turn grammar, from the tenant's WebVTT.
		"**Mara Fraser** · 00:00:01–00:00:04\nThe lower block responded to the inoculant.\n",
	} {
		if !strings.Contains(review, want) {
			t.Errorf("the trial review note is missing %q:\n%s", want, review)
		}
	}

	// Two occurrences of one series are two notes. Merging on meetingId, or
	// taking the series' start as every occurrence's, would have produced one.
	for _, name := range []string{"2026-08-05 Weekly standup.md", "2026-08-12 Weekly standup.md"} {
		if _, ok := notes[name]; !ok {
			t.Errorf("%s is missing; the vault holds %v", name, names(notes))
		}
	}

	// The five meetings it just assembled are five stored meetings.
	rows := projectedRows(t, env.data)
	if len(rows) != 5 {
		t.Fatalf("the store projects %d meetings, want 5", len(rows))
	}
	if rows[0]["label"] != "2026-08-04 Soil trial interpretation — Lower Saxony block" {
		t.Errorf("rows[0].label = %v, want the first meeting by date", rows[0]["label"])
	}
}

// The drive's copy of the trial review recording is the Teams recording: one
// artifact reached two ways. A drive item asserts no meeting identifier at all,
// so identical bytes are the only thing that can join it to the meeting it
// belongs to — and an identical content hash is enough on its own.
func TestMeetingsMergesTheSameRecordingFoundInTwoPlaces(t *testing.T) {
	env := newFixtureTenant(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want 0; stderr = %s", code, stderr.String())
	}

	notes := notesByName(t, env.vault)
	review, ok := notes["2026-08-04 Soil trial interpretation — Lower Saxony block.md"]
	if !ok {
		t.Fatalf("the trial review note is missing; the vault holds %v", names(notes))
	}

	// One note, naming both sources — not two notes, and not a note that
	// forgot where half of it came from.
	for _, want := range []string{`  - "onedrive"`, `  - "teams"`} {
		if !strings.Contains(review, want) {
			t.Errorf("the trial review note is missing %q:\n%s", want, review)
		}
	}
	// And the transcript still supplies the meeting's words, its date and its
	// roster. A recording joining the group changes what the meeting is made
	// of, never what it says.
	if !strings.Contains(review, `datePrecision: "datetime"`) {
		t.Errorf("the drive's weaker date displaced the meeting's own start:\n%s", review)
	}
	if !strings.Contains(review, "The lower block responded to the inoculant.") {
		t.Errorf("the trial review note lost its transcript:\n%s", review)
	}
}

// Whether the drive route earns its sweep time is a count of what only it
// reached. The trial review's drive file is the Teams recording byte for byte;
// the briefing and the leadership recordings exist nowhere else. The count is
// the content hash custody already keys identity on, never the file's name or
// the date parsed out of it.
func TestMeetingsCountsDriveRecordingsTeamsAlreadyHeld(t *testing.T) {
	newFixtureTenant(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom, "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want 0; stderr = %s", code, stderr.String())
	}

	result := decodeMeetingsResult(t, stdout.Bytes())
	want := driveRecordings{ViaTeams: 1, DriveOnly: 2}
	if result.DriveRecordings != want {
		t.Errorf("driveRecordings = %+v, want %+v", result.DriveRecordings, want)
	}
	if summary := result.summary(theme.PlainWords()); !strings.Contains(summary, "drive recordings: 1 already via Teams, 2 drive only") {
		t.Errorf("summary = %q, want it to name both drive counts", summary)
	}
}

// The drive is mostly the Teams recordings again — 182 of 186 OneDrive
// captures on 2026-09-23 — and each is hundreds of megabytes. Graph states a
// drive item's QuickXorHash before its bytes are fetched, so a recording whose
// hash cappy already holds is not downloaded a second time. The drive items are
// cut from real delta pages; custody holds a Teams recording carrying the hash
// Graph stated for one of them.
func TestMeetingsDoesNotDownloadARecordingItAlreadyHolds(t *testing.T) {
	env := newFixtureTenant(t)
	env.tenant.drivePages = true

	const heldItem = "01S7LZVMF7IQCDRBZKLJB3KBIZZ5V54L7B"
	id, err := intakeidgen.New().NewIntakeID()
	if err != nil {
		t.Fatalf("NewIntakeID() error = %v", err)
	}
	if _, err := artifactstore.New(localfs.New(env.data), nil).Put(t.Context(), artifactstore.Request{
		IntakeID:     id,
		RunID:        intakedomain.RunRef(id),
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindTeams, Locator: "held-teams-recording"},
		ArtifactKind: "recording",
		MediaType:    "video/mp4",
		CapturedAt:   time.Date(2026, 6, 2, 3, 0, 0, 0, time.UTC),
		QuickXorHash: "bCS1wdETFBm3sO7smrO9TeMyVIQ=",
		Body:         strings.NewReader("the bytes a previous run measured"),
	}); err != nil {
		t.Fatalf("seed custody: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--since", "2026-05-01", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want 0; stderr = %s", code, stderr.String())
	}

	if env.tenant.requested("/users/user-fraser/drive/items/" + heldItem + "/content") {
		t.Error("a drive recording whose QuickXorHash custody holds was downloaded again")
	}
	for _, item := range []string{"01S7LZVMFW3QQZ2SL7EJAYGXZPZV7GI67G", "01S7LZVMABU6WBBLIBZFBLKDNBPROFDOQ2"} {
		if !env.tenant.requested("/users/user-fraser/drive/items/" + item + "/content") {
			t.Errorf("drive recording %s holds nothing cappy has and was not fetched", item)
		}
	}

	result := decodeMeetingsResult(t, stdout.Bytes())
	if result.DriveRecordings.Held != 1 {
		t.Errorf("driveRecordings = %+v, want the one held recording counted", result.DriveRecordings)
	}
	if summary := result.summary(theme.PlainWords()); !strings.Contains(summary, "1 held and not fetched") {
		t.Errorf("summary = %q, want it to say one drive recording was held and not fetched", summary)
	}
}

// A recording that exists only as a file in somebody's drive is still a
// meeting. Everything cappy knows about it comes out of the filename, and the
// note says exactly that rather than implying the calendar was consulted.
func TestMeetingsPublishesARecordingOnlyKnownToTheDrive(t *testing.T) {
	env := newFixtureTenant(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want 0; stderr = %s", code, stderr.String())
	}

	notes := notesByName(t, env.vault)
	briefing, ok := notes["2026-08-06 Partner briefing — inoculant supply.md"]
	if !ok {
		t.Fatalf("the drive-only recording produced no note; the vault holds %v", names(notes))
	}

	for _, want := range []string{
		// 15:00 in the filename is 15:00 in Berlin: the day, and a start
		// claimed only as approximate, the recording's rather than the
		// meeting's.
		"date: 2026-08-06",
		"occurredAt: 2026-08-06T13:00:00Z",
		`dateSource: "filename-parsed"`,
		`datePrecision: "approximate"`,
		`  - "onedrive"`,
		// A recording is retained, not transcribed, so the note
		// is a placeholder until a transcript turns up — and says so rather
		// than looking like a meeting where nobody spoke.
		"No transcript captured for this meeting yet.",
	} {
		if !strings.Contains(briefing, want) {
			t.Errorf("the briefing note is missing %q:\n%s", want, briefing)
		}
	}
}

// A first run reads seven days of recordings and no more, which is deliberate:
// a recording is hundreds of megabytes and a month of them is not something to
// pull before anybody asked for it. But that bound is only defensible if the
// history stays reachable, and it very nearly is not — the run writes a
// watermark, and every later run starts from that less the two-day overlap, so
// a drive recording older than the first window would otherwise be out of reach
// forever. --since is the way back, and this is the test that says so.
func TestSinceReachesBackPastTheWatermark(t *testing.T) {
	newFixtureTenant(t)

	// A bounded first run. The drive holds recordings from the 4th, the 6th and
	// the 7th; this admits the two later ones.
	if got := driveArtifacts(runMeetings(t, "--since", "2026-08-05")); got != 2 {
		t.Fatalf("first run took %d drive recordings, want only the two inside its window", got)
	}

	// That run wrote a watermark, and now the ordinary daily run cannot see
	// either of them — including the one it has never captured.
	if got := driveArtifacts(runMeetings(t)); got != 0 {
		t.Errorf("the watermarked run reached back for %d drive recordings, want 0", got)
	}

	// Unless the operator says otherwise. All three, the oldest for the first
	// time: the backfill is reachable from a flag rather than from hand-editing
	// the watermark file.
	if got := driveArtifacts(runMeetings(t, "--since", backfillFrom)); got != 3 {
		t.Errorf("--since took %d drive recordings, want all three: it did not reach past the watermark", got)
	}
}

// TestMeetingsDefaultWindowDoesNotReachBack is backfillFrom's other side: a
// first run that states no cutoff reads the drive from teams'
// InitialRecordingWindow back, so the fixture's August recordings, weeks older
// than any day this runs, are none of what it takes.
func TestMeetingsDefaultWindowDoesNotReachBack(t *testing.T) {
	newFixtureTenant(t)

	if got := driveArtifacts(runMeetings(t)); got != 0 {
		t.Errorf("a first run with no --since took %d drive recordings, want 0: the initial window reached back past its seven days", got)
	}
}

// runMeetings executes one refresh and decodes its result.
func runMeetings(t *testing.T, args ...string) meetingsResult {
	t.Helper()

	var stdout, stderr bytes.Buffer
	if code := execute(append([]string{"capture", "pull", "teams", "--json"}, args...), &stdout, &stderr); code != exitOK {
		t.Fatalf("execute(%v) = %d, want 0; stderr = %s", args, code, stderr.String())
	}

	result := decodeMeetingsResult(t, stdout.Bytes())
	return result
}

func driveArtifacts(result meetingsResult) int {
	total := 0
	for _, account := range result.Accounts {
		if account.Source == "onedrive" {
			total += account.Artifacts
		}
	}
	return total
}

// The second run of an unchanged tenant must write nothing: no note, no meeting
// document, no new capture. It is the property the whole design is arranged
// around, and the only one a daily cron job exercises every day.
func TestMeetingsSecondRunWritesNothing(t *testing.T) {
	env := newFixtureTenant(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom}, &stdout, &stderr); code != exitOK {
		t.Fatalf("first execute() = %d, want 0; stderr = %s", code, stderr.String())
	}
	before := snapshot(t, env.vault, env.data)

	stdout.Reset()
	stderr.Reset()
	// The same --since, because the watermark the first run wrote would
	// otherwise make the second run a no-op by never fetching anything.
	// Refetching every artifact and still writing nothing is the stronger
	// claim.
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom}, &stdout, &stderr); code != exitOK {
		t.Fatalf("second execute() = %d, want 0; stderr = %s", code, stderr.String())
	}

	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing published on an unchanged run", stdout.String())
	}
	if diff := changed(before, snapshot(t, env.vault, env.data)); diff != "" {
		t.Errorf("the second run rewrote artifacts:\n%s", diff)
	}
}

// A refresh is the captures→document edge: every capture its meetings were
// assembled from is an input, and every document and note it wrote an output.
// A second pass over the same window reads the same captures and writes
// nothing, so it records the reads and no output.
func TestMeetingsRecordsTheCaptureToDocumentEdge(t *testing.T) {
	env := newFixtureTenant(t)

	for range 2 {
		var stdout, stderr bytes.Buffer
		if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom}, &stdout, &stderr); code != exitOK {
			t.Fatalf("execute() = %d, want 0; stderr = %s", code, stderr.String())
		}
	}

	var runs []runenvelope.RunEnvelope
	for _, run := range clitest.ReadRuns(t, env.data) {
		if run.Tool == "mario meetings" {
			runs = append(runs, run)
		}
	}
	if len(runs) != 2 {
		t.Fatalf("meetings runs = %d, want 2", len(runs))
	}

	documents, err := filepath.Glob(filepath.Join(env.data, "meetings", "store", "*.meeting.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := refsOfKind(t, runs[0].Outputs, "meeting-document"); len(got) != len(documents) || len(got) != 5 {
		t.Errorf("document outputs = %d, want the five the store holds (%d)", len(got), len(documents))
	}
	if got := refsOfKind(t, runs[0].Outputs, "meeting-note"); len(got) != 5 {
		t.Errorf("note outputs = %d, want the five published", len(got))
	}

	for i, run := range runs {
		transcripts := refsOfKind(t, run.Inputs, "transcript")
		recordings := refsOfKind(t, run.Inputs, "recording")
		if len(transcripts) != 3 || len(recordings) == 0 {
			t.Errorf("run %d inputs = %d transcripts and %d recordings, want the three transcripts and the recordings", i, len(transcripts), len(recordings))
		}
	}
	if len(runs[1].Outputs) != 0 {
		t.Errorf("an unchanged refresh recorded outputs %+v", runs[1].Outputs)
	}
}

// One throttled meeting keeps what else was read and still exits 0.
func TestMeetingsPartialFailureKeepsWhatWasRead(t *testing.T) {
	env := newFixtureTenant(t)
	env.tenant.fail["meeting-weekly-standup-series"] = http.StatusTooManyRequests

	var stdout, stderr bytes.Buffer
	code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom, "--json"}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("execute() = %d, want 0; stderr = %s", code, stderr.String())
	}

	result := decodeMeetingsResult(t, stdout.Bytes())
	if len(result.Published) == 0 {
		t.Error("the meetings read were lost to the one that failed")
	}

	// The watermark must not advance past meetings a failed account may hold,
	// or the next run would never ask for them again.
	if _, err := os.Stat(filepath.Join(env.data, meetingsWatermarkKey)); !os.IsNotExist(err) {
		t.Errorf("the watermark advanced despite a failed account: %v", err)
	}
}

// The same account, the same throttled meeting, the same published notes — and
// a different exit code, because nobody is reading the summary.
//
// This is the measured half of the unit: the first hosted run exited 0 while
// four of forty organizers failed on a permissions error, which is survivable in
// a terminal and not survivable under a scheduler. It is asserted end to end and
// not only in the table because what was broken was the wiring — the envelope
// had said `"status": "partial"` the whole time.
//
// Under Daemon rather than Job, because the two differ in more than the exit
// code: a Job names a bucket and publishes into it, while a daemon runs the same
// local vault and data root this fixture stands up. The hosted Job's half of
// this is TestHostedFailedAccountLeavesTheWatermarkAlone.
func TestMeetingsPartialFailureUnderADaemonExitsNonZero(t *testing.T) {
	env := newFixtureTenant(t)
	env.tenant.fail["meeting-weekly-standup-series"] = http.StatusTooManyRequests
	t.Setenv(runtime.EnvProfile, runtime.Daemon.String())

	var stdout, stderr bytes.Buffer
	code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom, "--json"}, &stdout, &stderr)
	if code != exitCapabilityFailure {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitCapabilityFailure, stderr.String())
	}

	// The result is still whole. A non-zero exit says work was lost, not that
	// the run's output should be thrown away — what answered was read,
	// published, and described on stdout exactly as before.
	result := decodeMeetingsResult(t, stdout.Bytes())
	if len(result.Published) == 0 {
		t.Error("the meetings read were lost to the exit code")
	}
	if !strings.Contains(stderr.String(), "meetings account failed") {
		t.Errorf("stderr = %q, want an ERROR record naming the failed account", stderr.String())
	}
}

// Teams deletes an old transcript when its retention expires, which can happen
// between cappy listing it and cappy fetching it. That is one artifact gone,
// not a broken organizer: failing them for it would discard the artifacts still
// there and hold the watermark back for the whole tenant.
func TestMeetingsKeepsAnOrganizerWhoseArtifactVanished(t *testing.T) {
	env := newFixtureTenant(t)
	env.tenant.missing["transcript-standup-0805"] = true

	var stdout, stderr bytes.Buffer
	code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom, "--json"}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("execute() = %d, want 0; stderr = %s", code, stderr.String())
	}

	result := decodeMeetingsResult(t, stdout.Bytes())

	for _, account := range result.Accounts {
		if account.Status == accountFailed {
			t.Errorf("%s failed over one deleted transcript: %s", account.Account, account.Reason)
		}
	}
	// Four meetings, not five: the standup whose transcript is gone.
	if result.Meetings != 4 {
		t.Errorf("Meetings = %d, want 4; the other artifacts were dropped too", result.Meetings)
	}
	// And the loss is stated. An artifact that silently went missing looks
	// exactly like one that never existed.
	said := false
	for _, account := range result.Accounts {
		if strings.Contains(account.Reason, "gone before cappy could fetch") {
			said = true
		}
	}
	if !said {
		t.Errorf("the vanished artifact was not reported: %+v", result.Accounts)
	}

	// A run that lost nothing it could have kept still advances the watermark.
	if _, err := os.Stat(filepath.Join(env.data, meetingsWatermarkKey)); err != nil {
		t.Errorf("the watermark did not advance: %v", err)
	}
}

// Every account failing is a capability failure, not a quiet empty run.
func TestMeetingsEveryAccountFailingExitsOne(t *testing.T) {
	env := newFixtureTenant(t)
	env.tenant.fail["meeting-trial-review-series"] = http.StatusForbidden
	env.tenant.fail["user-fraser"] = http.StatusForbidden

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom}, &stdout, &stderr); code != exitCapabilityFailure {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitCapabilityFailure, stderr.String())
	}
}

type fixtureEnv struct {
	tenant *fixtureTenant
	vault  string
	data   string
}

// "One refresh at a time" is in the command's contract, and until the lease it
// was only ever hoped for. A second refresh of the same tenant does not start,
// and says who has it — the alternative is two runs writing the same keys.
func TestMeetingsRefusesASecondRefreshOfTheSameTenant(t *testing.T) {
	env := newFixtureTenant(t)

	if _, err := lease.Acquire(t.Context(), localfs.New(env.data), leaseKey("fixture-tenant"), "another-run"); err != nil {
		t.Fatalf("Acquire() error = %v, want nil", err)
	}

	var stdout, stderr bytes.Buffer
	code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom, "--json"}, &stdout, &stderr)
	if code != exitConflict {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitConflict, stderr.String())
	}
	if !strings.Contains(stderr.String(), "another-run") {
		t.Errorf("stderr = %q, want it to name the run holding the lease", stderr.String())
	}
	// Refused before the first Graph request, which is the point of taking the
	// lease early: a run that cannot publish should not read a whole tenant
	// first. The notes directory is not even created.
	if entries, err := os.ReadDir(env.vault); err == nil && len(entries) > 0 {
		t.Errorf("the refused run published %d notes", len(entries))
	}
}

// newFixtureTenant stands up a fake Graph and points a fully isolated cappy at
// it: no real vault, no real data directory, no real credential, no network.
func newFixtureTenant(t *testing.T) *fixtureEnv {
	t.Helper()

	tenant := newTenantServer(t)
	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse token grant: %v", err)
		}
		if r.Form.Get("grant_type") == "client_credentials" {
			if r.Form.Get("client_id") != "fixture-app-client" || r.Form.Get("client_secret") != "fixture-app-secret" || r.Form.Get("scope") != "https://graph.microsoft.com/.default" || r.Form.Get("refresh_token") != "" {
				t.Error("app-only token request did not carry the client credential and .default scope alone")
			}
		} else if r.Form.Get("grant_type") != "refresh_token" {
			t.Errorf("unexpected grant: %s", r.Form.Get("grant_type"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"fixture-token","expires_in":3600}`)
	}))
	t.Cleanup(login.Close)

	vault, data := t.TempDir(), t.TempDir()

	t.Setenv("CAPPY_MSGRAPH_TENANT_ID", "fixture-tenant")
	t.Setenv("CAPPY_MSGRAPH_CLIENT_ID", "fixture-client")
	t.Setenv(envGraphRefreshToken, "fixture-refresh-token-placeholder")
	t.Setenv(envGraphBaseURL, tenant.URL)
	t.Setenv(envGraphLoginURL, login.URL)
	t.Setenv(envVaultDir, vault)
	t.Setenv("CAPPY_DATA_DIR", data)
	t.Setenv(envCloudRunJob, "mario-intake-sweep") // a named source is captured on the hosted job only
	// The deployment shape decides this command's exit code on a partial run, so
	// it has to come from the test rather than from whatever the machine running
	// it happens to export. Both are cleared: a named bucket is a Job on its own,
	// and newHostedTenant sets it back afterwards.
	t.Setenv(runtime.EnvProfile, "")
	t.Setenv(envBucket, "")
	// Last, because secrets.Resolve reads a .env from the working directory and
	// from $HOME, and a developer's own must not be able to answer this test.
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())

	return &fixtureEnv{tenant: tenant, vault: filepath.Join(vault, "meetings"), data: data}
}

// fixtureTenant serves internal/intake/adapter/teams' fixtures, so the
// acceptance test and the adapter's own tests describe one tenant.
//
// It deliberately ignores the calendar window the connector sends: the
// fixtures carry fixed dates, and honouring it would make what this test
// covers depend on the day it runs.
type fixtureTenant struct {
	*httptest.Server
	fixtures string
	// fail, when set for a meeting id or for "me", is the status its reads
	// answer with instead of a fixture.
	fail map[string]int
	// missing are artifact ids whose bytes 404, as Teams answers once retention
	// has removed a transcript cappy had already listed.
	missing map[string]bool

	// seen counts requests, so a test can assert a run stopped before reading
	// the tenant at all. Guarded because the connectors read accounts
	// concurrently.
	mu   sync.Mutex
	seen int
	// paths is every path asked for, so a test can assert bytes were never
	// requested.
	paths []string
	// drivePages answers the recordings folder with items cut from a real
	// drive's delta pages, each carrying the QuickXorHash Graph stated.
	drivePages     bool
	detailOverride string
	// writes is every request that was not a GET: a sweep reads the tenant
	// and changes nothing in it.
	writes []string
}

func (tn *fixtureTenant) requested(path string) bool {
	tn.mu.Lock()
	defer tn.mu.Unlock()

	return slices.Contains(tn.paths, path)
}

func (tn *fixtureTenant) requests() int {
	tn.mu.Lock()
	defer tn.mu.Unlock()

	return tn.seen
}

func newTenantServer(t *testing.T) *fixtureTenant {
	t.Helper()

	// Resolved before the test chdirs away from the package directory.
	fixtures, err := filepath.Abs(filepath.Join("..", "..", "testdata", "teams"))
	if err != nil {
		t.Fatalf("resolve fixtures: %v", err)
	}

	tn := &fixtureTenant{fixtures: fixtures, fail: map[string]int{}, missing: map[string]bool{}}
	tn.Server = httptest.NewServer(http.HandlerFunc(tn.serve))
	t.Cleanup(tn.Close)
	return tn
}

func (tn *fixtureTenant) serve(w http.ResponseWriter, r *http.Request) {
	tn.mu.Lock()
	tn.seen++
	tn.paths = append(tn.paths, r.URL.Path)
	if r.Method != http.MethodGet {
		tn.writes = append(tn.writes, r.Method+" "+r.URL.Path)
	}
	detailOverride := tn.detailOverride
	tn.mu.Unlock()

	path := r.URL.Path
	parts := strings.Split(strings.Trim(path, "/"), "/")

	organizer, failing := "", ""
	switch {
	case len(parts) >= 2 && parts[0] == "users":
		organizer, failing = parts[1], parts[1]
	case len(parts) == 4 && parts[1] == "onlineMeetings":
		failing = parts[2]
	case path == "/me":
		failing = "me"
	}

	if status, ok := tn.fail[failing]; ok {
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "0") // as Graph says when to come back; no real backoff
		}
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"error":{"code":"Forced","message":"fixture failure %d"}}`, status)
		return
	}

	switch {
	case path == "/users":
		_, _ = io.WriteString(w, `{"value":[
			{"id":"user-vos","userPrincipalName":"vos@acme.test","accountEnabled":true,"userType":"Member"},
			{"id":"guest","accountEnabled":true,"userType":"Guest"},
			{"id":"disabled","accountEnabled":false,"userType":"Member"},
			{"id":"user-fraser","userPrincipalName":"fraser@acme.test","accountEnabled":true,"userType":"Member"}]}`)
	case strings.Contains(path, "/onlineMeetings/getAll"):
		if !strings.Contains(path, "startDateTime=") {
			http.Error(w, "missing collection window", http.StatusBadRequest)
			return
		}
		switch {
		case organizer != "user-fraser":
			_, _ = io.WriteString(w, `{"value":[]}`)
		case strings.Contains(path, "getAllRecordings"):
			tn.write(w, "meeting-trial-review-series.recordings.json")
		default:
			tn.write(w, "meeting-trial-review-series.transcripts.json")
		}
	case strings.Contains(path, "/adhocCalls/getAllTranscripts"):
		_, _ = io.WriteString(w, `{"value":[]}`)
	case len(parts) == 4 && parts[0] == "users" && parts[2] == "onlineMeetings":
		if detailOverride != "" {
			_, _ = io.WriteString(w, detailOverride)
		} else {
			tn.write(w, parts[3]+".json")
		}
	case path == "/me":
		tn.write(w, "me.json")
	case path == "/me/calendarView":
		tn.write(w, "calendar.json")
	case path == "/me/onlineMeetings":
		tn.lookup(w, r.URL.Query().Get("$filter"))
	case strings.HasSuffix(path, "/drive/root/children"):
		tn.driveRoot(w, organizer)
	case strings.HasSuffix(path, "/drive/items/folder-recordings/children") && tn.drivePages:
		tn.write(w, filepath.Join("..", "onedrive", "delta.page-001.json"))
	case strings.HasSuffix(path, "/root/delta"):
		tn.write(w, filepath.Join("..", "onedrive", "delta.page-002.json"))
	case strings.HasSuffix(path, "/drive/items/folder-recordings/children"):
		tn.write(w, filepath.Join("..", "onedrive", "recordings.json"))
	case strings.Contains(path, "/drive/items/"):
		tn.driveContent(w, filepath.Base(filepath.Dir(path)))
	case strings.HasSuffix(path, "/content"):
		tn.content(w, path)
	case len(parts) == 4 && parts[1] == "onlineMeetings":
		tn.collection(w, parts[2]+"."+parts[3]+".json")
	default:
		tn.write(w, "")
	}
}

// lookup answers a JoinWebUrl filter with the meeting its link names, or with
// none where no fixture holds it — a meeting Graph no longer knows.
func (tn *fixtureTenant) lookup(w http.ResponseWriter, filter string) {
	_, link, _ := strings.Cut(filter, "meetup-join/")
	data, err := os.ReadFile(filepath.Join(tn.fixtures, strings.TrimSuffix(link, "'")+".json"))
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		_, _ = io.WriteString(w, `{"value":[]}`)
		return
	}
	_, _ = fmt.Fprintf(w, `{"value":[%s]}`, data)
}

// driveRoot answers the root listing for the one account that has ever recorded
// a meeting. Its recordings folder is German, as the target tenant's is.
func (tn *fixtureTenant) driveRoot(w http.ResponseWriter, organizer string) {
	if organizer != "user-fraser" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"value":[]}`)
		return
	}
	tn.write(w, filepath.Join("..", "onedrive", "root.json"))
}

// driveContent serves a drive item's bytes.
//
// The trial review's file is byte-for-byte the recording Teams served: it is
// one recording reached two ways, which is the whole reason a drive item needs
// no meeting identifier to find its meeting. The briefing's bytes are its own,
// because nothing else in the tenant knows about it.
func (tn *fixtureTenant) driveContent(w http.ResponseWriter, item string) {
	source := item
	if item == "drive-recording-trial-review" {
		source = "recording-trial-review"
	}
	w.Header().Set("Content-Type", "video/mp4")
	_, _ = io.WriteString(w, recordingBytes(source))
}

// collection answers a meeting's transcripts or recordings; a meeting the
// fixtures hold none for answers empty, as Graph does.
func (tn *fixtureTenant) collection(w http.ResponseWriter, name string) {
	if _, err := os.Stat(filepath.Join(tn.fixtures, name)); err != nil {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"value":[]}`)
		return
	}
	tn.write(w, name)
}

// content serves an artifact's bytes, distinct per artifact: identical bytes
// across two meetings would merge them on contentHash, and the test would be
// asserting an accident.
func (tn *fixtureTenant) content(w http.ResponseWriter, path string) {
	id := filepath.Base(filepath.Dir(path))

	if tn.missing[id] {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":"itemNotFound","message":"deleted by retention"}}`)
		return
	}

	if strings.Contains(path, "/recordings/") {
		// Not a real MP4, but not a transcript either: what matters is that
		// cappy retains it without trying to read it.
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = io.WriteString(w, recordingBytes(id))
		return
	}

	w.Header().Set("Content-Type", "text/vtt")
	if id == "transcript-trial-review" {
		_, _ = io.WriteString(w, "WEBVTT\r\n\r\n"+
			"00:00:01.000 --> 00:00:04.000\r\n<v Mara Fraser>The lower block responded to the inoculant.</v>\r\n\r\n"+
			"00:00:03.500 --> 00:00:09.000\r\n<v Tess Vos>Only where the phosphorus was already low.</v>\r\n")
		return
	}
	_, _ = fmt.Fprintf(w,
		"WEBVTT\r\n\r\n00:00:02.000 --> 00:00:05.000\r\n<v Mara Fraser>Nothing to report from %s.</v>\r\n", id)
}

// recordingBytes is one recording's content, distinct per artifact: identical
// bytes across two meetings would merge them on contentHash, and
// a test that did that by accident would be asserting the accident.
func recordingBytes(id string) string {
	return "\x00\x00\x00\x18ftypmp42 fixture recording " + id
}

func (tn *fixtureTenant) write(w http.ResponseWriter, name string) {
	data, err := os.ReadFile(filepath.Join(tn.fixtures, name))
	if name == "" || err != nil {
		// A meeting with no fixture is one deleted from the calendar, which is
		// exactly what Graph says about it.
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":"itemNotFound","message":"no fixture"}}`)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(strings.ReplaceAll(string(data), "GRAPH", tn.URL)))
}

func notesByName(t *testing.T, dir string) map[string]string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read vault %s: %v", dir, err)
	}

	notes := make(map[string]string, len(entries))
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatalf("read note: %v", err)
		}
		notes[entry.Name()] = string(data)
	}
	return notes
}

func names(notes map[string]string) []string {
	out := make([]string, 0, len(notes))
	for name := range notes {
		out = append(out, name)
	}
	return out
}

// snapshot records every file under the given roots with its size, so a test
// can assert a run wrote nothing new and rewrote nothing old.
func snapshot(t *testing.T, roots ...string) map[string]int64 {
	t.Helper()

	found := map[string]int64{}
	for _, root := range roots {
		err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return err
			}
			found[path] = info.Size()
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	return found
}

// changed reports files that appeared or altered, ignoring the run log and the
// watermark: those are supposed to change, because they are what records that
// cappy looked and found nothing to do.
func changed(before, after map[string]int64) string {
	separator := string(filepath.Separator)

	var out []string
	for path, size := range after {
		// Run records, the watermark and the lease are the three things whose
		// whole purpose is to move. Everything else cappy writes is an artifact,
		// and an unchanged tenant must leave every one of them exactly as it was.
		if strings.Contains(path, separator+"runs"+separator) ||
			strings.Contains(path, "watermark") ||
			strings.HasSuffix(path, ".lease") {
			continue
		}
		if was, existed := before[path]; !existed {
			out = append(out, "appeared: "+path)
		} else if was != size {
			out = append(out, "rewritten: "+path)
		}
	}
	return strings.Join(out, "\n")
}
