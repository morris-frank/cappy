package domain_test

import (
	"slices"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

var berlin = mustLoad("Europe/Berlin")

func mustLoad(name string) *time.Location {
	zone, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return zone
}

func capture(hash string, opts ...func(*domain.Capture)) domain.Capture {
	c := domain.Capture{
		IntakeID:            "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		SourceKind:          "teams",
		Kind:                domain.KindTranscript,
		ContentHash:         "sha256:" + hash,
		MediaType:           "text/vtt",
		OccurredAt:          time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC),
		OccurredAtSource:    domain.DateSourceProvided,
		OccurredAtPrecision: domain.DatePrecisionDateTime,
	}
	for _, opt := range opts {
		opt(&c)
	}
	return c
}

func at(instant time.Time, precision domain.DatePrecision) func(*domain.Capture) {
	return func(c *domain.Capture) { c.OccurredAt, c.OccurredAtPrecision = instant, precision }
}

func recording(c *domain.Capture) {
	c.Kind = domain.KindRecording
	c.MediaType = "video/mp4"
}

func TestAssembleMergesOnAPairKey(t *testing.T) {
	meetings := domain.Assemble([]domain.Capture{
		capture("aa", func(c *domain.Capture) { c.PairKey = "pair-1" }),
		capture("bb", recording, func(c *domain.Capture) { c.PairKey = "pair-1" }),
	}, nil, berlin)

	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want 1", len(meetings))
	}
	if len(meetings[0].Parts) != 2 {
		t.Errorf("Parts = %+v, want the transcript and the recording", meetings[0].Parts)
	}
}

// A meeting has to stay recognisable as parts join it. Teams publishes a
// recording and a transcript at different moments, so the same meeting is
// assembled once from one artifact and again from both — and a projection whose
// token changed in between reads its own output as somebody else's.
//
// The guarantee is containment, not equality: captures only join a group, so a
// later assembly's token set holds every earlier one's.
func TestAssembleKeepsAMeetingsEarlierIdentitiesWhenAPartJoins(t *testing.T) {
	// The transcript sorts ahead of the recording and its bytes are lower, so
	// anything derived from the part list moves between these two.
	recordingOnly := capture("aa", recording, func(c *domain.Capture) { c.OccurrenceKey = "call-1" })
	transcript := capture("00", func(c *domain.Capture) {
		// Carries a pairKey the recording never had, which is what moved a
		// smallest-key identity.
		c.PairKey, c.OccurrenceKey = "pair-1", "call-1"
	})

	alone := domain.Assemble([]domain.Capture{recordingOnly}, nil, berlin)
	both := domain.Assemble([]domain.Capture{recordingOnly, transcript}, nil, berlin)
	if len(alone) != 1 || len(both) != 1 {
		t.Fatalf("assembled %d then %d meetings, want one each", len(alone), len(both))
	}

	if len(alone[0].Identities) == 0 {
		t.Fatal("Identities is empty; the projection has nothing to key on")
	}
	for _, identity := range alone[0].Identities {
		if !slices.Contains(both[0].Identities, identity) {
			t.Errorf("identity %q was lost when a transcript joined; the note it wrote is now unrecognisable", identity)
		}
	}
	if both[0].Parts[0].ContentHash == alone[0].Parts[0].ContentHash {
		t.Error("the first part did not move; this test no longer proves anything")
	}
}

// The chaining case: two transcripts with distinct pairKeys, merged by a shared
// callId. Whichever arrives second must not displace what the first published.
func TestAssembleKeepsEarlierIdentitiesWhenAChainedPartJoins(t *testing.T) {
	first := capture("aa", func(c *domain.Capture) { c.PairKey, c.OccurrenceKey = "pair-9", "call-1" })
	second := capture("bb", func(c *domain.Capture) { c.PairKey, c.OccurrenceKey = "pair-1", "call-1" })

	alone := domain.Assemble([]domain.Capture{first}, nil, berlin)
	both := domain.Assemble([]domain.Capture{first, second}, nil, berlin)
	if len(alone) != 1 || len(both) != 1 {
		t.Fatalf("assembled %d then %d meetings, want one each", len(alone), len(both))
	}

	for _, identity := range alone[0].Identities {
		if !slices.Contains(both[0].Identities, identity) {
			t.Errorf("identity %q was lost when a chained transcript joined", identity)
		}
	}
}

