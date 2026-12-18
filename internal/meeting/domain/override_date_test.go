package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

func undated(c *domain.Capture) { c.OccurredAt = time.Time{} }

func dated(day string) func(*domain.Override) {
	return func(o *domain.Override) { o.Anchors, o.Date = []string{anchor("aa")}, day }
}

// A Google Recorder takeout named "6 Jul at 14-05.m4a" carries no year, so no
// capture resolves a date; the operator's assertion files it, and the meeting
// says the date is theirs rather than a source's.
func TestADateOverridePlacesADatelessCapture(t *testing.T) {
	date := override(domain.OverrideDate, dated("2025-07-06"), func(o *domain.Override) { o.Hash = anchor("55") })
	captures := []domain.Capture{hashed("aa", recording, undated)}

	if held := domain.Assemble(captures, nil, berlin); !held[0].Quarantined() {
		t.Fatalf("without the override the meeting is dated %q, want quarantined", held[0].Date)
	}

	meetings := domain.Assemble(captures, []domain.Override{date}, berlin)
	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want 1", len(meetings))
	}
	got := meetings[0]
	if got.Date != "2025-07-06" || got.DateSource != domain.DateSourceAsserted || got.DatePrecision != domain.DatePrecisionDate {
		t.Fatalf("date %q from %q at %q, want 2025-07-06 asserted at date precision", got.Date, got.DateSource, got.DatePrecision)
	}
	if !got.OccurredAt.IsZero() {
		t.Errorf("occurredAt %v, want none: the operator asserted a day, not an instant", got.OccurredAt)
	}
	if names := applied(got); len(names) != 1 || names[0] != "date:"+date.Hash {
		t.Errorf("overrides %v, want the date that placed it", names)
	}
	for _, evidence := range got.Evidence {
		if evidence.Field == domain.EvidenceDate {
			t.Errorf("date evidence names capture %s, and no capture supplied it", evidence.IntakeID)
		}
	}
}

// The date is a gate for the undated alone: a capture that resolved its own
// date keeps it, and the override that changed nothing is named nowhere.
func TestADateOverrideDoesNotOutrankASourcesDate(t *testing.T) {
	date := override(domain.OverrideDate, dated("2025-07-06"))

	meetings := domain.Assemble([]domain.Capture{hashed("aa")}, []domain.Override{date}, berlin)

	if meetings[0].Date == "2025-07-06" || meetings[0].DateSource == domain.DateSourceAsserted {
		t.Fatalf("date %q from %q, want the source's", meetings[0].Date, meetings[0].DateSource)
	}
	if names := applied(meetings[0]); len(names) != 0 {
		t.Errorf("overrides %v, want none", names)
	}
}

// A start read off the video is the operator's, and outranks the proxy every
// capture gave; the date evidence goes with it.
func TestATimedDateOverrideAssertsTheStart(t *testing.T) {
	timed := override(domain.OverrideDate, dated("2026-08-04"), func(o *domain.Override) { o.Time = "11:05" })

	got := domain.Assemble([]domain.Capture{hashed("aa", at(time.Date(2026, 8, 4, 10, 41, 0, 0, time.UTC), domain.DatePrecisionDate))}, []domain.Override{timed}, berlin)[0]

	if want := time.Date(2026, 8, 4, 9, 5, 0, 0, time.UTC); !got.OccurredAt.Equal(want) || got.DatePrecision != domain.DatePrecisionDateTime || got.DateSource != domain.DateSourceAsserted {
		t.Fatalf("OccurredAt %v at %q from %q, want %v asserted at datetime", got.OccurredAt, got.DatePrecision, got.DateSource, want)
	}
	if names := applied(got); len(names) != 1 {
		t.Errorf("overrides %v, want the timed date", names)
	}
	for _, evidence := range got.Evidence {
		if evidence.Field == domain.EvidenceDate {
			t.Errorf("date evidence names capture %s, and the operator supplied it", evidence.IntakeID)
		}
	}
}

func TestATimeIsRefusedOffADateOverrideOrMisshapen(t *testing.T) {
	for name, o := range map[string]domain.Override{
		"on a prefer": override(domain.OverridePrefer, anchors(anchor("aa")), func(o *domain.Override) { o.Time = "11:05" }),
		"misshapen":   override(domain.OverrideDate, dated("2026-08-04"), func(o *domain.Override) { o.Time = "11h05" }),
	} {
		if err := o.Validate(); !errors.Is(err, domain.ErrOverrideDate) {
			t.Errorf("%s: Validate = %v, want ErrOverrideDate", name, err)
		}
	}
}

// A withdraw restores the quarantine, as it restores any other automatic
// outcome.
func TestAWithdrawnDateOverrideRestoresTheQuarantine(t *testing.T) {
	date := override(domain.OverrideDate, dated("2025-07-06"), func(o *domain.Override) { o.Hash = anchor("55") })
	withdraw := withdrawal(date.Hash)

	meetings := domain.Assemble([]domain.Capture{hashed("aa", undated)}, []domain.Override{date, withdraw}, berlin)

	if !meetings[0].Quarantined() || len(meetings[0].Overrides) != 0 {
		t.Fatalf("date %q, overrides %v; want quarantined and shaped by nothing", meetings[0].Date, applied(meetings[0]))
	}
}

