package domain_test

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

// The fixtures are testdata/slack-huddle's, inline because a domain test reads
// no file: excerpts of two real Slack huddle downloads, a direct message and a
// channel, with every name and every word of the conversation replaced. The
// one in a direct message still carries the frontmatter a vault appended to it
// after download, because that is how it sat on disk.
var huddleFixtures = map[string]string{
	"huddle.dm.md": `Transcript


Transcript of huddle in Alex on 9 Sep from 1:02 PM to 1:06 PM Amsterdam, Berlin, Bern, Rome, Stockholm, Vienna.

This transcript is auto-generated, so some information may be inaccurate. It won’t be surfaced in search results.
@alex [0:12]: Hi there.

@sam [0:13]: Hello. Good to hear from you.

@alex [0:22]: I gave the reviewer access to the file.

@sam [0:32]: OK, but I think the shared file was the other one.

@sam [0:49]: Um, for

@alex [0:49]: So this one has the first use case in full.

@sam [1:06]: Uh, OK.

@alex [3:41]: Talk later.

---
type: note
title: 2026-09-25
tags: []
related: []
date: 2026-09-25
---

# huddle.example
`,
	"huddle.channel.md": `Transcript


Transcript of huddle in #team-channel on 22 Sep from 4:18 PM to 4:35 PM Amsterdam, Berlin, Bern, Rome, Stockholm, Vienna.

This transcript is auto-generated, so some information may be inaccurate. It won’t be surfaced in search results.
[1:03]: Mm

@robin [1:07]: Hello.

@sam [1:08]: Hello, hello. All right. On the first topic.

@robin [1:21]: Hm.

@sam [9:59]: That is the question for today.

@robin [10:02]: Yeah.

@sam [17:46]: See you later.

`,
}

func huddleFixture(t *testing.T, name string) []byte {
	t.Helper()
	return []byte(huddleFixtures[name])
}

func TestDetect_ASlackHuddleTranscriptIsReadFromItsHeaderAndTurns(t *testing.T) {
	want := domain.Detection{Origin: domain.OriginSlackHuddle, Kind: "transcript", MediaType: "text/plain"}
	for _, name := range []string{"huddle.dm.md", "huddle.channel.md"} {
		t.Run(name, func(t *testing.T) {
			body := huddleFixture(t, name)
			got := domain.Detect(bytes.NewReader(body), int64(len(body)))
			if got != want {
				t.Errorf("Detect() = %+v, want %+v", got, want)
			}
			if !slices.Contains(domain.DetectedKinds, got.Kind) {
				t.Errorf("Detect() kind %q is not in DetectedKinds %v", got.Kind, domain.DetectedKinds)
			}
		})
	}
}

// The header alone, or turns alone, are not a huddle transcript: either is a
// sentence anybody can type into a text file.
func TestDetect_AHuddleHeaderWithoutTurnsOrTurnsWithoutAHeaderIsNothing(t *testing.T) {
	for name, body := range map[string]string{
		"header only": "Transcript of huddle in #team on 9 Sep from 1:02 PM to 1:06 PM Amsterdam, Berlin, Bern, Rome, Stockholm, Vienna.\n\nnotes about it\n",
		"turns only":  "@alex [0:12]: Hi there.\n\n@sam [0:13]: Hello.\n",
	} {
		t.Run(name, func(t *testing.T) {
			got := domain.Detect(bytes.NewReader([]byte(body)), int64(len(body)))
			if got != (domain.Detection{Origin: domain.OriginUnknown}) {
				t.Errorf("Detect() = %+v, want unknown", got)
			}
		})
	}
}

