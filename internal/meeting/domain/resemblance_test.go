package domain_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// friday is 13 November 2026 at 15:00 in Berlin, the week the hosted corpus
// showed every Acme++ twice.
var friday = time.Date(2026, 11, 13, 14, 0, 0, 0, time.UTC)

// recorded is a capture of source kind at minutes past friday, titled title
// and attended by the addresses given.
func recorded(hash, kind string, minutes int, title string, attendees ...string) domain.Capture {
	return capture(hash, intake(kind+"-"+hash), at(friday.Add(time.Duration(minutes)*time.Minute), domain.DatePrecisionDateTime), func(c *domain.Capture) {
		c.SourceKind, c.Title = kind, title
		for _, address := range attendees {
			c.Participants = append(c.Participants, domain.Participant{Handle: address})
		}
	})
}

func teamsCall(hash string, minutes int, title, call string, attendees ...string) domain.Capture {
	c := recorded(hash, "teams", minutes, title, attendees...)
	c.OccurrenceKey = call
	return c
}

func partIDs(m domain.Meeting) []string {
	ids := make([]string, 0, len(m.Parts))
	for _, part := range m.Parts {
		ids = append(ids, part.IntakeID)
	}
	slices.Sort(ids)
	return ids
}

// The Teams call, its recording, and Jamie's transcripts from two of its
// attendees are one meeting, Teams' transcript canonical; and a pass that
// fetched one Jamie transcript reaches every other capture of the call.
func TestResemblanceJoinsJamieRecordersToTheTeamsCall(t *testing.T) {
	transcript := teamsCall("aa", 0, "Acme++", "call-1")
	video := teamsCall("ab", 0, "Acme++", "call-1")
	recording(&video)
	milo := recorded("b0", "jamie", 0, "Acme++ ")
	mara := recorded("b1", "jamie", 2, "acme++")
	held := []domain.Capture{transcript, video, milo, mara}

	if reached := domain.Reach(held, []domain.Capture{mara}, nil, berlin); len(reached) != 4 {
		t.Fatalf("Reach() = %v, want the whole call", intakeIDs(reached))
	}
	meetings := domain.Assemble(held, nil, berlin)
	if len(meetings) != 1 || len(meetings[0].Parts) != 4 {
		t.Fatalf("got %d meetings, want one of four parts", len(meetings))
	}
	if first := meetings[0].Parts[0]; !first.Canonical || first.IntakeID != transcript.IntakeID {
		t.Errorf("canonical part %+v, want Teams' transcript", first)
	}
}

// A title the recorder's calendar changed still joins where most attendees'
// addresses are shared: Teams' Weekly Leadership and Jamie's Company
// Leadership Update of 10 November.
func TestResemblanceJoinsOnSharedAttendeesWhereTitlesDiffer(t *testing.T) {
	people := []string{"a@x", "b@x", "c@x", "d@x"}
	meetings := domain.Assemble([]domain.Capture{
		teamsCall("aa", 0, "[INT] Weekly Leadership", "call-1", people...),
		recorded("bb", "jamie", 6, "[TBC] [INT] Company Leadership Update", append(people, "e@x")...),
	}, nil, berlin)
	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want one", len(meetings))
	}
}

// What resemblance leaves apart: a call outside the window, one sharing a
// single attendee and no title, two Jamie captures with nothing else, and
// a source that is not a recorder.
func TestResemblanceLeavesApart(t *testing.T) {
	for name, pair := range map[string][2]domain.Capture{
		"a back-to-back call": {
			teamsCall("aa", 0, "LGroup follow-up", "call-1", "a@x", "b@x"),
			recorded("bb", "jamie", 30, "LGroup follow-up", "a@x", "b@x"),
		},
		"one shared attendee": {
			teamsCall("aa", 0, "Eng Weekly Stand-Up", "call-1", "a@x", "b@x", "c@x"),
			recorded("bb", "jamie", 1, "Software Fee Structure Planning", "a@x", "d@x"),
		},
		"one Jamie recorder restarting": {
			by("a@x", recorded("aa", "jamie", 0, "Zoe / Milo", "a@x", "b@x")),
			by("a@x", recorded("bb", "jamie", 5, "Zoe / Milo", "a@x", "b@x")),
		},
		"Jamie captures naming no recorder": {
			recorded("aa", "jamie", 0, "Proven Ground Kickoff", "a@x", "b@x"),
			recorded("bb", "jamie", 5, "Proven Ground Kickoff", "a@x", "b@x"),
		},
		"a filing": {
			teamsCall("aa", 0, "Acme++", "call-1"),
			recorded("bb", "local-file", 0, "Acme++"),
		},
		"another day": {
			teamsCall("aa", 0, "Late", "call-1"),
			recorded("bb", "jamie", -15*60+5, "Late"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			held := pair[:]
			if meetings := domain.Assemble(held, nil, berlin); len(meetings) != 2 {
				t.Fatalf("got %d meetings, want 2", len(meetings))
			}
			// A recording, or every transcript of its date is reached for its words.
			probe := held[0]
			recording(&probe)
			if reached := domain.Reach([]domain.Capture{probe}, held[1:], nil, berlin); len(reached) != 1 {
				t.Errorf("Reach() = %v, want nothing reached", intakeIDs(reached))
			}
		})
	}
}

