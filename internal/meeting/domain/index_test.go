package domain_test

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// document assembles one meeting and presents it as the store holds it: at a
// content hash of its own, written by a release.
func document(hash string, version int, captures ...domain.Capture) domain.StoredMeeting {
	meetings := domain.Assemble(captures, nil, berlin)
	if len(meetings) != 1 {
		panic("test document wants exactly one meeting, got a different number")
	}
	return domain.StoredMeeting{Hash: anchor(hash), Version: version, Meeting: meetings[0]}
}

func labels(rows []domain.IndexRow) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Label)
	}
	return out
}

func rowHashes(rows []domain.IndexRow) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.MeetingHash)
	}
	return out
}

func candidates(row domain.IndexRow) []string {
	out := make([]string, 0, len(row.Duplicates))
	for _, candidate := range row.Duplicates {
		signals := make([]string, 0, len(candidate.Signals))
		for _, signal := range candidate.Signals {
			signals = append(signals, string(signal))
		}
		out = append(out, candidate.MeetingHash+"="+strings.Join(signals, ","))
	}
	return out
}

// The ordinary case, and the one that decides whether the index is usable at
// all: Teams publishes a recording and its transcript at different moments, so
// the store ends up holding the meeting as assembled from one artifact and,
// later, from both. That is one meeting.
func TestIndexDropsTheAssemblyALaterOneReplaced(t *testing.T) {
	recordingOnly := capture("aa", recording, func(c *domain.Capture) { c.PairKey = "pair-1" })
	transcript := capture("bb", func(c *domain.Capture) { c.PairKey = "pair-1" })

	rows := domain.Index([]domain.StoredMeeting{
		document("1a", 2, recordingOnly),
		document("2b", 2, recordingOnly, transcript),
	}, nil)

	if len(rows) != 1 {
		t.Fatalf("got %d rows for one meeting: %v", len(rows), rowHashes(rows))
	}
	if rows[0].MeetingHash != anchor("2b") {
		t.Errorf("row = %s, want the assembly holding both captures", rows[0].MeetingHash)
	}
	if len(rows[0].Duplicates) != 0 {
		t.Errorf("duplicates = %v, want none: the replaced document is not a candidate", candidates(rows[0]))
	}
}

// Every document hash moved when the document format went to version 2, so the
// store holds a version-1 and a version-2 document over exactly the same
// captures. The format version is the one ordering a stored document carries,
// and it is enough for this.
func TestIndexDropsTheEarlierFormatVersionOverTheSameCaptures(t *testing.T) {
	transcript := capture("aa")

	rows := domain.Index([]domain.StoredMeeting{
		document("1a", 2, transcript),
		document("2b", 1, transcript),
	}, nil)

	if len(rows) != 1 || rows[0].MeetingHash != anchor("1a") {
		t.Fatalf("rows = %v, want only the version-2 document", rowHashes(rows))
	}
}

// Teams writes a recording into the organiser's OneDrive, so custody holds the
// same bytes twice, and an assembly that reached only one capture of them
// beside one that reached both hold the same set of hashes. They are one
// meeting, and exactly one of them is current whichever way round the store
// lists them — the more captures, then the hash. Keeping both put two rows on
// one note name, and the second reported it foreign.
func TestIndexKeepsOneOfTwoAssembliesOverTheSameBytes(t *testing.T) {
	teams := capture("aa", recording)
	drive := capture("aa", recording, func(c *domain.Capture) {
		c.IntakeID = "019fda81-83cf-72d1-bd4a-f55b6715f8af"
		c.SourceKind = "onedrive"
	})
	other := capture("aa", recording, func(c *domain.Capture) {
		c.IntakeID = "019fda81-83cf-72d1-bd4a-f55b6715f8b0"
	})

	for _, stored := range [][]domain.StoredMeeting{
		{document("1a", 2, teams), document("2b", 2, teams, drive)},
		{document("2b", 2, teams, drive), document("1a", 2, teams)},
	} {
		if rows := domain.Index(stored, nil); len(rows) != 1 || rows[0].MeetingHash != anchor("2b") {
			t.Errorf("rows = %v, want only the assembly that reached both captures", rowHashes(rows))
		}
	}
	for _, stored := range [][]domain.StoredMeeting{
		{document("1a", 2, drive), document("2b", 2, other)},
		{document("2b", 2, other), document("1a", 2, drive)},
	} {
		if rows := domain.Index(stored, nil); len(rows) != 1 || rows[0].MeetingHash != anchor("1a") {
			t.Errorf("rows = %v, want one row whatever order the store listed them in", rowHashes(rows))
		}
	}
}