func TestParseSlackHuddle_ReadsTheHeaderTheSpeakersAndEveryTurn(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	capturedAt := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)

	huddle, err := domain.ParseSlackHuddle(huddleFixture(t, "huddle.channel.md"), capturedAt)
	if err != nil {
		t.Fatal(err)
	}
	if huddle.Title != "Huddle in #team-channel" {
		t.Errorf("Title = %q", huddle.Title)
	}
	if want := time.Date(2026, 9, 22, 16, 18, 0, 0, berlin); !huddle.Start.Equal(want) {
		t.Errorf("Start = %v, want %v", huddle.Start, want)
	}
	if want := 17 * time.Minute; huddle.Length != want {
		t.Errorf("Length = %v, want %v", huddle.Length, want)
	}
	if want := []string{"robin", "sam"}; !slices.Equal(huddle.Speakers, want) {
		t.Errorf("Speakers = %v, want %v", huddle.Speakers, want)
	}
	want := []domain.HuddleTurn{
		{Speaker: "", At: 63 * time.Second, Text: "Mm"},
		{Speaker: "robin", At: 67 * time.Second, Text: "Hello."},
		{Speaker: "sam", At: 68 * time.Second, Text: "Hello, hello. All right. On the first topic."},
		{Speaker: "robin", At: 81 * time.Second, Text: "Hm."},
		{Speaker: "sam", At: 9*time.Minute + 59*time.Second, Text: "That is the question for today."},
		{Speaker: "robin", At: 10*time.Minute + 2*time.Second, Text: "Yeah."},
		{Speaker: "sam", At: 17*time.Minute + 46*time.Second, Text: "See you later."},
	}
	if !slices.Equal(huddle.Turns, want) {
		t.Errorf("Turns = %+v, want %+v", huddle.Turns, want)
	}
}

// Slack writes no year. The huddle is the latest such day that is not after
// the capture, so one captured in January is last year's September.
func TestParseSlackHuddle_TheYearIsTheLatestOneNotAfterTheCapture(t *testing.T) {
	body := huddleFixture(t, "huddle.dm.md")
	for _, test := range []struct {
		capturedAt time.Time
		year       int
	}{
		{time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC), 2026},
		{time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC), 2026},
		{time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), 2025},
	} {
		huddle, err := domain.ParseSlackHuddle(body, test.capturedAt)
		if err != nil {
			t.Fatal(err)
		}
		if huddle.Start.Year() != test.year || huddle.Start.Month() != time.September || huddle.Start.Day() != 9 {
			t.Errorf("captured %v: Start = %v, want 9 Sep %d", test.capturedAt, huddle.Start, test.year)
		}
	}
}

// What follows the turns in the direct-message fixture is a vault's
// frontmatter, not anybody's words, and no turn carries it.
func TestParseSlackHuddle_ALineThatIsNoTurnIsNotWords(t *testing.T) {
	huddle, err := domain.ParseSlackHuddle(huddleFixture(t, "huddle.dm.md"), time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	last := huddle.Turns[len(huddle.Turns)-1]
	if last != (domain.HuddleTurn{Speaker: "alex", At: 3*time.Minute + 41*time.Second, Text: "Talk later."}) {
		t.Errorf("last turn = %+v", last)
	}
	if want := []string{"alex", "sam"}; !slices.Equal(huddle.Speakers, want) {
		t.Errorf("Speakers = %v, want %v", huddle.Speakers, want)
	}
}

// A zone label cappy has not read off a real download is refused rather than
// guessed at: the wall clock means nothing without it.
func TestParseSlackHuddle_AnUnreadZoneLabelIsRefused(t *testing.T) {
	body := []byte("Transcript of huddle in #team on 9 Sep from 1:02 PM to 1:06 PM Pacific Time (US & Canada).\n\n@alex [0:12]: Hi.\n")
	if _, err := domain.ParseSlackHuddle(body, time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)); err == nil {
		t.Error("ParseSlackHuddle() = nil error for an unread zone label")
	}
}

// A huddle has no invitation, so who spoke is who attended, each by the
// @handle the transcript wrote: a Slack handle, never an address, which a
// roster row alone turns into one when the meeting is read.
func TestASlackHuddlesAttendeesAreItsSpeakersByHandle(t *testing.T) {
	huddle, err := domain.ParseSlackHuddle([]byte(huddleFixtures["huddle.channel.md"]), time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.Participant{
		{DisplayName: "robin", Handle: "@robin", Role: "attendee"},
		{DisplayName: "sam", Handle: "@sam", Role: "attendee"},
	}
	if got := huddle.Attendees(); !slices.Equal(got, want) {
		t.Errorf("Attendees() = %+v, want %+v", got, want)
	}
}
