package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	automationapp "github.com/morris-frank/cappy/internal/automation/app"
	automationdomain "github.com/morris-frank/cappy/internal/automation/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

func TestCaptureRecordIsANoOpUntilOptedIn(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv(envRecordingDomains, "")
	var stdout, stderr bytes.Buffer
	if err := autoRecord(t.Context(), true, defaultRecordDays, defaultReconcileDays, &stdout, &stderr); err != nil {
		t.Fatalf("autoRecord = %v, want a disabled no-op", err)
	}
	var envelope struct {
		Status string
		Data   recordResult
	}
	if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Status != "ok" || envelope.Data.Enabled || envelope.Data.Disabled == "" {
		t.Errorf("envelope = %+v, want ok and disabled with a reason", envelope)
	}
	if !bytes.Contains(stderr.Bytes(), []byte("disabled")) {
		t.Errorf("stderr = %q, want it to say the pass is disabled", stderr.String())
	}
}

func TestCaptureRecordOptedInWithoutTeamsSignInIsDisabled(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv(envRecordingDomains, "acme.example")
	var stdout bytes.Buffer
	if err := autoRecord(t.Context(), true, defaultRecordDays, defaultReconcileDays, &stdout, &bytes.Buffer{}); err != nil {
		t.Fatalf("autoRecord = %v, want a disabled no-op", err)
	}
	if !bytes.Contains(stdout.Bytes(), []byte("[teams_signin] is not configured")) {
		t.Errorf("stdout = %s, want it to name [teams_signin]", stdout.String())
	}
}

func TestRenderRecordSummarisesAPass(t *testing.T) {
	start := time.Date(2026, 10, 26, 9, 0, 0, 0, time.UTC)
	window, err := automationdomain.NewWindow(start, start.AddDate(0, 0, 7))
	if err != nil {
		t.Fatal(err)
	}
	pass := func(applied bool, on, off automationapp.Decision) automationapp.Pass {
		return automationapp.Pass{Window: window, Domains: []string{"acme.example"}, Applied: applied, Users: []automationapp.UserPass{
			{ID: "1", UPN: "a@acme.example", Seen: 4, Decisions: []automationapp.MeetingDecision{
				{MeetingID: "m1", Decision: on},
				{MeetingID: "m2", Decision: off, Reason: "an external invitee"},
				{MeetingID: "m3", Decision: automationapp.DecisionAlreadyOn},
				{MeetingID: "m4", Decision: automationapp.DecisionFailed, Err: errors.New("403")},
			}},
			{ID: "2", UPN: "b@acme.example", Skipped: errors.New("token revoked")},
		}}
	}
	for _, tc := range []struct {
		name string
		pass automationapp.Pass
		want string
	}{
		{
			"applied", pass(true, automationapp.DecisionEnabled, automationapp.DecisionDisabled),
			"1 enabled, 1 disabled across 2 registered users, 1 skipped, 1 meetings refused",
		},
		{
			"dry run", pass(false, automationapp.DecisionWouldEnable, automationapp.DecisionWouldDisable),
			"would enable 1, would disable 1 across 2 registered users, 1 skipped, 1 meetings refused (dry run: nothing was written)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := renderRecord(tc.pass)
			if got := result.summary(); got != tc.want {
				t.Errorf("summary = %q, want %q", got, tc.want)
			}
			if result.Window.Start != "2026-10-26T09:00:00Z" || !result.Enabled || result.Applied != tc.pass.Applied {
				t.Errorf("result = %+v, want the pass's window, enabled and its applied", result)
			}
			if skipped := result.Users[1].Skipped; skipped != "token revoked" {
				t.Errorf("skipped = %q, want the token's error", skipped)
			}
			if row := result.Users[0].Rows[3]; row.Decision != "failed" || row.Error != "403" {
				t.Errorf("failed row = %+v, want Graph's answer", row)
			}
			if row := result.Users[0].Rows[0]; row.Error != "" {
				t.Errorf("decided row = %+v, want no error", row)
			}
		})
	}
}

// A gap and an unread calendar both reach the summary: an unread calendar is
// never counted as one without gaps.
func TestRecordSummaryNamesMissingTranscriptsAndUnreadCalendars(t *testing.T) {
	start := time.Date(2031, 3, 3, 8, 0, 0, 0, time.UTC)
	checks := renderTranscripts([]automationapp.UserReconciliation{
		{UPN: "a@acme.example", Reconciliation: automationdomain.Reconciliation{Checked: 2, Gaps: []automationdomain.Gap{
			{Subject: "standup", Start: start, Reason: automationdomain.GapNoTranscript, Held: []string{"2031-03-03 standup"}},
		}}},
		{UPN: "b@acme.example", Unread: errors.New("token revoked")},
	}, time.UTC)
	result := recordResult{Enabled: true, Applied: true, Users: []recordUser{}, Transcripts: checks}
	if got, want := result.transcriptSummary(), "; 1 meetings without a transcript, 1 calendars unread"; got != want {
		t.Errorf("summary = %q, want %q", got, want)
	}
	if gap := checks[0].Gaps[0]; gap.Start != "2031-03-03 08:00" || gap.Reason != "no-transcript" {
		t.Errorf("gap = %+v", gap)
	}
	if checks[1].Gaps == nil || checks[1].Unread != "token revoked" {
		t.Errorf("unread user = %+v, want its reason and an empty gap list", checks[1])
	}
	if got := (recordResult{Unchecked: "bucket unreadable"}).transcriptSummary(); got != "; transcripts unchecked: bucket unreadable" {
		t.Errorf("unchecked summary = %q", got)
	}
}
