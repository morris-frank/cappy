package domain_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

const series = "MSo4ZjNjKjAqKjE5Om1lZXRpbmdfdGhyZWFkQHRocmVhZC52Mg=="

// granular is a transcript Granular filed through serve's page with the
// call's series stamped: a local file, dateless but for its filer's date
// override.
func granular(hash string, opts ...func(*domain.Capture)) domain.Capture {
	c := domain.Capture{
		IntakeID:    "granular-" + hash,
		SourceKind:  "local-file",
		Kind:        domain.KindTranscript,
		ContentHash: "sha256:" + hash,
		MediaType:   "text/plain",
		SeriesKey:   series,
	}
	for _, opt := range opts {
		opt(&c)
	}
	return c
}

// filedOn is the date override serve's page records for a filing.
func filedOn(hash, date string) domain.Override {
	return domain.Override{Hash: "sha256:override-" + hash, Kind: domain.OverrideDate, Anchors: []string{"sha256:" + hash}, Date: date}
}

// teamsOf is a Teams transcript of the series' occurrence call, published on
// the day of instant.
func teamsOf(hash, call string, instant time.Time) domain.Capture {
	return capture(hash, intake("teams-"+hash), at(instant, domain.DatePrecisionDate), func(c *domain.Capture) {
		c.SeriesKey, c.OccurrenceKey, c.PairKey = series, call, "pair-"+call
	})
}

// Granular files a live call the day it happens, and Teams publishes its own
// transcript a day later; or Teams' arrives first, and the filing after it.
// Either way a pass reaches the other side through custody, and the two are one
// meeting, Teams' transcript its canonical part and Granular's a secondary one.
func TestASeriesKeyJoinsAFiledTranscriptWithTheTeamsCaptureInEitherOrder(t *testing.T) {
	day := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	live := granular("aa")
	teams := teamsOf("ff", "call-1", day)
	overrides := []domain.Override{filedOn("aa", "2026-10-27")}

	for _, order := range []struct {
		name       string
		held, pass []domain.Capture
	}{
		{"Granular first, Teams a day later", []domain.Capture{live}, []domain.Capture{teams}},
		{"Teams first, Granular after", []domain.Capture{teams}, []domain.Capture{live}},
	} {
		t.Run(order.name, func(t *testing.T) {
			reached := domain.Reach(order.held, order.pass, overrides, berlin)
			if len(reached) != 2 {
				t.Fatalf("Reach() = %v, want the other side reached", intakeIDs(reached))
			}
			meetings := domain.Assemble(reached, overrides, berlin)
			if len(meetings) != 1 {
				t.Fatalf("got %d meetings, want one: a filed call and its Teams capture share a dated series", len(meetings))
			}
			m := meetings[0]
			if len(m.Parts) != 2 || !m.Parts[0].Canonical || m.Parts[0].IntakeID != teams.IntakeID || m.Parts[1].Canonical {
				t.Fatalf("Parts = %+v, want Teams' transcript canonical and Granular's secondary", m.Parts)
			}
			if m.Date != "2026-10-27" {
				t.Errorf("Date = %q, want Teams' 2026-10-27", m.Date)
			}
		})
	}
}

// Teams' transcript is canonical over Granular's whichever bytes sort first.
func TestATeamsTranscriptIsCanonicalOverAGranularOne(t *testing.T) {
	day := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	meetings := domain.Assemble([]domain.Capture{granular("00"), teamsOf("ff", "call-1", day)},
		[]domain.Override{filedOn("00", "2026-10-27")}, berlin)
	if len(meetings) != 1 || meetings[0].Parts[0].IntakeID != "teams-ff" {
		t.Fatalf("meetings = %+v, want one, Teams' transcript first", meetings)
	}
}

// The series key is qualified by date as every key is: a filing on another day
// is another occurrence.
func TestASeriesKeyNeverJoinsAcrossDates(t *testing.T) {
	overrides := []domain.Override{filedOn("aa", "2026-10-20")}
	captures := []domain.Capture{granular("aa"), teamsOf("ff", "call-1", time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC))}
	if got := domain.Reach(nil, captures[:1], overrides, berlin); len(got) != 1 {
		t.Errorf("Reach() = %v, want nothing reached across dates", intakeIDs(got))
	}
	if meetings := domain.Assemble(captures, overrides, berlin); len(meetings) != 2 {
		t.Fatalf("got %d meetings, want 2: dates never merge", len(meetings))
	}
}

