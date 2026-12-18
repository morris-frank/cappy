package domain_test

import (
	"testing"

	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
)

func TestAnIntakeIsReadByTheHandlesItWasBetween(t *testing.T) {
	intake := domain.Intake{Association: domain.Association{Participants: []domain.Participant{
		{DisplayName: "Ada", Handle: "Ada@Acme.example", Role: "sender"},
		{DisplayName: "Bob", Role: "recipient"},
	}}}
	for _, tc := range []struct {
		reader string
		want   bool
	}{
		{"ada@acme.example", true},
		{"Bob", false},
		{"bob@acme.example", false},
		{"", false},
	} {
		if got := intake.MayRead(tc.reader, slackid.Directory{}); got != tc.want {
			t.Errorf("MayRead(%q) = %v, want %v", tc.reader, got, tc.want)
		}
	}
}

func TestAHuddleCaptureIsReadByTheAttendeesTheRosterNames(t *testing.T) {
	roster, err := slackid.New([]slackid.Row{{Address: "robin@acme.example", UserID: "U0ROBIN"}})
	if err != nil {
		t.Fatal(err)
	}
	huddle := domain.Intake{Association: domain.Association{Participants: []domain.Participant{
		{Handle: "U0ROBIN", Role: "attendee"},
		{Handle: "U0ALEX", Role: "attendee"},
	}}}
	if !huddle.MayRead("robin@acme.example", roster) {
		t.Error("a roster-mapped attendee was refused")
	}
	if huddle.MayRead("alex@acme.example", roster) {
		t.Error("an attendee no roster row names was granted")
	}
	if huddle.MayRead("robin@acme.example", slackid.Directory{}) {
		t.Error("a Slack id granted an address with no roster")
	}
	if got := huddle.Readers(roster); len(got) != 2 || got[0] != "robin@acme.example" || got[1] != "u0alex" {
		t.Errorf("Readers = %v", got)
	}
}