// The same bytes assembled before and after assembly timed a day-only
// capture: the timed one stands whatever the hashes, so a re-assembly need
// not remove the one it improves on.
func TestIndexKeepsTheTimedAssemblyOverTheSameBytes(t *testing.T) {
	published := time.Date(2026, 8, 4, 10, 41, 0, 0, time.UTC)
	timed := document("2b", 2, capture("aa", at(published, domain.DatePrecisionDate)))
	untimed := timed
	untimed.Hash, untimed.Meeting.OccurredAt, untimed.Meeting.DatePrecision = anchor("1a"), time.Time{}, domain.DatePrecisionDate

	for _, stored := range [][]domain.StoredMeeting{{untimed, timed}, {timed, untimed}} {
		if rows := domain.Index(stored, nil); len(rows) != 1 || rows[0].MeetingHash != anchor("2b") {
			t.Errorf("rows = %v, want only the timed assembly", rowHashes(rows))
		}
	}
}

// A separate override splits a group, so the corrected documents hold *fewer*
// captures than the document they correct — and containment alone would read the
// stale merged assembly as the current one and drop the operator's correction.
// It does not: a document naming a correction is never superseded by one that
// does not name it, and where nothing orders them the index says so.
func TestIndexKeepsACorrectedAssemblyBesideTheOneItCorrects(t *testing.T) {
	first := hashed("aa", func(c *domain.Capture) { c.OccurrenceKey = "call-1" })
	second := hashed("bb", recording, func(c *domain.Capture) { c.OccurrenceKey = "call-1" })
	separate := override(domain.OverrideSeparate, anchors(anchor("aa"), anchor("bb")),
		func(o *domain.Override) { o.Hash = anchor("11") })

	split := domain.Assemble([]domain.Capture{first, second}, []domain.Override{separate}, berlin)
	if len(split) != 2 {
		t.Fatalf("the override separated nothing: %d meetings", len(split))
	}

	rows := domain.Index([]domain.StoredMeeting{
		document("1a", 2, first, second),
		{Hash: anchor("2b"), Version: 2, Meeting: split[0]},
		{Hash: anchor("3c"), Version: 2, Meeting: split[1]},
	}, nil)

	if len(rows) != 3 {
		t.Fatalf("got %d rows, want the correction and the assembly it corrects: %v", len(rows), rowHashes(rows))
	}
	for _, row := range rows {
		if len(row.Duplicates) == 0 {
			t.Errorf("row %s names no duplicate candidate; an unordered pair has to be visible", row.MeetingHash)
		}
		for _, candidate := range row.Duplicates {
			if len(candidate.Signals) == 0 || candidate.Signals[0] != domain.SignalSharedArtifact {
				t.Errorf("row %s candidate %v, want a shared-artifact signal", row.MeetingHash, candidates(row))
			}
		}
	}
}

// Two documents sharing no capture are two meetings, and what makes them a
// candidate pair is evidence a source stated on the same date.
func TestIndexNamesCandidatesOnTheEvidenceTwoMeetingsShare(t *testing.T) {
	series := func(c *domain.Capture) { c.SeriesKey = "series-1" }
	titled := func(c *domain.Capture) { c.Title = "Weekly  standup" }
	url := func(c *domain.Capture) { c.SourceURL = "https://teams.example/x" }

	rows := domain.Index([]domain.StoredMeeting{
		document("1a", 2, capture("aa", series, titled, url)),
		document("2b", 2, capture("bb", series, func(c *domain.Capture) { c.Title = "Weekly standup" }, url)),
	}, nil)

	if len(rows) != 2 {
		t.Fatalf("got %d rows, want two meetings: %v", len(rows), rowHashes(rows))
	}
	for _, row := range rows {
		got := candidates(row)
		if len(got) != 1 {
			t.Fatalf("row %s candidates = %v, want one", row.MeetingHash, got)
		}
		// Whitespace is normalised and nothing else, so "Weekly  standup" and
		// "Weekly standup" are the same title and a case change would not be.
		if !strings.HasSuffix(got[0], "=series,source-url,title") {
			t.Errorf("candidate = %q, want every shared signal in enum order", got[0])
		}
	}
}

