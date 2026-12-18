package main

import (
	"context"
	"strings"
	"testing"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// A Slack participant reads a meeting or a huddle's notes through serve only
// where config.toml's roster names their Slack id or handle, and as the row's
// email: an unmapped id, a name, or no roster at all reads nothing.
func TestServeGrantsASlackParticipantOnlyAsTheRosterNamesThem(t *testing.T) {
	slack, err := rosterSlack(config.Config{Roster: []config.Member{
		{Name: "Robin", Email: "robin@acme.example", SlackID: "U0ROBIN", Entitlements: []string{"speech"}},
		{Name: "Sam", Email: "sam@acme.example", SlackHandle: "sam"},
		{Name: "Operator", Email: "operator@acme.example"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	// A huddle transcript's attendees, as filing records them.
	transcript := []meetingdomain.Participant{
		{DisplayName: "sam", Handle: "@sam", Role: "attendee"},
		{DisplayName: "alex", Handle: "@alex", Role: "attendee"},
	}
	// A huddle capture's participant_history.
	notes := intakedomain.Intake{
		Source:      intakedomain.Source{Kind: intakedomain.SourceKindSlack},
		Association: intakedomain.Association{Participants: []intakedomain.Participant{{Handle: "U0ROBIN", Role: "attendee"}, {Handle: "U0ALEX", Role: "attendee"}}},
	}
	served, unrostered := teamCorpus{slack: slack}, teamCorpus{}
	for _, tc := range []struct {
		reader               string
		transcript, captured bool
	}{
		{"sam@acme.example", true, false},
		{"robin@acme.example", false, true},
		{"alex@acme.example", false, false},
		{"alex", false, false},
		{"operator@acme.example", false, false},
	} {
		ctx := corpusapp.WithReader(context.Background(), tc.reader)
		if got := served.mayReadMeeting(ctx, transcript); got != tc.transcript {
			t.Errorf("%s: the huddle transcript's meeting = %v, want %v", tc.reader, got, tc.transcript)
		}
		if got := served.mayReadConversation(ctx, notes); got != tc.captured {
			t.Errorf("%s: the huddle's notes = %v, want %v", tc.reader, got, tc.captured)
		}
		if unrostered.mayReadMeeting(ctx, transcript) || unrostered.mayReadConversation(ctx, notes) {
			t.Errorf("%s: read a Slack participant's record with no roster", tc.reader)
		}
	}
}

// A roster naming one Slack identity for two people grants neither: serve
// refuses to start, exit 2, rather than guess.
func TestARosterNamingASlackIdentityTwiceIsRefused(t *testing.T) {
	_, err := rosterSlack(config.Config{Roster: []config.Member{
		{Email: "robin@acme.example", SlackHandle: "robin"},
		{Email: "rob@acme.example", SlackHandle: "@robin"},
	}})
	if code := cli.ExitCode(t.Context(), err); code != cli.ExitInvalidInvocation || !strings.Contains(err.Error(), "[[roster]]") {
		t.Fatalf("rosterSlack = %v (exit %d), want exit 2 naming the roster", err, code)
	}
}
