package domain_test

import (
	"slices"
	"testing"

	"github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
)

func TestMayReadIsTheAttendeeListByHandle(t *testing.T) {
	meeting := domain.Meeting{Participants: []domain.Participant{
		{DisplayName: "Mara Fraser", Handle: "Mara@Acme.example", Role: "organizer"},
		{DisplayName: "Ada", Handle: "ada@acme.example", Role: "attendee"},
		{DisplayName: "Only A Name"},
	}}
	for _, tc := range []struct {
		reader string
		want   bool
	}{
		{"mara@acme.example", true},
		{" ada@acme.example ", true},
		{"bob@acme.example", false},
		// A display name is a label, never an identity: it grants nothing.
		{"Only A Name", false},
		{"Mara Fraser", false},
		{"", false},
	} {
		if got := meeting.MayRead(tc.reader, slackid.Directory{}); got != tc.want {
			t.Errorf("MayRead(%q) = %v, want %v", tc.reader, got, tc.want)
		}
	}
}

func TestAMeetingWithNoHandledAttendeeIsReadByNobody(t *testing.T) {
	meeting := domain.Meeting{Participants: []domain.Participant{{DisplayName: "Ada"}}}
	if meeting.MayRead("ada@acme.example", slackid.Directory{}) {
		t.Fatal("a roster of names alone granted a read")
	}
	if (domain.Meeting{}).MayRead("ada@acme.example", slackid.Directory{}) {
		t.Fatal("an empty roster granted a read")
	}
}

func TestARosterMappedSlackParticipantGrantsAndAnUnmappedOneDoesNot(t *testing.T) {
	roster, err := slackid.New([]slackid.Row{
		{Address: "robin@acme.example", UserID: "U0ROBIN"},
		{Address: "sam@acme.example", Handle: "sam"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// A huddle capture's participant_history ids, and a huddle transcript's
	// speakers as the projection reads them.
	meeting := domain.Meeting{Participants: []domain.Participant{
		{Handle: "U0ROBIN", Role: "attendee"},
		{DisplayName: "sam", Handle: "@sam", Role: "attendee"},
		{DisplayName: "alex", Handle: "@alex", Role: "attendee"},
		{Handle: "U0ALEX", Role: "attendee"},
		{DisplayName: "Mara Fraser", Role: "attendee"},
	}}
	for _, tc := range []struct {
		reader string
		want   bool
	}{
		{"robin@acme.example", true},
		{"Sam@Acme.example", true},
		// No row names alex, by id or handle, so alex reads nothing.
		{"alex@acme.example", false},
		// A display name never grants, mapped or not.
		{"Mara Fraser", false},
	} {
		if got := meeting.MayRead(tc.reader, roster); got != tc.want {
			t.Errorf("MayRead(%q) = %v, want %v", tc.reader, got, tc.want)
		}
	}
	if meeting.MayRead("robin@acme.example", slackid.Directory{}) {
		t.Error("a Slack id granted an address with no roster row naming it")
	}
	want := []string{"robin@acme.example", "sam@acme.example", "@alex", "u0alex"}
	if got := meeting.Readers(roster); !slices.Equal(got, want) {
		t.Errorf("Readers = %v, want %v", got, want)
	}
}