// Two Teams captures of one series are two occurrences, on one date too, and a
// filing sharing their series key joins neither rather than chaining them.
func TestASeriesKeyNeverJoinsTwoTeamsCaptures(t *testing.T) {
	morning := teamsOf("ee", "call-1", time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC))
	afternoon := teamsOf("ff", "call-2", time.Date(2026, 10, 27, 15, 0, 0, 0, time.UTC))

	if meetings := domain.Assemble([]domain.Capture{morning, afternoon}, nil, berlin); len(meetings) != 2 {
		t.Fatalf("got %d meetings, want 2: one series is two calls", len(meetings))
	}
	overrides := []domain.Override{filedOn("aa", "2026-10-27")}
	if meetings := domain.Assemble([]domain.Capture{morning, afternoon, granular("aa")}, overrides, berlin); len(meetings) != 3 {
		t.Fatalf("got %d meetings, want 3: an ambiguous series joins nothing", len(meetings))
	}
}

// A call whose recording was stopped and started again is two Teams sessions of
// one series on one day, the first often a recording alone: it joins the one
// session holding a transcript, and a pass bringing either reaches the other.
// Where two sessions hold a transcript each, a recording alone could be either
// call's, and joins neither.
func TestATeamsRecordingAloneJoinsTheSessionOfItsSeriesHoldingTheTranscript(t *testing.T) {
	started := teamsOf("aa", "call-1", time.Date(2026, 8, 10, 11, 59, 0, 0, time.UTC))
	recording(&started)
	transcript := teamsOf("bb", "call-2", time.Date(2026, 8, 10, 12, 6, 0, 0, time.UTC))
	video := teamsOf("cc", "call-2", time.Date(2026, 8, 10, 12, 6, 0, 0, time.UTC))
	recording(&video)

	if reached := domain.Reach([]domain.Capture{transcript, video}, []domain.Capture{started}, nil, berlin); len(reached) != 3 {
		t.Fatalf("Reach() = %v, want the session holding the transcript reached", intakeIDs(reached))
	}
	meetings := domain.Assemble([]domain.Capture{started, transcript, video}, nil, berlin)
	if len(meetings) != 1 || len(meetings[0].Parts) != 3 {
		t.Fatalf("meetings = %+v, want one of three parts", meetings)
	}

	other := teamsOf("dd", "call-3", time.Date(2026, 8, 10, 15, 0, 0, 0, time.UTC))
	if meetings := domain.Assemble([]domain.Capture{started, transcript, video, other}, nil, berlin); len(meetings) != 3 {
		t.Fatalf("got %d meetings, want 3: two transcribed sessions leave the recording alone", len(meetings))
	}
}

// A transcript and a recording of one Teams call are one occurrence, and the
// filing joins them both.
func TestASeriesKeyJoinsAFilingWithEveryCaptureOfOneTeamsCall(t *testing.T) {
	day := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	transcript := teamsOf("ee", "call-1", day)
	video := teamsOf("ff", "call-1", day)
	recording(&video)
	meetings := domain.Assemble([]domain.Capture{transcript, video, granular("aa")}, []domain.Override{filedOn("aa", "2026-10-27")}, berlin)
	if len(meetings) != 1 || len(meetings[0].Parts) != 3 {
		t.Fatalf("meetings = %+v, want one of three parts", meetings)
	}
}

// Two filings of one series are not joined by it: the key crosses sides only.
func TestASeriesKeyNeverJoinsTwoFilings(t *testing.T) {
	overrides := []domain.Override{filedOn("aa", "2026-10-27"), filedOn("bb", "2026-10-27")}
	if meetings := domain.Assemble([]domain.Capture{granular("aa"), granular("bb")}, overrides, berlin); len(meetings) != 2 {
		t.Fatalf("got %d meetings, want 2", len(meetings))
	}
}