// Two meetings share no token, or a projection that keys on one files them as
// a single meeting.
func TestAssembleGivesTwoMeetingsDisjointIdentities(t *testing.T) {
	meetings := domain.Assemble([]domain.Capture{
		capture("aa", func(c *domain.Capture) { c.PairKey = "pair-1" }),
		capture("bb", func(c *domain.Capture) { c.PairKey = "pair-2" }),
	}, nil, berlin)

	if len(meetings) != 2 {
		t.Fatalf("got %d meetings, want 2", len(meetings))
	}
	for _, identity := range meetings[0].Identities {
		if slices.Contains(meetings[1].Identities, identity) {
			t.Errorf("both meetings claim identity %q", identity)
		}
	}
}

// A capture with no source-asserted occurrence identifier still needs a token,
// or its note cannot be told apart from a different meeting sharing its name.
func TestAssembleIdentifiesAMeetingWithNoOccurrenceKeys(t *testing.T) {
	meetings := domain.Assemble([]domain.Capture{capture("aa")}, nil, berlin)

	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want 1", len(meetings))
	}
	if len(meetings[0].Identities) == 0 {
		t.Error("Identities is empty; the bytes were the only identifier left and were not used")
	}
}

// The identifiers chain: a recording sharing a callId with one transcript,
// which shares a contentCorrelationId with another, is one meeting with all
// three. A single pass over one key would leave two meetings.
func TestAssembleFollowsChainedIdentifiers(t *testing.T) {
	meetings := domain.Assemble([]domain.Capture{
		capture("aa", func(c *domain.Capture) { c.PairKey = "pair-1" }),
		capture("bb", func(c *domain.Capture) { c.PairKey = "pair-1"; c.OccurrenceKey = "call-1" }),
		capture("cc", recording, func(c *domain.Capture) { c.OccurrenceKey = "call-1" }),
	}, nil, berlin)

	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want 1: the identifiers chain", len(meetings))
	}
	if len(meetings[0].Parts) != 3 {
		t.Errorf("Parts = %+v, want all three captures", meetings[0].Parts)
	}
}

// Identical bytes are the same object, whatever else differs.
func TestAssembleMergesOnAnIdenticalContentHash(t *testing.T) {
	meetings := domain.Assemble([]domain.Capture{
		capture("aa", func(c *domain.Capture) { c.SourceKind = "teams" }),
		capture("aa", func(c *domain.Capture) { c.SourceKind = "onedrive" }),
	}, nil, berlin)

	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want 1", len(meetings))
	}
	if len(meetings[0].Sources) != 2 {
		t.Errorf("Sources = %v, want both connectors recorded", meetings[0].Sources)
	}
}

// Every occurrence of a weekly standup carries one meetingId. Merging on it
// would collapse a quarter of standups into a single document.
func TestAssembleNeverMergesOnASeriesKey(t *testing.T) {
	meetings := domain.Assemble([]domain.Capture{
		capture("aa", func(c *domain.Capture) { c.SeriesKey = "standup" }),
		capture("bb", at(time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC), domain.DatePrecisionDateTime),
			func(c *domain.Capture) { c.SeriesKey = "standup" }),
	}, nil, berlin)

	if len(meetings) != 2 {
		t.Fatalf("got %d meetings, want 2: a series is not an identity", len(meetings))
	}
	if meetings[0].SeriesKey != "standup" {
		t.Errorf("SeriesKey = %q, want it carried through", meetings[0].SeriesKey)
	}
}

// Never matching across dates is absolute, and it is the reason the group key is
// qualified by date rather than checked afterwards: a source that reuses an
// identifier across days cannot merge two days into one meeting.
func TestAssembleNeverMatchesAcrossDates(t *testing.T) {
	meetings := domain.Assemble([]domain.Capture{
		capture("aa", func(c *domain.Capture) { c.PairKey = "reused" }),
		capture("bb", at(time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC), domain.DatePrecisionDateTime),
			func(c *domain.Capture) { c.PairKey = "reused" }),
	}, nil, berlin)

	if len(meetings) != 2 {
		t.Fatalf("got %d meetings, want 2: dates never merge", len(meetings))
	}
}

