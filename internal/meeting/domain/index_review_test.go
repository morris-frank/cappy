package domain_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// hex64 is a capture's content hash, a valid override anchor, from one label.
func hex64(label string) string { return strings.Repeat(label, 64/len(label)) }

func on(day int, hour int) func(*domain.Capture) {
	return at(time.Date(2026, 10, day, hour, 0, 0, 0, time.UTC), domain.DatePrecisionDateTime)
}

// filed is a transcript filed through serve's page with no key: a local
// file, no instant, dated by the filer's assertion.
func filed(c *domain.Capture) {
	c.SourceKind = "local-file"
	c.OccurredAt, c.OccurredAtPrecision, c.OccurredAtSource = time.Time{}, "", ""
}

// stored assembles captures under overrides into the one meeting a test
// document holds.
func stored(t *testing.T, hash string, overrides []domain.Override, captures ...domain.Capture) domain.StoredMeeting {
	t.Helper()
	meetings := domain.Assemble(captures, overrides, berlin)
	if len(meetings) != 1 {
		t.Fatalf("%s assembled into %d meetings, want 1", hash, len(meetings))
	}
	return domain.StoredMeeting{Hash: anchor(hash), Version: 2, Meeting: meetings[0]}
}

func assertedDay(hash, day string) domain.Override {
	return domain.Override{Hash: anchor("0d"), Kind: domain.OverrideDate, Anchors: []string{hash}, Date: day, Reason: "filed", RunID: "run"}
}

func pairNames(pairs []domain.ReviewPair) []string {
	out := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		out = append(out, pair.A.Meeting.Title+"|"+pair.B.Meeting.Title+"="+string(pair.Signals[0]))
	}
	return out
}

// The review ranks a shared series key first, then the same date with times
// that overlap, then the same title, and a filed transcript nothing partners
// beside every meeting of its date last; each scenario is a day of its own.
func TestReviewPairsRanksSeriesThenOverlapThenTitle(t *testing.T) {
	granular := hex64("e1")
	documents := []domain.StoredMeeting{
		// The 5th: one series, two calls far apart, titled apart.
		stored(t, "01", nil, capture(hex64("a1"), on(5, 9), titled("Standup"), func(c *domain.Capture) { c.SeriesKey = "s" })),
		stored(t, "02", nil, capture(hex64("a2"), on(5, 15), titled("Standup, later"), func(c *domain.Capture) { c.SeriesKey = "s" })),
		// The 6th: the same title, hours apart.
		stored(t, "03", nil, capture(hex64("b1"), on(6, 9), titled("Budget"))),
		stored(t, "04", nil, capture(hex64("b2"), on(6, 15), titled("Budget"))),
		// The 7th: a filing that carries an instant, inside a Teams call.
		stored(t, "05", nil, capture(hex64("c1"), on(7, 10), titled("Field trial"), func(c *domain.Capture) { c.SourceKind = "local-file" })),
		stored(t, "06", nil, capture(hex64("c2"), on(7, 10), titled("Trial sync"))),
		// The 8th: Granular's filing, dated by assertion, beside the day's call.
		stored(t, "07", []domain.Override{assertedDay("sha256:"+granular, "2026-10-08")}, capture(granular, filed, titled("Granular call"))),
		stored(t, "08", nil, capture(hex64("d2"), on(8, 10), titled("Weekly"))),
	}

	pairs := domain.ReviewPairs(domain.Index(documents, nil), nil)
	got := strings.Join(pairNames(pairs), "\n")
	want := strings.Join([]string{
		"Standup|Standup, later=series",
		"Field trial|Trial sync=overlap",
		"Budget|Budget=title",
		"Granular call|Weekly=date",
	}, "\n")
	if got != want {
		t.Fatalf("pairs:\n%s\nwant:\n%s", got, want)
	}
	if !pairs[0].Linkable || !pairs[3].Linkable {
		t.Errorf("linkable = %v and %v, want a Teams pair linkable and a filing asserted to its day too", pairs[0].Linkable, pairs[3].Linkable)
	}
	if pairs[3].Anchors[0] != "sha256:"+granular {
		t.Errorf("anchors = %v, want the filing's capture first", pairs[3].Anchors)
	}
}