// Never matching across dates governs the signals too: the same series, the
// same URL and the same title on two different days are two meetings and not a
// question.
func TestIndexNeverNamesACandidateAcrossDates(t *testing.T) {
	nextDay := at(time.Date(2026, 8, 5, 9, 30, 0, 0, time.UTC), domain.DatePrecisionDateTime)
	alike := func(c *domain.Capture) {
		c.SeriesKey, c.Title, c.SourceURL = "series-1", "Weekly standup", "https://teams.example/x"
	}

	rows := domain.Index([]domain.StoredMeeting{
		document("1a", 2, capture("aa", alike)),
		document("2b", 2, capture("bb", alike, nextDay)),
	}, nil)

	for _, row := range rows {
		if len(row.Duplicates) != 0 {
			t.Errorf("row %s names %v across two dates", row.MeetingHash, candidates(row))
		}
	}
}

// A shared capture is not qualified by the date, and this is why: two assemblies
// that resolved *different* dates for one set of captures are exactly the pair
// worth surfacing, and a date-qualified signal would hide it.
func TestIndexNamesASharedArtifactEvenWhereTheDatesDisagree(t *testing.T) {
	transcript := capture("aa")
	misdated := capture("aa", at(time.Date(2026, 8, 5, 9, 30, 0, 0, time.UTC), domain.DatePrecisionDate))

	rows := domain.Index([]domain.StoredMeeting{
		document("1a", 2, transcript),
		document("2b", 2, misdated),
	}, nil)

	if len(rows) != 2 {
		t.Fatalf("got %d rows, want both assemblies: %v", len(rows), rowHashes(rows))
	}
	for _, row := range rows {
		got := candidates(row)
		if len(got) != 1 || !strings.HasSuffix(got[0], "=shared-artifact") {
			t.Errorf("row %s candidates = %v, want one shared-artifact candidate", row.MeetingHash, got)
		}
	}
}

// Rows come out in the order of the meetings they describe, not the store's,
// and a candidate pair is named on both sides, each row naming the other.
func TestIndexOrdersRowsByMeetingAndNamesAPairBothWays(t *testing.T) {
	series := func(c *domain.Capture) { c.SeriesKey = "series-1" }
	earlier := at(time.Date(2026, 8, 1, 8, 0, 0, 0, time.UTC), domain.DatePrecisionDateTime)

	rows := domain.Index([]domain.StoredMeeting{
		document("2b", 2, capture("bb", series)),
		document("3c", 2, capture("cc", earlier)),
		document("1a", 2, capture("aa", series)),
	}, nil)

	want := []string{anchor("3c"), anchor("1a"), anchor("2b")}
	if got := rowHashes(rows); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("rows = %v, want %v", got, want)
	}
	if got := candidates(rows[0]); len(got) != 0 {
		t.Errorf("row %s candidates = %v, want none", rows[0].MeetingHash, got)
	}
	if got := strings.Join(candidates(rows[1]), "|"); got != anchor("2b")+"=series" {
		t.Errorf("row %s candidates = %s, want the other row", rows[1].MeetingHash, got)
	}
	if got := strings.Join(candidates(rows[2]), "|"); got != anchor("1a")+"=series" {
		t.Errorf("row %s candidates = %s, want the other row", rows[2].MeetingHash, got)
	}
}

// The index is a file cappy overwrites, so a pass that reshuffled would produce
// a diff every day for no change in meaning.
func TestIndexIsDeterministicWhateverOrderTheStoreListed(t *testing.T) {
	stored := []domain.StoredMeeting{
		document("1a", 2, capture("aa", func(c *domain.Capture) { c.SeriesKey = "series-1" })),
		document("2b", 2, capture("bb", func(c *domain.Capture) { c.SeriesKey = "series-1" })),
		document("3c", 2, capture("cc", at(time.Date(2026, 8, 1, 8, 0, 0, 0, time.UTC), domain.DatePrecisionDateTime))),
		document("4d", 1, capture("dd", at(time.Date(2026, 8, 9, 8, 0, 0, 0, time.UTC), domain.DatePrecisionDate))),
	}

	want := domain.Index(stored, nil)
	shuffled := append([]domain.StoredMeeting{}, stored...)
	for range 8 {
		rand.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })

		got := domain.Index(shuffled, nil)
		if len(got) != len(want) {
			t.Fatalf("got %d rows, want %d", len(got), len(want))
		}
		for i := range want {
			if got[i].MeetingHash != want[i].MeetingHash {
				t.Fatalf("row %d = %s, want %s", i, got[i].MeetingHash, want[i].MeetingHash)
			}
			if strings.Join(candidates(got[i]), "|") != strings.Join(candidates(want[i]), "|") {
				t.Errorf("row %d candidates = %v, want %v", i, candidates(got[i]), candidates(want[i]))
			}
		}
	}
}

