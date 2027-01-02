package app_test

import (
	"context"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/automation/app"
	"github.com/morris-frank/cappy/internal/automation/domain"
)

type corpus []domain.HeldMeeting

func (c corpus) Held(context.Context) ([]domain.HeldMeeting, error) { return c, nil }

// Every admitted meeting past its grace without a transcript is a gap, and a
// user whose calendar was not read is unread rather than gapless.
func TestReconcileListsAdmittedMeetingsWithNoTranscript(t *testing.T) {
	tn := newTenant()
	for user, events := range tn.calendars {
		for i := range events {
			events[i].StartDateTime, events[i].EndDateTime = "2031-03-03T09:00:00", "2031-03-03T10:00:00"
		}
		tn.calendars[user] = events
	}
	window, err := domain.NewWindow(time.Date(2031, 3, 3, 0, 0, 0, 0, time.UTC), time.Date(2031, 3, 4, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	held := corpus{{Label: "internal", JoinURL: "internal", Date: "2031-03-03", Transcribed: true}}
	now := time.Date(2031, 3, 3, 12, 0, 0, 0, time.UTC)

	users, err := app.Reconcile(t.Context(), tn, tn, []string{"acme.example"}, window, held, now, time.Hour, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"ada": {"alias", "gone"}, "bob": {"bob-to-ada"}}
	for _, user := range users {
		if user.ID == "cy" {
			if user.Unread == nil {
				t.Errorf("cy's dead token must read as unread, got %+v", user)
			}
			continue
		}
		var got []string
		for _, gap := range user.Gaps {
			if gap.Reason != domain.GapNothingHeld {
				t.Errorf("%s: %q reason %q", user.ID, gap.Subject, gap.Reason)
			}
			got = append(got, gap.Subject)
		}
		if len(got) != len(want[user.ID]) || len(got) > 0 && got[0] != want[user.ID][0] {
			t.Errorf("%s gaps = %v, want %v", user.ID, got, want[user.ID])
		}
	}
	if len(tn.writes) != 0 {
		t.Errorf("reconciliation wrote %v", tn.writes)
	}
}