// A pair answered once is never asked again: a link or a separate in force
// naming a capture of each side decides it.
func TestReviewPairsLeavesOutAPairAnOverrideDecided(t *testing.T) {
	a, b := capture(hex64("b1"), on(6, 9), titled("Budget")), capture(hex64("b2"), on(6, 15), titled("Budget"))
	rows := domain.Index([]domain.StoredMeeting{stored(t, "03", nil, a), stored(t, "04", nil, b)}, nil)
	if pairs := domain.ReviewPairs(rows, nil); len(pairs) != 1 {
		t.Fatalf("undecided: %v, want the one pair", pairNames(pairs))
	}
	for _, kind := range []domain.OverrideKind{domain.OverrideLink, domain.OverrideSeparate} {
		decided := override(kind, anchors(b.ContentHash, a.ContentHash))
		if pairs := domain.ReviewPairs(rows, []domain.Override{decided}); len(pairs) != 0 {
			t.Errorf("after a %s: %v, want none", kind, pairNames(pairs))
		}
	}
}

// Two assemblies of one capture are not two meetings to merge: Index names
// them, and a link cannot express it.
func TestReviewPairsOffersNoSharedArtifact(t *testing.T) {
	held := stored(t, "09", nil, capture(hex64("f1"), on(9, 9), titled("Same")))
	redated := held
	redated.Hash, redated.Meeting.Date = anchor("0a"), "2026-10-10"
	rows := domain.Index([]domain.StoredMeeting{held, redated}, nil)
	if len(rows) != 2 {
		t.Fatalf("rows = %v, want both assemblies", rowHashes(rows))
	}
	if pairs := domain.ReviewPairs(rows, nil); len(pairs) != 0 {
		t.Errorf("pairs = %v, want none over shared bytes", pairNames(pairs))
	}
}

// The excerpt is where the two say the most alike past their openings.
func TestAlignedExcerptFindsWhereTheTwoTranscriptsAgree(t *testing.T) {
	say := func(lines ...string) []domain.Utterance {
		out := make([]domain.Utterance, 0, len(lines))
		for _, line := range lines {
			out = append(out, domain.Utterance{Speaker: "x", Text: line})
		}
		return out
	}
	a := say("hello everyone", "the weather", "nitrogen uptake on plot four was lower than expected", "thanks")
	b := say("hi", "ok so", "can we start", "right", "plot four nitrogen uptake looked lower", "bye")
	got := domain.AlignedExcerpt(a, b, 1)
	if !got.Found || got.A != 2 || got.B != 4 {
		t.Errorf("excerpt = %+v, want utterance 2 beside 4", got)
	}
	if got := domain.AlignedExcerpt(say("one", "two"), say("three", "four"), 0); got.Found {
		t.Errorf("excerpt = %+v, want none where nothing is shared", got)
	}
}

// A filing dated by assertion alone is linkable to a meeting of its day, as
// assembly applies such a link, and to none of another.
func TestReviewPairsMarksAnAssertedSameDayFilingLinkable(t *testing.T) {
	granular := hex64("e1")
	documents := []domain.StoredMeeting{
		stored(t, "07", []domain.Override{assertedDay("sha256:"+granular, "2026-10-08")}, capture(granular, filed, titled("Weekly"))),
		stored(t, "08", nil, capture(hex64("d2"), on(8, 10), titled("Weekly"))),
		stored(t, "09", nil, capture(hex64("d3"), on(9, 10), titled("Weekly"))),
	}
	pairs := domain.ReviewPairs(domain.Index(documents, nil), nil)
	for _, pair := range pairs {
		sameDay := pair.A.Meeting.Date == pair.B.Meeting.Date
		if pair.Linkable != sameDay {
			t.Errorf("%s and %s: linkable = %v, want %v", pair.A.Meeting.Date, pair.B.Meeting.Date, pair.Linkable, sameDay)
		}
		if sameDay && pair.Anchors[0] != "sha256:"+granular && pair.Anchors[1] != "sha256:"+granular {
			t.Errorf("anchors = %v, want the filing's capture named", pair.Anchors)
		}
	}
	if len(pairs) == 0 || !slices.ContainsFunc(pairs, func(p domain.ReviewPair) bool { return p.Linkable }) {
		t.Fatalf("pairs = %v, want the same-day pair offered and linkable", pairNames(pairs))
	}
}

// Within one signal, the newer day's pair comes first, whatever the hashes.
func TestReviewPairsOrdersOneSignalNewestFirst(t *testing.T) {
	documents := []domain.StoredMeeting{
		stored(t, "03", nil, capture(hex64("b1"), on(6, 9), titled("Budget"))),
		stored(t, "04", nil, capture(hex64("b2"), on(6, 15), titled("Budget"))),
		stored(t, "0a", nil, capture(hex64("b3"), on(9, 9), titled("Review"))),
		stored(t, "0b", nil, capture(hex64("b4"), on(9, 15), titled("Review"))),
	}
	got := pairNames(domain.ReviewPairs(domain.Index(documents, nil), nil))
	want := []string{"Review|Review=title", "Budget|Budget=title"}
	if !slices.Equal(got, want) {
		t.Errorf("pairs = %v, want %v", got, want)
	}
}