// A YouTube webinar is not a meeting: excluded, it assembles into nothing,
// and the captures beside it are untouched.
func TestAnExcludedCaptureAssemblesIntoNoMeeting(t *testing.T) {
	exclude := override(domain.OverrideExclude, anchors(anchor("aa")))
	captures := []domain.Capture{hashed("aa", undated), hashed("bb")}

	meetings := domain.Assemble(captures, []domain.Override{exclude}, berlin)

	if len(meetings) != 1 || meetings[0].Parts[0].ContentHash != anchor("bb") {
		t.Fatalf("got %d meetings, want only bb's", len(meetings))
	}
	if again := domain.Assemble(captures, []domain.Override{exclude, withdrawal(exclude.Hash)}, berlin); len(again) != 2 {
		t.Errorf("after the withdraw: %d meetings, want both back", len(again))
	}
}

// The stored documents of an excluded capture leave the index; the rest stay.
func TestExcludingDropsEveryDocumentHoldingAnExcludedCapture(t *testing.T) {
	exclude := override(domain.OverrideExclude, anchors(anchor("aa")))
	stored := []domain.StoredMeeting{
		{Hash: anchor("d1"), Meeting: domain.Meeting{Parts: []domain.Part{{ContentHash: anchor("aa")}}}},
		{Hash: anchor("d2"), Meeting: domain.Meeting{Parts: []domain.Part{{ContentHash: anchor("bb")}}}},
	}

	kept := domain.Excluding(stored, []domain.Override{exclude})
	if len(kept) != 1 || kept[0].Hash != anchor("d2") {
		t.Fatalf("kept %v, want d2 alone", kept)
	}
	if kept := domain.Excluding(stored, []domain.Override{exclude, withdrawal(exclude.Hash)}); len(kept) != 2 {
		t.Errorf("after the withdraw kept %d, want both", len(kept))
	}
}

// An excluded meeting says why it was hidden while the exclude is in force.
func TestExcludedBecauseIsTheReasonOfAnExcludeInForce(t *testing.T) {
	exclude := override(domain.OverrideExclude, anchors(anchor("aa")), func(o *domain.Override) { o.Reason = "gone" })
	meeting := domain.Meeting{Parts: []domain.Part{{ContentHash: anchor("aa")}}}

	if got := domain.ExcludedBecause(meeting, []domain.Override{exclude}); got != "gone" {
		t.Fatalf("got %q, want the exclude's reason", got)
	}
	if got := domain.ExcludedBecause(meeting, []domain.Override{exclude, withdrawal(exclude.Hash)}); got != "" {
		t.Errorf("after the withdraw: %q, want none", got)
	}
}

// Once a dated assembly is stored beside the quarantined one, the index files
// the meeting once, on its asserted date; withdrawn, the quarantine is the row.
func TestTheIndexPrefersTheAssertedDateWhileItIsInForce(t *testing.T) {
	date := override(domain.OverrideDate, dated("2025-07-06"), func(o *domain.Override) { o.Hash = anchor("55") })
	captures := []domain.Capture{hashed("aa", undated)}
	quarantined := domain.Assemble(captures, nil, berlin)[0]
	placed := domain.Assemble(captures, []domain.Override{date}, berlin)[0]
	stored := []domain.StoredMeeting{
		{Hash: anchor("d1"), Version: 1, Meeting: quarantined},
		{Hash: anchor("d2"), Version: 1, Meeting: placed},
	}

	if rows := domain.Index(stored, nil); len(rows) != 1 || rows[0].Meeting.Date != "2025-07-06" {
		t.Fatalf("rows %v, want the placed meeting alone", rows)
	}
	if rows := domain.Index(stored, map[string]bool{date.Hash: true}); len(rows) != 1 || !rows[0].Meeting.Quarantined() {
		t.Fatalf("withdrawn: rows %v, want the quarantined meeting alone", rows)
	}
}

func TestDateOverrideValidation(t *testing.T) {
	tests := []struct {
		name     string
		override domain.Override
		want     error
	}{
		{"a date with no day", override(domain.OverrideDate, dated("")), domain.ErrOverrideDate},
		{"a date that is not a day", override(domain.OverrideDate, dated("6 Jul")), domain.ErrOverrideDate},
		{"a day on another kind", override(domain.OverrideExclude, dated("2025-07-06")), domain.ErrOverrideDate},
		{"a date on two captures", override(domain.OverrideDate, dated("2025-07-06"), anchors(anchor("aa"), anchor("bb"))), domain.ErrOverrideAnchors},
		{"an exclude on none", override(domain.OverrideExclude, anchors()), domain.ErrOverrideAnchors},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := test.override.Validate(); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
	for _, valid := range []domain.Override{override(domain.OverrideDate, dated("2025-07-06")), override(domain.OverrideExclude, anchors(anchor("aa")))} {
		if err := valid.Validate(); err != nil {
			t.Errorf("%s: %v", valid.Kind, err)
		}
	}
}