// A meeting at 23:30 Berlin time is 21:30 UTC on the same day, but one at
// 00:30 Berlin is 22:30 UTC the day before. Resolving in UTC would file that
// meeting under the previous day, where nobody would look for it.
func TestAssembleResolvesTheDateInTheOperatorsZone(t *testing.T) {
	lateEvening := time.Date(2026, 8, 4, 22, 30, 0, 0, time.UTC) // 00:30 on the 5th in Berlin

	meetings := domain.Assemble([]domain.Capture{capture("aa", at(lateEvening, domain.DatePrecisionDateTime))}, nil, berlin)

	if meetings[0].Date != "2026-08-05" {
		t.Errorf("Date = %q, want 2026-08-05 — the operator's calendar, not UTC's", meetings[0].Date)
	}
}

// Precision is evidence quality, not a formatting hint: a transcript's
// createdDateTime carries a true day and a false time, so it must not set the
// meeting's instant when a real start time is in the same group.
func TestAssemblePrefersTheBestEvidencedDate(t *testing.T) {
	start := time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC)
	published := time.Date(2026, 8, 4, 10, 41, 7, 0, time.UTC)

	meetings := domain.Assemble([]domain.Capture{
		capture("aa", at(published, domain.DatePrecisionDate), func(c *domain.Capture) { c.PairKey = "pair-1" }),
		capture("bb", recording, at(start, domain.DatePrecisionDateTime), func(c *domain.Capture) { c.PairKey = "pair-1" }),
	}, nil, berlin)

	if !meetings[0].OccurredAt.Equal(start) {
		t.Errorf("OccurredAt = %v, want the meeting start %v", meetings[0].OccurredAt, start)
	}
	if meetings[0].DatePrecision != domain.DatePrecisionDateTime {
		t.Errorf("DatePrecision = %q, want datetime", meetings[0].DatePrecision)
	}
}

// At date precision there is no instant, and midnight is not one. Synthesising
// it would make a guess indistinguishable from a fact everywhere downstream.
func TestAssembleLeavesTheInstantZeroAtDatePrecision(t *testing.T) {
	day := time.Date(2026, 8, 4, 0, 0, 0, 0, time.UTC)

	meetings := domain.Assemble([]domain.Capture{capture("aa", at(day, domain.DatePrecisionDate), func(c *domain.Capture) { c.SourceKind = "local-file" })}, nil, berlin)

	if !meetings[0].OccurredAt.IsZero() || meetings[0].DatePrecision != domain.DatePrecisionDate {
		t.Errorf("OccurredAt = %v at %q, want zero at date precision", meetings[0].OccurredAt, meetings[0].DatePrecision)
	}
	if meetings[0].Date != "2026-08-04" {
		t.Errorf("Date = %q, want the day the capture states", meetings[0].Date)
	}
}

// Teams publishes after the meeting ends and OneDrive stamps the recording's
// start: both measured, neither the start, the earliest the nearest to it.
// Said approximate, it beats showing no time at all.
func TestAssembleTakesTheEarliestProxyAsAnApproximateStart(t *testing.T) {
	stamped := time.Date(2026, 8, 4, 9, 31, 0, 0, time.UTC)
	published := time.Date(2026, 8, 4, 10, 41, 7, 0, time.UTC)

	meetings := domain.Assemble([]domain.Capture{
		capture("aa", at(published, domain.DatePrecisionDate), func(c *domain.Capture) { c.ContentHash = "sha256:same" }),
		capture("bb", recording, at(stamped, domain.DatePrecisionDate), func(c *domain.Capture) {
			c.SourceKind, c.OccurredAtSource, c.ContentHash = "onedrive", domain.DateSourceFilenameParsed, "sha256:same"
		}),
	}, nil, berlin)

	if len(meetings) != 1 {
		t.Fatalf("got %d meetings, want 1", len(meetings))
	}
	if got := meetings[0]; !got.OccurredAt.Equal(stamped) || got.DatePrecision != domain.DatePrecisionApproximate || got.DateSource != domain.DateSourceFilenameParsed {
		t.Errorf("OccurredAt = %v at %q from %q, want the recording's stamp, approximate", got.OccurredAt, got.DatePrecision, got.DateSource)
	}
}

