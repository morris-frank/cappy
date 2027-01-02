package domain_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/automation/domain"
)

const standupURL = "https://teams.microsoft.com/l/meetup-join/19%3ameeting_standup%40thread.v2/0?context=%7b%22Tid%22%3a%22t%22%2c%22Oid%22%3a%22o%22%7d"

func TestThreadIDReadsTheChatThreadFromAJoinURLOrASeriesKey(t *testing.T) {
	if got := domain.ThreadID(standupURL); got != "19:meeting_standup@thread.v2" {
		t.Fatalf("ThreadID = %q", got)
	}
	if got := domain.ThreadID("https://teams.microsoft.com/meet/123?p=x"); got != "" {
		t.Fatalf("a join URL without a thread names none, got %q", got)
	}
	// base64("1*o*0**19:meeting_standup@thread.v2"), as Teams writes meetingId.
	if got := domain.ThreadFromSeriesKey("MSpvKjAqKjE5Om1lZXRpbmdfc3RhbmR1cEB0aHJlYWQudjI="); got != "19:meeting_standup@thread.v2" {
		t.Fatalf("ThreadFromSeriesKey = %q", got)
	}
	if got := domain.ThreadFromSeriesKey("not base64"); got != "" {
		t.Fatalf("an unreadable series key names no thread, got %q", got)
	}
}

func TestReconcileNamesEveryExpectedMeetingWithoutATranscript(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	at := func(day, hour int) time.Time { return time.Date(2031, 3, day, hour, 0, 0, 0, berlin) }
	expect := func(day int, joinURL string) domain.ExpectedMeeting {
		return domain.ExpectedMeeting{Subject: "standup", JoinURL: joinURL, Organizer: "ada@acme.example", Start: at(day, 9), End: at(day, 10)}
	}
	thread := "19:meeting_standup@thread.v2"
	held := []domain.HeldMeeting{
		{Label: "day 3", Thread: thread, Date: "2031-03-03", Transcribed: true},
		// Day 4: a recording alone, its transcript never came.
		{Label: "day 4", Thread: thread, Date: "2031-03-04"},
		// Day 6: the transcript, and an empty shell of the same meeting beside it.
		{Label: "day 6", Thread: thread, Date: "2031-03-06", Transcribed: true},
		{Label: "day 6 shell", Date: "2031-03-06", Attendees: []string{"ada@acme.example"}},
		// Day 7's transcript was dated a day late from its publication time.
		{Label: "day 7", Thread: thread, Date: "2031-03-08", Approximate: true, Transcribed: true},
		// Someone else's meeting on day 5 with the same title is no match.
		{Label: "day 5 other", Date: "2031-03-05", Organizer: "bob@acme.example", Transcribed: true},
	}
	expected := []domain.ExpectedMeeting{
		expect(3, standupURL), expect(4, standupURL), expect(5, standupURL),
		expect(6, standupURL), expect(7, standupURL), expect(9, standupURL),
	}
	now := at(9, 10).Add(30 * time.Minute)

	got := domain.Reconcile(expected, held, now, time.Hour, berlin)

	if got.Pending != 1 {
		t.Errorf("day 9 is still inside its grace, Pending = %d", got.Pending)
	}
	if got.Checked != 5 {
		t.Errorf("Checked = %d, want 5", got.Checked)
	}
	want := map[string]domain.GapReason{"2031-03-04": domain.GapNoTranscript, "2031-03-05": domain.GapNothingHeld}
	if len(got.Gaps) != len(want) {
		t.Fatalf("Gaps = %+v", got.Gaps)
	}
	for _, gap := range got.Gaps {
		if want[gap.Date] != gap.Reason {
			t.Errorf("gap on %s = %q, want %q", gap.Date, gap.Reason, want[gap.Date])
		}
	}
	if len(got.Duplicates) != 1 || got.Duplicates[0].Shell != "day 6 shell" || got.Duplicates[0].Of != "day 6" {
		t.Errorf("Duplicates = %+v, want the day 6 shell beside day 6", got.Duplicates)
	}
}