func TestLabelIsTheDateAndTheSourcesTitle(t *testing.T) {
	rows := domain.Index([]domain.StoredMeeting{
		document("1a", 2, capture("aa", func(c *domain.Capture) { c.Title = "Weekly\tstandup " })),
	}, nil)

	if got := labels(rows); len(got) != 1 || got[0] != "2026-08-04 Weekly standup" {
		t.Errorf("labels = %v, want the date and the normalised title", got)
	}
}

func TestLabelOfAnUntitledMeetingIsItsDate(t *testing.T) {
	rows := domain.Index([]domain.StoredMeeting{document("1a", 2, capture("aa"))}, nil)

	if got := labels(rows); len(got) != 1 || got[0] != "2026-08-04" {
		t.Errorf("labels = %v, want the date alone", got)
	}
}

// A quarantined capture whose source stated no subject has neither of the two
// facts a label is made of. Its own key is the only thing left that
// distinguishes it, and a row named nothing would be worse than one named that.
func TestLabelFallsBackToTheDocumentHash(t *testing.T) {
	undated := capture("aa", func(c *domain.Capture) {
		c.OccurredAt, c.OccurredAtSource, c.OccurredAtPrecision = time.Time{}, "", ""
	})

	rows := domain.Index([]domain.StoredMeeting{document("1a", 2, undated)}, nil)

	want := strings.TrimPrefix(anchor("1a"), "sha256:")[:8]
	if got := labels(rows); len(got) != 1 || got[0] != want {
		t.Errorf("labels = %v, want %q", got, want)
	}
}

// The three verdicts, and the distinction Held's third value exists for: an
// imported recording is not a meeting waiting for a transcript.
func TestStatusReasonSaysWhichAbsenceItIs(t *testing.T) {
	tests := []struct {
		name    string
		meeting domain.Meeting
		status  domain.Status
		reason  string
	}{
		{
			name:    "waiting for a transcript",
			meeting: domain.Assemble([]domain.Capture{capture("aa", recording)}, nil, berlin)[0],
			status:  domain.StatusNeedsTranscript,
			reason:  "a recording is held and no transcript has arrived yet",
		},
		{
			name: "both held",
			meeting: domain.Assemble([]domain.Capture{
				capture("aa", func(c *domain.Capture) { c.PairKey = "pair-1" }),
				capture("bb", recording, func(c *domain.Capture) { c.PairKey = "pair-1" }),
			}, nil, berlin)[0],
			status: domain.StatusReady,
			reason: "the transcript and the recording are both held",
		},
		{
			name: "no date at all",
			meeting: domain.Assemble([]domain.Capture{capture("aa", func(c *domain.Capture) {
				c.OccurredAt, c.OccurredAtSource, c.OccurredAtPrecision = time.Time{}, "", ""
			})}, nil, berlin)[0],
			status: domain.StatusQuarantined,
			reason: "no capture resolved a date, so there is nowhere to file it",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.meeting.Status(); got != test.status {
				t.Fatalf("Status() = %q, want %q", got, test.status)
			}
			if got := test.meeting.StatusReason(); got != test.reason {
				t.Errorf("StatusReason() = %q, want %q", got, test.reason)
			}
		})
	}
}

// Kin are the documents on this meeting's date holding any of its captured
// bytes, and nothing that merely resembles it: the same title and date over
// other bytes is another meeting, and the same bytes on another day is a
// recording reused, never this meeting's note.
func TestKinIsSharedBytesOnTheSameDateAndNothingWeaker(t *testing.T) {
	meeting := func(date, title string, hashes ...string) domain.Meeting {
		m := domain.Meeting{Date: date, Title: title}
		for _, hash := range hashes {
			m.Parts = append(m.Parts, domain.Part{ContentHash: hash})
		}
		return m
	}
	subject := meeting("2026-09-09", "Newsletter Sync", "sha256:teams", "sha256:transcript")
	stored := []domain.StoredMeeting{
		{Hash: "sha256:own", Meeting: subject},
		{Hash: "sha256:onedrive-copy", Meeting: meeting("2026-09-09", "Recording", "sha256:teams")},
		{Hash: "sha256:same-title", Meeting: meeting("2026-09-09", "Newsletter Sync", "sha256:other")},
		{Hash: "sha256:other-day", Meeting: meeting("2026-09-16", "Newsletter Sync", "sha256:teams")},
		{Hash: "sha256:no-bytes", Meeting: meeting("2026-09-09", "Newsletter Sync", "")},
	}

	got := domain.Kin(subject, stored)
	if want := []string{"sha256:onedrive-copy", "sha256:own"}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("Kin = %v, want %v", got, want)
	}
	if got := domain.Kin(meeting("", "Newsletter Sync", "sha256:teams"), stored); got != nil {
		t.Errorf("a dateless meeting claims %v, want nothing", got)
	}
}