// by makes address the capture's recorder, as Jamie names its user.
func by(address string, c domain.Capture) domain.Capture {
	for i := range c.Participants {
		if c.Participants[i].Handle == address {
			c.Participants[i].Role = "recorder"
			return c
		}
	}
	c.Participants = append(c.Participants, domain.Participant{Handle: address, Role: "recorder"})
	return c
}

// Two people's Jamie recordings of one call with no Teams capture are one
// meeting: Proven Ground's kickoff of 11 November.
func TestResemblanceJoinsTwoJamieRecorders(t *testing.T) {
	held := []domain.Capture{
		by("milo@x", recorded("aa", "jamie", 0, "Proven Ground Kickoff", "milo@x", "mara@x")),
		by("mara@x", recorded("bb", "jamie", 5, "Proven Ground Kickoff", "milo@x", "mara@x")),
	}
	if reached := domain.Reach(held[:1], held[1:], nil, berlin); len(reached) != 2 {
		t.Fatalf("Reach() = %v, want the other recording", intakeIDs(reached))
	}
	if meetings := domain.Assemble(held, nil, berlin); len(meetings) != 1 {
		t.Fatalf("got %d meetings, want one", len(meetings))
	}
}

// Two Teams calls are never chained through a Jamie capture resembling both,
// whatever order they arrive in.
func TestResemblanceNeverJoinsTwoTeamsCalls(t *testing.T) {
	captures := []domain.Capture{
		teamsCall("aa", 0, "Sync", "call-1"),
		recorded("bb", "jamie", 4, "Sync"),
		teamsCall("cc", 8, "Sync", "call-2"),
	}
	want := [][]string{{"jamie-bb", "teams-aa"}, {"teams-cc"}}
	for _, order := range [][]domain.Capture{captures, {captures[2], captures[1], captures[0]}} {
		meetings := domain.Assemble(order, nil, berlin)
		if len(meetings) != 2 || !slices.Equal(partIDs(meetings[0]), want[0]) || !slices.Equal(partIDs(meetings[1]), want[1]) {
			t.Fatalf("meetings %v, want %v", [][]string{partIDs(meetings[0]), partIDs(meetings[len(meetings)-1])}, want)
		}
	}
}

// A separate denies a resemblance like any asserted key, and shapes both.
func TestASeparateDeniesAResemblance(t *testing.T) {
	captures := []domain.Capture{teamsCall("aa", 0, "Sync", "call-1"), recorded("bb", "jamie", 1, "Sync")}
	separate := override(domain.OverrideSeparate, anchors("sha256:aa", "sha256:bb"))
	meetings := domain.Assemble(captures, []domain.Override{separate}, berlin)
	if len(meetings) != 2 {
		t.Fatalf("got %d meetings, want the separate to hold", len(meetings))
	}
	if got := applied(meetings[0]); len(got) != 1 || got[0] != "separate:"+separate.Hash {
		t.Errorf("overrides %v, want the separate that shaped it", got)
	}
}

// Two stored documents the rule now groups as one are re-assembled whole; a
// meeting already one row is not.
func TestRegroupedTakesTheCapturesOfRowsTheRulesNowJoin(t *testing.T) {
	teams := teamsCall("aa", 0, "Sync", "call-1")
	jamie := recorded("bb", "jamie", 1, "Sync")
	alone := recorded("cc", "jamie", 120, "Alone")
	row := func(captures ...domain.Capture) domain.IndexRow {
		return domain.IndexRow{Meeting: domain.Assemble(captures, nil, berlin)[0]}
	}
	held := []domain.Capture{teams, jamie, alone}

	got := domain.Regrouped(held, nil, []domain.IndexRow{row(teams), row(jamie), row(alone)}, nil, berlin)
	if ids := intakeIDs(got); !slices.Equal(ids, []string{"teams-aa", "jamie-bb"}) {
		t.Fatalf("Regrouped() = %v, want the two rows' captures", ids)
	}
	if got := domain.Regrouped(held, nil, []domain.IndexRow{row(teams, jamie), row(alone)}, nil, berlin); len(got) != 0 {
		t.Fatalf("Regrouped() = %v, want nothing once one row holds the call", intakeIDs(got))
	}
}

