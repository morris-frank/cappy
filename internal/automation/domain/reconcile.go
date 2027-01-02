package domain

import (
	"encoding/base64"
	"net/url"
	"sort"
	"strings"
	"time"
)

// ExpectedMeeting is one occurrence the auto-record gate admitted for a
// registered user, so one that should come back with a transcript.
type ExpectedMeeting struct {
	UPN        string
	Subject    string
	JoinURL    string
	Organizer  string
	Start, End time.Time
}

// HeldMeeting is one assembled meeting in the corpus, reduced to what
// reconciliation matches on. Thread is the Teams chat thread from its join URL
// or series key, empty for a capture that carries neither (Jamie, a file).
type HeldMeeting struct {
	Label       string
	JoinURL     string
	Thread      string
	Date        string
	Approximate bool
	Organizer   string
	Attendees   []string
	Transcribed bool
}

// GapReason is why an expected meeting has no transcript.
type GapReason string

const (
	// GapNothingHeld: the corpus holds nothing that matches the meeting.
	GapNothingHeld GapReason = "nothing-held"
	// GapNoTranscript: the corpus holds the meeting, a recording or an empty
	// shell, but no words, and its grace has passed.
	GapNoTranscript GapReason = "no-transcript"
)

// Gap is one expected meeting past its grace with no transcript.
type Gap struct {
	UPN     string
	Subject string
	Date    string
	Start   time.Time
	Reason  GapReason
	// Held names what was found for GapNoTranscript.
	Held []string
}

// Duplicate is an untranscribed meeting beside a transcribed one of the same
// occurrence: a merge assembly missed, not a missing transcript.
type Duplicate struct {
	Date, Shell, Of string
}

// Reconciliation is what one check of expected against held came to.
type Reconciliation struct {
	// Checked counts the meetings past their end and grace; Pending the ones
	// not yet, which are neither gaps nor matches.
	Checked, Pending int
	Gaps             []Gap
	Duplicates       []Duplicate
}

// Reconcile matches every expected meeting whose end plus grace has passed
// against the held meetings of its day.
//
// A held meeting matches on the join URL or the chat thread and the date in
// zone; one dated only approximately (a publication time standing in for the
// start) may sit a day either side, where nothing matches on the exact day.
// A held meeting carrying no thread matches on the date and the organizer,
// as organizer or attendee. Never on a title: a recurring title names every
// occurrence and other people's meetings alike.
func Reconcile(expected []ExpectedMeeting, held []HeldMeeting, now time.Time, grace time.Duration, zone *time.Location) Reconciliation {
	if zone == nil {
		zone = time.UTC
	}
	var out Reconciliation
	for _, meeting := range expected {
		if now.Before(meeting.End.Add(grace)) {
			out.Pending++
			continue
		}
		out.Checked++
		date := meeting.Start.In(zone).Format(time.DateOnly)
		matched := matches(meeting, held, date, false)
		if len(matched) == 0 {
			matched = matches(meeting, held, date, true)
		}

		var transcribed, shells []string
		for _, h := range matched {
			if h.Transcribed {
				transcribed = append(transcribed, h.Label)
			} else {
				shells = append(shells, h.Label)
			}
		}
		switch {
		case len(transcribed) > 0:
			for _, shell := range shells {
				out.Duplicates = append(out.Duplicates, Duplicate{Date: date, Shell: shell, Of: transcribed[0]})
			}
		default:
			gap := Gap{UPN: meeting.UPN, Subject: meeting.Subject, Date: date, Start: meeting.Start, Reason: GapNothingHeld}
			if len(shells) > 0 {
				gap.Reason, gap.Held = GapNoTranscript, shells
			}
			out.Gaps = append(out.Gaps, gap)
		}
	}
	sort.SliceStable(out.Gaps, func(i, j int) bool { return out.Gaps[i].Start.Before(out.Gaps[j].Start) })
	return out
}

// matches is every held meeting of meeting's date, or with nearby a day
// either side for one dated approximately.
func matches(meeting ExpectedMeeting, held []HeldMeeting, date string, nearby bool) []HeldMeeting {
	thread := ThreadID(meeting.JoinURL)
	organizer := strings.ToLower(strings.TrimSpace(meeting.Organizer))
	var out []HeldMeeting
	for _, h := range held {
		if nearby && (!h.Approximate || !adjacent(h.Date, date)) || !nearby && h.Date != date {
			continue
		}
		switch {
		case h.JoinURL != "" && h.JoinURL == meeting.JoinURL, thread != "" && h.Thread == thread:
			out = append(out, h)
		case h.Thread == "" && h.JoinURL == "" && organizer != "" && involves(h, organizer):
			out = append(out, h)
		}
	}
	return out
}

func involves(h HeldMeeting, address string) bool {
	if strings.EqualFold(h.Organizer, address) {
		return true
	}
	for _, attendee := range h.Attendees {
		if strings.EqualFold(strings.TrimSpace(attendee), address) {
			return true
		}
	}
	return false
}

func adjacent(a, b string) bool {
	x, errX := time.Parse(time.DateOnly, a)
	y, errY := time.Parse(time.DateOnly, b)
	if errX != nil || errY != nil {
		return false
	}
	d := x.Sub(y)
	return d == 24*time.Hour || d == -24*time.Hour
}

// ThreadID is the Teams chat thread a meetup-join URL names, the segment
// after `meetup-join/` unescaped, or "" for a join URL that carries none.
func ThreadID(joinURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(joinURL))
	if err != nil {
		return ""
	}
	_, rest, found := strings.Cut(parsed.EscapedPath(), "/meetup-join/")
	if !found {
		return ""
	}
	segment, _, _ := strings.Cut(rest, "/")
	thread, err := url.PathUnescape(segment)
	if err != nil {
		return ""
	}
	return thread
}

// ThreadFromSeriesKey is the chat thread in a Teams meetingId, base64 of
// "1*<organizer>*0**<thread>", or "" for anything else.
func ThreadFromSeriesKey(seriesKey string) string {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(seriesKey))
	if err != nil {
		return ""
	}
	_, thread, found := strings.Cut(string(raw), "*0**")
	if !found || !strings.HasPrefix(string(raw), "1*") {
		return ""
	}
	return thread
}