// Two transcripts of one call and an operator's prefer of the second: the
// assembly that applied it, and the one rebuilt after it was taken back.
func preferred(t *testing.T, later ...domain.Override) (stale, rebuilt domain.Meeting, prefer domain.Override) {
	t.Helper()
	call := func(c *domain.Capture) { c.OccurrenceKey = "call-1" }
	captures := []domain.Capture{hashed("aa", call), hashed("bb", call)}
	prefer = override(domain.OverridePrefer, anchors(anchor("bb")),
		func(o *domain.Override) { o.Hash = anchor("33") })

	applied := domain.Assemble(captures, []domain.Override{prefer}, berlin)
	again := domain.Assemble(captures, append([]domain.Override{prefer}, later...), berlin)
	if len(applied) != 1 || len(again) != 1 {
		t.Fatalf("assembled %d and %d meetings, want one each", len(applied), len(again))
	}
	return applied[0], again[0], prefer
}

// A withdrawn prefer leaves the assembly that applied it naming one more
// override than the rebuilt one, which used to be what made it current. The
// stale document holds the lower hash, so no tiebreak rescues the rebuild.
func TestIndexShowsTheRebuildAfterAPreferIsWithdrawn(t *testing.T) {
	withdraw := override(domain.OverrideWithdraw, anchors(),
		func(o *domain.Override) { o.Hash, o.Revokes = anchor("44"), anchor("33") })
	stale, rebuilt, prefer := preferred(t, withdraw)

	for _, stored := range [][]domain.StoredMeeting{
		{{Hash: anchor("1a"), Version: 2, Meeting: stale}, {Hash: anchor("2b"), Version: 2, Meeting: rebuilt}},
		{{Hash: anchor("2b"), Version: 2, Meeting: rebuilt}, {Hash: anchor("1a"), Version: 2, Meeting: stale}},
	} {
		rows := domain.Index(stored, map[string]bool{prefer.Hash: true})
		if len(rows) != 1 || rows[0].MeetingHash != anchor("2b") {
			t.Errorf("rows = %v, want only the rebuilt meeting", rowHashes(rows))
		}
	}
}

// A prefer revoked by another names a different override in the rebuild, so
// neither document contained the other and both stayed as rows.
func TestIndexShowsTheRebuildAfterAnOverrideIsRevoked(t *testing.T) {
	replacement := override(domain.OverridePrefer, anchors(anchor("aa")),
		func(o *domain.Override) { o.Hash, o.Revokes = anchor("55"), anchor("33") })
	stale, rebuilt, prefer := preferred(t, replacement)

	rows := domain.Index([]domain.StoredMeeting{
		{Hash: anchor("1a"), Version: 2, Meeting: stale},
		{Hash: anchor("2b"), Version: 2, Meeting: rebuilt},
	}, map[string]bool{prefer.Hash: true})

	if len(rows) != 1 || rows[0].MeetingHash != anchor("2b") {
		t.Errorf("rows = %v, want only the rebuilt meeting", rowHashes(rows))
	}
}

// With nothing withdrawn the assembly naming the prefer is the current one,
// as it was before an override could be taken back.
func TestIndexKeepsTheAssemblyNamingAnOverrideInForce(t *testing.T) {
	applied, _, prefer := preferred(t)
	_, automatic, _ := preferred(t, override(domain.OverrideWithdraw, anchors(),
		func(o *domain.Override) { o.Hash, o.Revokes = anchor("44"), prefer.Hash }))

	rows := domain.Index([]domain.StoredMeeting{
		{Hash: anchor("1a"), Version: 2, Meeting: automatic},
		{Hash: anchor("2b"), Version: 2, Meeting: applied},
	}, nil)

	if len(rows) != 1 || rows[0].MeetingHash != anchor("2b") {
		t.Errorf("rows = %v, want only the assembly naming the prefer", rowHashes(rows))
	}
}

