package domain

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A Slack huddle transcript, as Slack offers it for download from a huddle's
// canvas, opens with one header line and is then one turn per line:
//
//	Transcript of huddle in #eng-team on 22 Sep from 4:18 PM to 4:35 PM Amsterdam, Berlin, Bern, Rome, Stockholm, Vienna.
//	@name [1:07]: Hello.
//
// Both halves are what Detect matches, and both were read off the two real
// downloads under testdata/slack-huddle — neither alone, because the header
// is a sentence anybody can type and a turn is a chat log's shape.
var (
	huddleHeader = regexp.MustCompile(`(?m)^Transcript of huddle in (.+) on (\d{1,2}) ([A-Z][a-z]{2}) from (\d{1,2}:\d{2} [AP]M) to (\d{1,2}:\d{2} [AP]M) (.+)\.\r?$`)
	// The speaker is optional because a real download carries a turn with none.
	huddleTurn = regexp.MustCompile(`(?m)^(?:@([^\[\r\n]+?) )?\[(\d+(?::\d{2}){1,2})\]: ?(.*?)\r?$`)
)

// huddleZones names the zone behind each label Slack writes after the times.
// Only the label on a real download is here: a guessed mapping would file a
// huddle on the wrong day without anything saying so, where an absent one is
// ParseSlackHuddle's refusal.
var huddleZones = map[string]string{
	"Amsterdam, Berlin, Bern, Rome, Stockholm, Vienna": "Europe/Berlin",
}

const huddleMediaType = "text/plain"

func isSlackHuddle(head []byte) bool {
	return huddleHeader.Match(head) && huddleTurn.Match(head)
}

// SlackHuddle is what a huddle transcript says about itself.
type SlackHuddle struct {
	// Title is "Huddle in <channel>", the channel as the header names it — a
	// direct message's is the other person's name.
	Title string
	// Start is the header's start, and Length its end minus its start, at the
	// minute the header is written to.
	Start  time.Time
	Length time.Duration
	// Speakers is every handle a turn carries, in the order each first speaks.
	// It is who the transcript says spoke, and never who was invited.
	Speakers []string
	Turns    []HuddleTurn
}

// Attendees is Speakers as the huddle's participants, each by the @handle
// the transcript wrote. A huddle is joined, never invited, so who spoke is the
// only roster its transcript holds; somebody who listened silently is on none.
// The handle is Slack's and never an address: it grants a read only where a
// config.toml roster row names it, when the meeting is read (meeting/domain's
// MayRead), and the display name is the label every turn carries.
func (h SlackHuddle) Attendees() []Participant {
	attendees := make([]Participant, 0, len(h.Speakers))
	for _, speaker := range h.Speakers {
		attendees = append(attendees, Participant{DisplayName: speaker, Handle: "@" + speaker, Role: "attendee"})
	}
	return attendees
}

// HuddleTurn is one line of the transcript. At is the offset Slack wrote from
// the huddle's start; Slack writes no end.
type HuddleTurn struct {
	Speaker string
	At      time.Duration
	Text    string
}

// ParseSlackHuddle reads a huddle transcript. capturedAt resolves the year,
// which Slack does not write: the huddle is the latest such day that is not
// after the capture, which is right for any transcript downloaded within a
// year of the huddle and says so here because nothing in the bytes can.
//
// A line that is neither the header nor a turn is not words — the real
// download this was read off carries a vault's frontmatter appended after its
// last turn — and is skipped rather than joined to the turn before it.
func ParseSlackHuddle(body []byte, capturedAt time.Time) (SlackHuddle, error) {
	header := huddleHeader.FindSubmatch(body)
	if header == nil {
		return SlackHuddle{}, errors.New("slack huddle: no header line")
	}
	label := string(header[6])
	zoneName, ok := huddleZones[label]
	if !ok {
		return SlackHuddle{}, fmt.Errorf("slack huddle: the zone %q is not one cappy has read off a real download", label)
	}
	zone, err := time.LoadLocation(zoneName)
	if err != nil {
		return SlackHuddle{}, fmt.Errorf("slack huddle: load %s: %w", zoneName, err)
	}

	var start time.Time
	for year := capturedAt.In(zone).Year(); ; year-- {
		start, err = time.ParseInLocation("2 Jan 2006 3:04 PM", fmt.Sprintf("%s %s %d %s", header[2], header[3], year, header[4]), zone)
		if err != nil {
			return SlackHuddle{}, fmt.Errorf("slack huddle: read the start: %w", err)
		}
		if !start.After(capturedAt) {
			break
		}
	}
	end, err := time.ParseInLocation("2 Jan 2006 3:04 PM", fmt.Sprintf("%s %s %d %s", header[2], header[3], start.Year(), header[5]), zone)
	if err != nil {
		return SlackHuddle{}, fmt.Errorf("slack huddle: read the end: %w", err)
	}
	if end.Before(start) {
		end = end.AddDate(0, 0, 1)
	}

	huddle := SlackHuddle{
		Title:  "Huddle in " + string(header[1]),
		Start:  start,
		Length: end.Sub(start),
	}
	spoke := map[string]bool{}
	for _, turn := range huddleTurn.FindAllSubmatch(body, -1) {
		speaker := string(turn[1])
		huddle.Turns = append(huddle.Turns, HuddleTurn{Speaker: speaker, At: huddleOffset(string(turn[2])), Text: string(turn[3])})
		if speaker != "" && !spoke[speaker] {
			spoke[speaker] = true
			huddle.Speakers = append(huddle.Speakers, speaker)
		}
	}
	if len(huddle.Turns) == 0 {
		return SlackHuddle{}, errors.New("slack huddle: no turns")
	}
	return huddle, nil
}

// huddleOffset reads m:ss or h:mm:ss; the pattern has already checked the
// digits.
func huddleOffset(clock string) time.Duration {
	var offset time.Duration
	for _, field := range strings.Split(clock, ":") {
		n, _ := strconv.Atoi(field)
		offset = offset*60 + time.Duration(n)
	}
	return offset * time.Second
}