// unkeyed is a Granular filing that named no Teams call: no series key, so
// only a recorded link can join it.
func unkeyed(c *domain.Capture) { c.SeriesKey = "" }

// A filing with no key is dated by its filer's assertion alone, and a link an
// operator records between it and the Teams capture of that day joins them,
// Teams' transcript canonical whichever bytes sort first; without the link
// they stay apart, because a filing is no recorder resemblance joins.
func TestALinkJoinsAFilingAssertedToTheTeamsCallsDay(t *testing.T) {
	day := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	captures := []domain.Capture{granular("00", unkeyed), teamsOf("ff", "call-1", day)}
	dated := filedOn("00", "2026-10-27")
	link := override(domain.OverrideLink, anchors("sha256:00", "sha256:ff"))

	if apart := domain.Assemble(captures, []domain.Override{dated}, berlin); len(apart) != 2 {
		t.Fatalf("without the link: %d meetings, want 2", len(apart))
	}
	if reached := domain.Reach(nil, captures[:1], []domain.Override{dated, link}, berlin); len(reached) != 1 {
		t.Fatalf("Reach() over an empty custody = %v, want the pass alone", intakeIDs(reached))
	}
	if reached := domain.Reach(captures[1:], captures[:1], []domain.Override{dated, link}, berlin); len(reached) != 2 {
		t.Fatalf("Reach() = %v, want the linked Teams capture reached", intakeIDs(reached))
	}
	meetings := domain.Assemble(captures, []domain.Override{dated, link}, berlin)
	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want the link applied on the asserted day", len(meetings))
	}
	m := meetings[0]
	if len(m.Parts) != 2 || m.Parts[0].IntakeID != "teams-ff" || !m.Parts[0].Canonical || m.Parts[1].Canonical {
		t.Fatalf("Parts = %+v, want Teams' transcript canonical and the filing secondary", m.Parts)
	}
	if m.Date != "2026-10-27" || m.DateSource == domain.DateSourceAsserted {
		t.Errorf("Date = %q from %q, want Teams' own day", m.Date, m.DateSource)
	}
	if got := applied(m); len(got) != 1 || got[0] != "link:"+link.Hash {
		t.Errorf("overrides %v, want the link that shaped it", got)
	}
}

// The asserted day is a date like any other: a link to a Teams call on
// another day is not applied, nor one to a filing nobody dated.
func TestALinkNeverJoinsAFilingAssertedToAnotherDayOrNone(t *testing.T) {
	day := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	captures := []domain.Capture{granular("00", unkeyed), teamsOf("ff", "call-1", day)}
	link := override(domain.OverrideLink, anchors("sha256:00", "sha256:ff"))
	for name, overrides := range map[string][]domain.Override{
		"another day": {filedOn("00", "2026-10-26"), link},
		"no day":      {link},
	} {
		t.Run(name, func(t *testing.T) {
			meetings := domain.Assemble(captures, overrides, berlin)
			if len(meetings) != 2 {
				t.Fatalf("got %d meetings, want the link left unapplied", len(meetings))
			}
			for _, m := range meetings {
				if got := applied(m); len(got) > 1 || len(got) == 1 && got[0] == "link:"+link.Hash {
					t.Errorf("%s claims overrides %v, and the link shaped nothing", m.Date, got)
				}
			}
		})
	}
}

// A separate between a restarted call's sessions keeps them apart.
func TestASeparateKeepsARestartedSessionApart(t *testing.T) {
	started := teamsOf("aa", "call-1", time.Date(2026, 8, 10, 11, 59, 0, 0, time.UTC))
	recording(&started)
	transcript := teamsOf("bb", "call-2", time.Date(2026, 8, 10, 12, 6, 0, 0, time.UTC))
	separate := override(domain.OverrideSeparate, anchors("sha256:aa", "sha256:bb"))
	if meetings := domain.Assemble([]domain.Capture{started, transcript}, []domain.Override{separate}, berlin); len(meetings) != 2 {
		t.Fatalf("got %d meetings, want the separate honoured", len(meetings))
	}
}