// A filing dated only by its filer's override, once its Teams call arrives, is
// assembled into the call's meeting, which Teams dates and so names no date
// override. The filing's own earlier document is still that meeting assembled
// from less: the joined one replaces it, or the vault holds a note for each.
func TestIndexDropsAFilingItsTeamsCallJoined(t *testing.T) {
	day := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	live := granular("aa")
	overrides := []domain.Override{filedOn("aa", "2026-10-27")}
	alone := domain.Assemble([]domain.Capture{live}, overrides, berlin)
	joined := domain.Assemble([]domain.Capture{live, teamsOf("ff", "call-1", day)}, overrides, berlin)
	if len(alone) != 1 || len(joined) != 1 {
		t.Fatalf("assembled %d and %d meetings, want one each", len(alone), len(joined))
	}

	for _, stored := range [][]domain.StoredMeeting{
		{{Hash: anchor("1a"), Version: 2, Meeting: alone[0]}, {Hash: anchor("2b"), Version: 2, Meeting: joined[0]}},
		{{Hash: anchor("2b"), Version: 2, Meeting: joined[0]}, {Hash: anchor("1a"), Version: 2, Meeting: alone[0]}},
	} {
		if rows := domain.Index(stored, nil); len(rows) != 1 || rows[0].MeetingHash != anchor("2b") {
			t.Errorf("rows = %v, want only the meeting its Teams call joined", rowHashes(rows))
		}
	}
}

// A filing whose asserted day the joined meeting does not keep is still its
// own assembly: the assertion is what would be lost.
func TestIndexKeepsAFilingWhoseAssertedDayAJoinDisagreesWith(t *testing.T) {
	day := time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	misfiled := filedOn("aa", "2026-10-26")
	misfiled.Hash = anchor("66")
	alone := domain.Assemble([]domain.Capture{granular("aa")}, []domain.Override{misfiled}, berlin)
	joined := domain.Assemble([]domain.Capture{granular("aa"), teamsOf("ff", "call-1", day)},
		[]domain.Override{filedOn("aa", "2026-10-27")}, berlin)
	if len(alone) != 1 || len(joined) != 1 {
		t.Fatalf("assembled %d and %d meetings, want one each", len(alone), len(joined))
	}

	rows := domain.Index([]domain.StoredMeeting{
		{Hash: anchor("1a"), Version: 2, Meeting: alone[0]},
		{Hash: anchor("2b"), Version: 2, Meeting: joined[0]},
	}, nil)
	if len(rows) != 2 {
		t.Errorf("rows = %v, want both: the filing asserted another day", rowHashes(rows))
	}
}

// A link only ever joins, so an assembly holding every capture of one that
// named a link honours it, named or not: links the pass applied first may have
// joined those captures already, and an override that shaped nothing is not
// named. Requiring the name kept both as one note's two rows.
func TestIndexDropsTheAssemblyALargerOneJoinedWithoutItsLink(t *testing.T) {
	a := capture(strings.Repeat("a", 64), intake("a"))
	b := capture(strings.Repeat("b", 64), intake("b"))
	c := capture(strings.Repeat("c", 64), intake("c"))
	link := func(hash string, first, second domain.Capture) domain.Override {
		return override(domain.OverrideLink, anchors(first.ContentHash, second.ContentHash), func(o *domain.Override) { o.Hash = anchor(hash) })
	}
	alone := domain.Assemble([]domain.Capture{a, b}, []domain.Override{link("9f", a, b)}, berlin)
	joined := domain.Assemble([]domain.Capture{a, b, c}, []domain.Override{link("1a", a, c), link("2b", b, c), link("9f", a, b)}, berlin)
	if len(alone) != 1 || len(joined) != 1 || len(joined[0].Overrides) != 2 {
		t.Fatalf("assembled %d and %d meetings, want one each with the redundant link unnamed", len(alone), len(joined))
	}

	rows := domain.Index([]domain.StoredMeeting{
		{Hash: anchor("1a"), Version: 2, Meeting: alone[0]},
		{Hash: anchor("2b"), Version: 2, Meeting: joined[0]},
	}, nil)
	if len(rows) != 1 || rows[0].MeetingHash != anchor("2b") {
		t.Errorf("rows = %v, want only the larger assembly", rowHashes(rows))
	}
}