func TestAssembleQuarantinesADatelessCapture(t *testing.T) {
	meetings := domain.Assemble([]domain.Capture{
		capture("aa", at(time.Time{}, domain.DatePrecisionDate), func(c *domain.Capture) { c.PairKey = "pair-1" }),
		capture("bb", at(time.Time{}, domain.DatePrecisionDate), func(c *domain.Capture) { c.PairKey = "pair-1" }),
	}, nil, berlin)

	// Unknown is not a value two things can share, so two dateless captures do
	// not merge with each other either.
	if len(meetings) != 2 {
		t.Fatalf("got %d meetings, want 2: an unknown date matches nothing", len(meetings))
	}
	if !meetings[0].Quarantined() {
		t.Error("a dateless meeting is not quarantined; the date gate would let it through")
	}
}

// Teams has already transcribed the meeting. Sending the recording to a paid
// provider as well would produce a second, differently-wrong transcript of one
// conversation, so only the transcript is canonical material.
func TestAssembleMakesTheTranscriptCanonical(t *testing.T) {
	words := []domain.Utterance{{Speaker: "Mara Fraser", Text: "The block responded.", End: 4 * time.Second}}

	meetings := domain.Assemble([]domain.Capture{
		capture("bb", recording, func(c *domain.Capture) { c.PairKey = "pair-1" }),
		capture("aa", func(c *domain.Capture) { c.PairKey = "pair-1"; c.Utterances = words }),
	}, nil, berlin)

	parts := meetings[0].Parts
	if parts[0].Kind != domain.KindTranscript || !parts[0].Canonical {
		t.Errorf("Parts[0] = %+v, want the canonical transcript first", parts[0])
	}
	if parts[1].Kind != domain.KindRecording || !parts[1].Canonical {
		t.Errorf("Parts[1] = %+v, want the recording canonical for its own kind", parts[1])
	}
	if len(meetings[0].Utterances) != 1 {
		t.Errorf("Utterances = %+v, want the transcript's words", meetings[0].Utterances)
	}
}

// The vault Markdown is a projection of this. A projection that reshuffles
// produces a diff every day for no reason.
func TestAssembleIsDeterministicRegardlessOfInputOrder(t *testing.T) {
	later := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	captures := []domain.Capture{
		capture("cc", at(later, domain.DatePrecisionDateTime)),
		capture("aa", func(c *domain.Capture) { c.PairKey = "pair-1" }),
		capture("bb", recording, func(c *domain.Capture) { c.PairKey = "pair-1" }),
	}
	reversed := []domain.Capture{captures[2], captures[1], captures[0]}

	forward, backward := domain.Assemble(captures, nil, berlin), domain.Assemble(reversed, nil, berlin)

	if len(forward) != len(backward) {
		t.Fatalf("got %d and %d meetings from the same captures", len(forward), len(backward))
	}
	for i := range forward {
		if forward[i].Date != backward[i].Date || firstHash(forward[i]) != firstHash(backward[i]) {
			t.Errorf("meeting %d differs by input order: %+v vs %+v", i, forward[i].Parts, backward[i].Parts)
		}
	}
	// Chronological, because that is the order a human reads a day's meetings.
	if forward[0].Date != "2026-08-04" || forward[1].Date != "2026-08-11" {
		t.Errorf("dates = %q, %q; want them in order", forward[0].Date, forward[1].Date)
	}
}

func firstHash(meeting domain.Meeting) string {
	if len(meeting.Parts) == 0 {
		return ""
	}
	return meeting.Parts[0].ContentHash
}

// A recording whose transcript has not landed says the transcript is expected.
func TestAvailabilityExpectsATranscriptBesideARecording(t *testing.T) {
	live := domain.Assemble([]domain.Capture{capture("bb", recording)}, nil, berlin)[0]

	if got := live.Availability(); got.Transcript != domain.HeldExpected || got.Recording != domain.HeldPresent {
		t.Errorf("live Availability() = %+v, want an expected transcript beside a present recording", got)
	}
}