// A Granular filing joins the recorded call it started nearest, on time
// alone; one started late joins the call whose words span its start; and of
// two back-to-back calls it joins the one it started with, not the one
// still running.
func TestLiveFilingJoinsItsRecordedCallOnTime(t *testing.T) {
	live := func(hash string, minutes int) domain.Capture {
		c := recorded(hash, "local-file", minutes, "")
		c.Live = true
		return c
	}
	spoken := func(c domain.Capture, minutes int) domain.Capture {
		c.Utterances = []domain.Utterance{{Speaker: "A", Text: "x", Timed: true, End: time.Duration(minutes) * time.Minute}}
		return c
	}
	before := spoken(recorded("a0", "jamie", -30, "Before"), 32)
	call := spoken(recorded("b0", "jamie", 0, "Granular into Jamie and Teams"), 45)
	held := []domain.Capture{before, call, live("c0", 1), live("c1", 25), live("c2", 120)}

	meetings := domain.Assemble(held, nil, berlin)
	got := map[string][]string{}
	for _, m := range meetings {
		got[m.Title] = partIDs(m)
	}
	if want := []string{"jamie-b0", "local-file-c0", "local-file-c1"}; !slices.Equal(got["Granular into Jamie and Teams"], want) {
		t.Errorf("the call holds %v, want %v", got["Granular into Jamie and Teams"], want)
	}
	if want := []string{"jamie-a0"}; !slices.Equal(got["Before"], want) {
		t.Errorf("the call before holds %v, want %v", got["Before"], want)
	}
	if len(meetings) != 3 {
		t.Errorf("got %d meetings, want the two calls and the unmatched filing", len(meetings))
	}
}

// talk is a made-up conversation of n words drawn from seed, every
// fifteenth word misheard where misheard is set, as a second recorder's
// speech-to-text would.
func talk(seed uint32, n int, misheard bool) func(*domain.Capture) {
	vocabulary := strings.Fields("soil sample plot yield trial nitrogen root fungus crop field site season model batch lab report week data result check plan")
	return func(c *domain.Capture) {
		words := make([]string, n)
		for i := range words {
			seed = seed*1664525 + 1013904223
			words[i] = vocabulary[seed>>24%uint32(len(vocabulary))]
			if misheard && i%15 == 7 {
				words[i] = "uh"
			}
		}
		c.Utterances = nil
		for i := 0; i < n; i += 20 {
			c.Utterances = append(c.Utterances, domain.Utterance{Speaker: "Speaker 0", Text: strings.Join(words[i:min(i+20, n)], " ")})
		}
	}
}

// Two captures whose transcripts hold the same words are one call, whatever
// their titles, attendees, sources or start: a Jamie transcript and a filed
// copy of the call's captions that started forty minutes apart.
func TestSameWordsJoinTwoCapturesOfOneCall(t *testing.T) {
	jamie := recorded("aa", "jamie", 0, "Daily Brief")
	talk(1, 600, false)(&jamie)
	filed := recorded("bb", "local-file", 40, "f00d.vtt")
	talk(1, 600, true)(&filed)
	held := []domain.Capture{jamie, filed}

	if reached := domain.Reach(held[:1], held[1:], nil, berlin); len(reached) != 2 {
		t.Fatalf("Reach() = %v, want the other transcript of the day", intakeIDs(reached))
	}
	if meetings := domain.Assemble(held, nil, berlin); len(meetings) != 1 {
		t.Fatalf("got %d meetings, want one", len(meetings))
	}
	separate := override(domain.OverrideSeparate, anchors("sha256:aa", "sha256:bb"))
	if meetings := domain.Assemble(held, []domain.Override{separate}, berlin); len(meetings) != 2 {
		t.Fatalf("got %d meetings, want the separate to hold", len(meetings))
	}
}

// What the same words leave apart: a recurring meeting whose agenda was
// read out in both, and one call's words on another day.
func TestSameWordsLeaveApart(t *testing.T) {
	agenda := func(c *domain.Capture) {
		c.Utterances = append(c.Utterances, domain.Utterance{Speaker: "Ada", Text: strings.Repeat("first the lab report then the trial plan then the site check ", 3)})
	}
	morning := recorded("aa", "jamie", 0, "Weekly")
	talk(1, 600, false)(&morning)
	agenda(&morning)
	evening := recorded("bb", "jamie", 240, "Weekly")
	talk(2, 600, false)(&evening)
	agenda(&evening)
	nextDay := recorded("cc", "local-file", 24*60, "f00d.vtt")
	talk(1, 600, true)(&nextDay)

	// A Jamie recorder left running from the meeting before into the call:
	// half its words are the call's, half another conversation.
	straddling := recorded("dd", "jamie", -30, "Before")
	talk(3, 600, false)(&straddling)
	call := recorded("ee", "teams", 0, "Call")
	talk(1, 600, false)(&call)
	straddling.Utterances = append(straddling.Utterances, call.Utterances...)
	talk(4, 600, false)(&call)
	call.Utterances = append(straddling.Utterances[30:], call.Utterances...)

	for name, pair := range map[string][]domain.Capture{
		"a shared agenda": {morning, evening}, "another day": {morning, nextDay}, "a recorder straddling two meetings": {straddling, call},
	} {
		if meetings := domain.Assemble(pair, nil, berlin); len(meetings) != 2 {
			t.Errorf("%s: got %d meetings, want 2", name, len(meetings))
		}
	}
}
