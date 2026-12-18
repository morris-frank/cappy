package domain

import (
	"reflect"
	"testing"
)

// The shapes are the hosted corpus's (2026-11-24): a Teams attendee list of
// first-name addresses without display names against a transcript's full
// names, and a Jamie list whose display names the transcript repeats.
func TestSpeakerAttendeesMatchesANameToOneAttendeeByNameOrAddress(t *testing.T) {
	participants := []Participant{
		{Handle: "ada@acme.example"},
		{Handle: "chris@acme.example"},
		{Handle: "b.okafor@example.org"},
		{Handle: "dee.lund@example.org"},
		{Handle: "eve@example.org", DisplayName: "Évé  Marsh"},
		{DisplayName: "Guest Without Address"},
	}
	got := SpeakerAttendees(participants, []string{
		"Ada Fenwick", "Christopher Pole", "Bola Okafor", "Dee Lund", "eve marsh", "Dee Lund",
		"Guest Without Address", "Zed Nobody", "ada@acme.example", "",
	})
	want := map[string]SpeakerLink{
		"Ada Fenwick":      {Participant: 0, By: MatchedByAddress},
		"Christopher Pole": {Participant: 1, By: MatchedByAddress},
		"Bola Okafor":      {Participant: 2, By: MatchedByAddress},
		"Dee Lund":         {Participant: 3, By: MatchedByAddress},
		"eve marsh":        {Participant: 4, By: MatchedByName},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("links = %+v, want %+v", got, want)
	}
}

func TestSpeakerAttendeesLeavesAnAmbiguousNameUnmatched(t *testing.T) {
	participants := []Participant{{Handle: "ada@acme.example"}, {Handle: "ada.fenwick@example.org"}, {Handle: "ben@acme.example"}}
	// Ada Fenwick answers to two addresses; two Bens to one address.
	got := SpeakerAttendees(participants, []string{"Ada Fenwick", "Ben Ode", "Ben Strand"})
	if len(got) != 0 {
		t.Fatalf("links = %+v, want none", got)
	}
	// A name equal to a display name wins over an address that also answers.
	participants = []Participant{{Handle: "ada@acme.example"}, {Handle: "fenwick@example.org", DisplayName: "Ada Fenwick"}}
	if got := SpeakerAttendees(participants, []string{"Ada Fenwick"}); !reflect.DeepEqual(got, map[string]SpeakerLink{"Ada Fenwick": {Participant: 1, By: MatchedByName}}) {
		t.Fatalf("links = %+v", got)
	}
}