func TestAvailabilityReportsBothKindsPresent(t *testing.T) {
	meeting := domain.Assemble([]domain.Capture{
		capture("aa", func(c *domain.Capture) { c.PairKey = "pair-1" }),
		capture("bb", recording, func(c *domain.Capture) { c.PairKey = "pair-1" }),
	}, nil, berlin)[0]

	if got := meeting.Availability(); got.Transcript != domain.HeldPresent || got.Recording != domain.HeldPresent {
		t.Errorf("Availability() = %+v, want both present", got)
	}
}

// A captured transcript with no turns is not the same fact as no transcript,
// and availability is what keeps them apart when utterances[] cannot.
func TestAvailabilityCallsAnEmptyTranscriptPresent(t *testing.T) {
	meeting := domain.Assemble([]domain.Capture{capture("aa")}, nil, berlin)[0]

	if len(meeting.Utterances) != 0 {
		t.Fatalf("Utterances = %+v, want the empty transcript this test is about", meeting.Utterances)
	}
	if got := meeting.Availability().Transcript; got != domain.HeldPresent {
		t.Errorf("Availability().Transcript = %q, want %q", got, domain.HeldPresent)
	}
}

func TestStatusIsTheVerdictOnTheMeeting(t *testing.T) {
	for _, test := range []struct {
		name     string
		captures []domain.Capture
		want     domain.Status
	}{
		{
			name:     "a transcript is everything the meeting is getting",
			captures: []domain.Capture{capture("aa")},
			want:     domain.StatusReady,
		},
		{
			name:     "a recording whose transcript may still land",
			captures: []domain.Capture{capture("bb", recording)},
			want:     domain.StatusNeedsTranscript,
		},
		{
			name:     "no date at all",
			captures: []domain.Capture{capture("dd", at(time.Time{}, domain.DatePrecisionDate))},
			want:     domain.StatusQuarantined,
		},
		{
			// Quarantine outranks the missing transcript: a meeting with no date
			// has nowhere to be filed, so what else it lacks does not yet matter.
			name: "no date and no transcript is quarantined, not needs-transcript",
			captures: []domain.Capture{
				capture("ee", recording, at(time.Time{}, domain.DatePrecisionDate)),
			},
			want: domain.StatusQuarantined,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := domain.Assemble(test.captures, nil, berlin)[0].Status(); got != test.want {
				t.Errorf("Status() = %q, want %q", got, test.want)
			}
		})
	}
}

// Assembly takes one source's word for each field. Which source that was is not
// recoverable from the winner, so it is recorded as the value is taken.
func TestAssembleRecordsWhichCaptureEachFieldRestsOn(t *testing.T) {
	roster := []domain.Participant{{DisplayName: "Mara Fraser"}}
	meetings := domain.Assemble([]domain.Capture{
		capture("bb", recording, func(c *domain.Capture) {
			c.PairKey = "pair-1"
			c.IntakeID = "019fda81-83cf-72d1-bd4a-f55b6715f8bb"
			c.SourceKind = "onedrive"
			c.Title = "Weekly sync"
			c.Participants = roster
		}),
		capture("aa", func(c *domain.Capture) {
			c.PairKey = "pair-1"
			c.IntakeID = "019fda81-83cf-72d1-bd4a-f55b6715f8aa"
			c.Utterances = []domain.Utterance{{Speaker: "Mara Fraser", Text: "The block responded."}}
		}),
	}, nil, berlin)

	rests := map[domain.EvidenceField]domain.Evidence{}
	for _, entry := range meetings[0].Evidence {
		rests[entry.Field] = entry
	}

	// The transcript sorts first and supplies the words; the recording is the
	// only capture that carried a title or a roster, so those are its.
	if got := rests[domain.EvidenceUtterances]; got.IntakeID != "019fda81-83cf-72d1-bd4a-f55b6715f8aa" || got.SourceKind != "teams" {
		t.Errorf("utterances rest on %+v, want the teams transcript", got)
	}
	for _, field := range []domain.EvidenceField{domain.EvidenceTitle, domain.EvidenceParticipants} {
		if got := rests[field]; got.IntakeID != "019fda81-83cf-72d1-bd4a-f55b6715f8bb" || got.SourceKind != "onedrive" {
			t.Errorf("%s rests on %+v, want the onedrive recording", field, got)
		}
	}
	// A field no capture supplied has no entry. An entry naming a capture that
	// supplied nothing would read as evidence for a value there is none of.
	if _, present := rests[domain.EvidenceSummary]; present {
		t.Errorf("Evidence = %+v, want no entry for a summary no source carried", meetings[0].Evidence)
	}
}

