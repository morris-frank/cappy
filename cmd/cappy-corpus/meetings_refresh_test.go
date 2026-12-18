package main

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/intake/adapter/teams"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/lease"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// TestRefreshCutoffsLetAnOperatorStatedSinceReplaceBothWindows pins the
// windows a refresh reads: the watermark's, or --force's initial ones, unless
// --since states a cutoff, which replaces both and outranks --force.
func TestRefreshCutoffsLetAnOperatorStatedSinceReplaceBothWindows(t *testing.T) {
	startedAt := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	watermark := startedAt.Add(-6 * time.Hour)
	since := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name string
		run  meetingsRun
		want teams.Cutoffs
	}{
		{"watermark", meetingsRun{}, teams.CutoffsFrom(startedAt, watermark, false)},
		{"force", meetingsRun{force: true}, teams.CutoffsFrom(startedAt, watermark, true)},
		{"since", meetingsRun{since: since}, teams.Cutoffs{Transcripts: since, Recordings: since}},
		{"since over force", meetingsRun{since: since, force: true}, teams.Cutoffs{Transcripts: since, Recordings: since}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := refreshCutoffs(startedAt, watermark, tc.run); got != tc.want {
				t.Fatalf("refreshCutoffs = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// TestTheWatermarkAdvancesOnlyWhenNoAccountFailed pins the refresh's last
// write: a failed organizer holds meetings cappy has not seen, so a run with
// one leaves the watermark where it was, and a clean run moves it.
func TestTheWatermarkAdvancesOnlyWhenNoAccountFailed(t *testing.T) {
	startedAt := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name     string
		statuses []string
		want     time.Time
	}{
		{"clean", []string{accountOK, accountOK}, startedAt},
		{"one failed", []string{accountOK, accountFailed}, time.Time{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &meetingsRefresh{data: objectstoretest.NewMemory(), watermarkKey: meetingsWatermarkKey}
			var result meetingsResult
			for _, status := range tc.statuses {
				result.Accounts = append(result.Accounts, meetingsAccount{Status: status})
			}

			if err := r.advanceWatermark(t.Context(), result, startedAt); err != nil {
				t.Fatalf("advanceWatermark = %v, want nil", err)
			}
			got, err := readWatermark(t.Context(), r.data, meetingsWatermarkKey)
			if err != nil {
				t.Fatalf("readWatermark = %v, want nil", err)
			}
			if !got.Equal(tc.want) {
				t.Errorf("watermark = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestAFetch404FailsTheAccountOnlyUnderAppOnlyAccess pins how custody reads a
// Graph 404 between discovery and fetch: delegated, it is one artifact that
// vanished and the organizer stays ok; app-only, it is the organizer's failure.
func TestAFetch404FailsTheAccountOnlyUnderAppOnlyAccess(t *testing.T) {
	for _, tc := range []struct {
		name       string
		appOnly    bool
		wantStatus string
		wantReason string
	}{
		{"delegated", false, accountOK, "1 artifacts were gone"},
		{"app-only", true, accountFailed, "404"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gone := transcriptOf("gone")
			gone.fetch = func(context.Context) (io.ReadCloser, error) {
				return nil, &msgraph.Error{StatusCode: 404, URL: "https://graph.example/gone"}
			}
			accounts := []sourceAccount{
				{source: "teams", upn: "ada@example.com", status: accountOK, found: []discovered{gone}},
			}

			data := objectstoretest.NewMemory()
			holding, err := lease.Acquire(t.Context(), data, "meetings/test.lease", "test-run")
			if err != nil {
				t.Fatalf("lease.Acquire() error = %v, want nil", err)
			}
			result, captures, err := takeCustody(t.Context(), custody{
				store:    artifactstore.New(data, nil),
				ids:      intakeidgen.New(),
				runID:    "test-run",
				appOnly:  tc.appOnly,
				at:       time.Date(2026, 8, 21, 9, 0, 0, 0, time.UTC),
				progress: newMeetingsProgress(io.Discard, false, theme.NerdFont()),
				meter:    newSweepMeter(),
				holding:  holding,
			}, accounts)
			if err != nil {
				t.Fatalf("takeCustody() error = %v, want nil", err)
			}

			if len(captures) != 0 {
				t.Errorf("captures = %d, want none", len(captures))
			}
			got := result.Accounts[0]
			if got.Status != tc.wantStatus || !strings.Contains(got.Reason, tc.wantReason) {
				t.Errorf("account = %+v, want status %q with a reason containing %q", got, tc.wantStatus, tc.wantReason)
			}
		})
	}
}

// TestACaptureKeepsItsKindThroughCustody pins toCapture's reuse of fromIntake:
// the capture's Kind is read back off the intake custody wrote, so a recording
// and a transcript must each come out as the kind they were discovered as —
// the first time, and again when custody answers from what it already held.
func TestACaptureKeepsItsKindThroughCustody(t *testing.T) {
	for _, artifact := range []discovered{transcriptOf("t"), recordingOf("r")} {
		t.Run(artifact.kind, func(t *testing.T) {
			artifact.fetch = func(context.Context) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader(bodyFor(artifact))), nil
			}
			c := custody{
				store: artifactstore.New(objectstoretest.NewMemory(), nil),
				ids:   intakeidgen.New(),
				runID: "01900000-0000-7000-8000-000000000000",
				at:    time.Date(2026, 8, 21, 9, 0, 0, 0, time.UTC),
				meter: newSweepMeter(),
			}
			for _, pass := range []string{"stored", "held"} {
				capture, _, err := store(t.Context(), c, artifact)
				if err != nil {
					t.Fatalf("%s: store() error = %v, want nil", pass, err)
				}
				if want := meetingdomain.Kind(artifact.kind); capture.Kind != want {
					t.Errorf("%s: capture.Kind = %q, want %q", pass, capture.Kind, want)
				}
			}
		})
	}
}
