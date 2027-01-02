package domain_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

func intake(id string) func(*domain.Capture) {
	return func(c *domain.Capture) { c.IntakeID = id }
}

func intakeIDs(captures []domain.Capture) []string {
	ids := make([]string, 0, len(captures))
	for _, capture := range captures {
		ids = append(ids, capture.IntakeID)
	}
	return ids
}

// A pass that fetched the drive copy alone still assembles the meeting its
// bytes belong to: the Teams recording shares them, and the transcript shares
// the Teams recording's keys.
func TestReachFollowsTheChainFromAPassIntoCustody(t *testing.T) {
	transcript := capture("aa", intake("transcript"), func(c *domain.Capture) { c.PairKey = "pair-1" })
	teamsRecording := capture("bb", recording, intake("teams-recording"), func(c *domain.Capture) { c.PairKey = "pair-1" })
	driveRecording := capture("bb", recording, intake("drive-recording"), func(c *domain.Capture) { c.SourceKind = "onedrive" })
	unrelated := capture("cc", intake("unrelated"), at(time.Date(2026, 8, 5, 9, 30, 0, 0, time.UTC), domain.DatePrecisionDateTime),
		func(c *domain.Capture) { c.PairKey = "pair-2" })

	held := []domain.Capture{transcript, unrelated, teamsRecording, driveRecording}
	got := intakeIDs(domain.Reach(held, []domain.Capture{driveRecording}, nil, berlin))

	want := []string{"drive-recording", "teams-recording", "transcript"}
	if len(got) != len(want) {
		t.Fatalf("Reach() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Reach() = %v, want %v", got, want)
		}
	}
}

// The pass's own copy of a capture is the one kept: it has already been read
// for its words, and custody's copy has not.
func TestReachTakesACaptureOnceAndKeepsThePassesCopy(t *testing.T) {
	words := []domain.Utterance{{Speaker: "Ben", Text: "You hear me?"}}
	fetched := capture("aa", intake("transcript"), func(c *domain.Capture) { c.Utterances = words })

	got := domain.Reach([]domain.Capture{capture("aa", intake("transcript"))}, []domain.Capture{fetched}, nil, berlin)

	if len(got) != 1 || len(got[0].Utterances) != 1 {
		t.Fatalf("Reach() = %+v, want the pass's transcript once, with its words", got)
	}
}

// Reach closes on group's keys and no looser ones, so it never widens a pass
// with a capture group would not join to it: not across dates, and not on a
// dateless capture.
func TestReachTakesNothingGroupWouldNotJoin(t *testing.T) {
	pass := []domain.Capture{capture("aa", intake("pass"), func(c *domain.Capture) { c.PairKey = "reused" })}
	held := []domain.Capture{
		capture("bb", intake("next-week"), at(time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC), domain.DatePrecisionDateTime),
			func(c *domain.Capture) { c.PairKey = "reused" }),
		capture("aa", intake("dateless"), at(time.Time{}, domain.DatePrecisionDate)),
		// A recording: any transcript of the pass's date is reached for its words.
		capture("dd", recording, intake("series"), func(c *domain.Capture) { c.SeriesKey = "standup" }),
	}

	if got := domain.Reach(held, pass, nil, berlin); len(got) != 1 {
		t.Errorf("Reach() = %v, want the pass alone", intakeIDs(got))
	}
}

// A link joins two captures as surely as a shared key, so a pass holding one
// end reaches the other.
func TestReachFollowsALinkInForce(t *testing.T) {
	pass := []domain.Capture{hashed("aa", intake("pass"))}
	held := []domain.Capture{hashed("bb", intake("linked"))}
	link := override(domain.OverrideLink, anchors(anchor("aa"), anchor("bb")))

	if got := domain.Reach(held, pass, []domain.Override{link}, berlin); len(got) != 2 {
		t.Errorf("Reach() = %v, want the linked capture too", intakeIDs(got))
	}
}