// The document is addressed by its own content hash, so an order that depends on
// which field happened to resolve first would give an unchanged meeting a new
// address and rewrite its note for nothing.
func TestAssembleWritesEvidenceInAFixedOrder(t *testing.T) {
	meeting := domain.Assemble([]domain.Capture{
		capture("aa", func(c *domain.Capture) {
			c.Title = "Weekly sync"
			c.Summary = "The block responded."
			c.SeriesKey = "series-1"
			c.SourceURL = "https://teams.example/1"
			c.Speakers = []string{"Mara Fraser"}
			c.Participants = []domain.Participant{{DisplayName: "Mara Fraser"}}
		}),
	}, nil, berlin)[0]

	seen := make([]domain.EvidenceField, 0, len(meeting.Evidence))
	for _, entry := range meeting.Evidence {
		seen = append(seen, entry.Field)
	}
	want := domain.EvidenceFields
	if len(seen) != len(want) {
		t.Fatalf("Evidence fields = %v, want every field this capture supplied: %v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("Evidence fields = %v, want %v", seen, want)
		}
	}
}

// The three name lists answer different questions and are allowed to disagree.
// Where they do, the disagreement is the fact.
func TestAttributionRecordsWhoSaidWhichName(t *testing.T) {
	meeting := domain.Assemble([]domain.Capture{
		capture("aa", func(c *domain.Capture) {
			c.Participants = []domain.Participant{{DisplayName: "Mara Fraser"}, {DisplayName: "Silent Attendee"}}
			c.Speakers = []string{"Mara Fraser"}
			c.Utterances = []domain.Utterance{
				{Speaker: "Mara Fraser", Text: "The block responded."},
				{Speaker: "Uninvited Guest", Text: "So did mine."},
				{Speaker: "  ", Text: "An unlabelled turn."},
			}
		}),
	}, nil, berlin)[0]

	want := []domain.Attribution{
		{Label: "Mara Fraser", InRoster: true, StatedAsSpeaker: true, SpokeInTranscript: true},
		{Label: "Silent Attendee", InRoster: true},
		{Label: "Uninvited Guest", SpokeInTranscript: true},
	}

	got := meeting.Attribution()
	if len(got) != len(want) {
		t.Fatalf("Attribution() = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Attribution()[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// What a meeting holds is read off its canonical parts alone, a recording
// named audio or video by its media type and plainly a recording where that
// says neither, and a kind it holds no part of is not listed: absent from
// Holdings is "not known to be held", never "known to be missing".
func TestHoldingsNameTheCanonicalPartsByWhatTheyAre(t *testing.T) {
	for _, tc := range []struct {
		name  string
		parts []domain.Part
		want  []domain.Holding
	}{
		{"nothing", nil, nil},
		{"a transcript and a video", []domain.Part{
			{Kind: domain.KindRecording, Canonical: true, MediaType: "video/mp4"},
			{Kind: domain.KindTranscript, Canonical: true, MediaType: "text/vtt"},
		}, []domain.Holding{domain.HoldingTranscript, domain.HoldingVideo}},
		{"audio", []domain.Part{{Kind: domain.KindRecording, Canonical: true, MediaType: "audio/mpeg"}}, []domain.Holding{domain.HoldingAudio}},
		{"a recording whose media type says neither", []domain.Part{{Kind: domain.KindRecording, Canonical: true}}, []domain.Holding{domain.HoldingRecording}},
		{"a retained second copy is not a second holding", []domain.Part{
			{Kind: domain.KindRecording, Canonical: true, MediaType: "video/mp4"},
			{Kind: domain.KindRecording, MediaType: "audio/mpeg"},
		}, []domain.Holding{domain.HoldingVideo}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := (domain.Meeting{Parts: tc.parts}).Holdings(); !slices.Equal(got, tc.want) {
				t.Errorf("Holdings() = %v, want %v", got, tc.want)
			}
		})
	}
}
