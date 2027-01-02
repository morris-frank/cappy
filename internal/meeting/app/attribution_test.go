package app

import (
	"reflect"
	"testing"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

func transcribed(meeting domain.Meeting) domain.Meeting {
	meeting.Parts = append(meeting.Parts, domain.Part{Kind: domain.KindTranscript, Canonical: true, IntakeID: "t1"})
	meeting.Evidence = append(meeting.Evidence,
		domain.Evidence{Field: domain.EvidenceParticipants, IntakeID: "c1", SourceKind: "teams"},
		domain.Evidence{Field: domain.EvidenceSpeakers, IntakeID: "t1", SourceKind: "teams"},
		domain.Evidence{Field: domain.EvidenceUtterances, IntakeID: "t1", SourceKind: "teams"})
	return meeting
}

func TestAttributionMatchesAPersonAcrossColumnsByHandleAlone(t *testing.T) {
	m := Attribution(transcribed(domain.Meeting{
		Participants: []domain.Participant{{DisplayName: "Ada Fenwick", Handle: "ada@acme.example"}, {DisplayName: "Ben", Handle: "ben@acme.example"}},
		Speakers:     []string{"ADA@acme.example"},
		Utterances:   []domain.Utterance{{Speaker: "ada@acme.example"}, {Speaker: "ada@acme.example"}},
	}))
	want := []AttributionPerson{
		{Handle: "ada@acme.example", Name: "Ada Fenwick", Invited: MarkYes, NamedAsSpeaker: MarkYes, Spoke: MarkYes},
		{Handle: "ben@acme.example", Name: "Ben", Invited: MarkYes, NamedAsSpeaker: MarkNo, Spoke: MarkNo},
	}
	if !reflect.DeepEqual(m.People, want) {
		t.Fatalf("people = %+v, want %+v", m.People, want)
	}
	if m.Invited != (AttributionColumn{SourceKind: "teams", IntakeID: "c1"}) || m.Spoke != (AttributionColumn{SourceKind: "teams", IntakeID: "t1"}) {
		t.Fatalf("columns rest on %+v and %+v", m.Invited, m.Spoke)
	}
}

// A Jamie list whose display names the transcript repeats (C2's shape).
func TestAttributionFoldsASpeakerIntoTheAttendeeOfTheSameName(t *testing.T) {
	m := Attribution(transcribed(domain.Meeting{
		Participants: []domain.Participant{{DisplayName: "Ada Fenwick", Handle: "ada@acme.example"}, {DisplayName: "Guest"}},
		Speakers:     []string{"ada  fenwick"},
		Utterances:   []domain.Utterance{{Speaker: "Ada Fenwick"}, {Speaker: "Ada Fenwick"}, {Speaker: "Guest"}},
	}))
	want := []AttributionPerson{
		{Handle: "ada@acme.example", Name: "Ada Fenwick", Invited: MarkYes, NamedAsSpeaker: MarkYes, Spoke: MarkYes, MatchedBy: domain.MatchedByName},
		{Name: "Guest", Invited: MarkYes, NamedAsSpeaker: MarkUnmatched, Spoke: MarkUnmatched},
		{Name: "Guest", Invited: MarkUnmatched, NamedAsSpeaker: MarkUnmatched, Spoke: MarkYes},
	}
	if !reflect.DeepEqual(m.People, want) {
		t.Fatalf("people = %+v, want %+v", m.People, want)
	}
}

// A Teams list of first-name addresses without display names against the
// transcript's full names (C1's shape); a silent attendee stays unmatched,
// and a name two attendees answer to stays a bare name.
func TestAttributionTakesASpeakerForTheOneAttendeeWhoseAddressSpellsThem(t *testing.T) {
	m := Attribution(transcribed(domain.Meeting{
		Participants: []domain.Participant{{Handle: "ada@acme.example"}, {Handle: "crispin@acme.example"}, {Handle: "ben@acme.example"}, {Handle: "ben.ode@example.org"}},
		Utterances:   []domain.Utterance{{Speaker: "Ada Fenwick"}, {Speaker: "Crispin Pollard"}, {Speaker: "Ben Ode"}},
	}))
	want := []AttributionPerson{
		{Handle: "ada@acme.example", Name: "Ada Fenwick", Invited: MarkYes, NamedAsSpeaker: MarkUnknown, Spoke: MarkYes, MatchedBy: domain.MatchedByAddress},
		{Handle: "crispin@acme.example", Name: "Crispin Pollard", Invited: MarkYes, NamedAsSpeaker: MarkUnknown, Spoke: MarkYes, MatchedBy: domain.MatchedByAddress},
		{Handle: "ben@acme.example", Invited: MarkYes, NamedAsSpeaker: MarkUnknown, Spoke: MarkUnmatched},
		{Handle: "ben.ode@example.org", Invited: MarkYes, NamedAsSpeaker: MarkUnknown, Spoke: MarkUnmatched},
		{Name: "Ben Ode", Invited: MarkUnmatched, NamedAsSpeaker: MarkUnknown, Spoke: MarkYes},
	}
	if !reflect.DeepEqual(m.People, want) {
		t.Fatalf("people = %+v, want %+v", m.People, want)
	}
}

func TestAttributionWithoutATranscriptLeavesBothSpeakerColumnsUnknown(t *testing.T) {
	m := Attribution(domain.Meeting{
		Participants: []domain.Participant{{DisplayName: "Ada Fenwick", Handle: "ada@acme.example"}},
		Speakers:     []string{"ada@acme.example"},
		Parts:        []domain.Part{{Kind: domain.KindRecording, Canonical: true}},
	})
	want := []AttributionPerson{{Handle: "ada@acme.example", Name: "Ada Fenwick", Invited: MarkYes, NamedAsSpeaker: MarkUnknown, Spoke: MarkUnknown}}
	if !reflect.DeepEqual(m.People, want) {
		t.Fatalf("people = %+v, want %+v", m.People, want)
	}
	if m.NamedAsSpeaker.Unknown != "no transcript is held" || m.Spoke.Unknown != "no transcript is held" {
		t.Fatalf("speaker columns = %+v, %+v", m.NamedAsSpeaker, m.Spoke)
	}
}

func TestAttributionIsNilWhereNoListNamesAnybody(t *testing.T) {
	if m := Attribution(transcribed(domain.Meeting{})); m != nil {
		t.Fatalf("matrix = %+v, want none", m)
	}
}

func TestAttributionGivesASpeakerNoListNamesARowOfTheirOwn(t *testing.T) {
	m := Attribution(transcribed(domain.Meeting{
		Speakers:   []string{"carol@acme.example", "Dee"},
		Utterances: []domain.Utterance{{Speaker: "Carol@acme.example"}, {Speaker: "Dee"}, {Speaker: "Dee"}},
	}))
	want := []AttributionPerson{
		{Handle: "carol@acme.example", Invited: MarkUnknown, NamedAsSpeaker: MarkYes, Spoke: MarkYes},
		{Name: "Dee", Invited: MarkUnknown, NamedAsSpeaker: MarkYes, Spoke: MarkUnmatched},
		{Name: "Dee", Invited: MarkUnknown, NamedAsSpeaker: MarkUnmatched, Spoke: MarkYes},
	}
	if !reflect.DeepEqual(m.People, want) {
		t.Fatalf("people = %+v, want %+v", m.People, want)
	}
	if m.Invited.Unknown != "no source stated an attendee list" || m.NamedAsSpeaker != (AttributionColumn{SourceKind: "teams", IntakeID: "t1"}) {
		t.Fatalf("columns = %+v, %+v", m.Invited, m.NamedAsSpeaker)
	}
}

// A diariser's placeholders ("Speaker 0", "SPEAKER_02", Unknown) are speakers
// nobody named: counted, never a person of their own, in any column.
func TestAttributionCountsPlaceholderSpeakersAsUnnamed(t *testing.T) {
	m := Attribution(transcribed(domain.Meeting{
		Participants: []domain.Participant{{DisplayName: "Ada Fenwick", Handle: "ada@acme.example"}, {DisplayName: "Speaker 0"}, {DisplayName: "SPEAKER_02"}},
		Utterances:   []domain.Utterance{{Speaker: "Ada Fenwick"}, {Speaker: "Speaker 0"}, {Speaker: "SPEAKER_02"}, {Speaker: "Speaker -1"}, {Speaker: "Unknown"}, {Speaker: "Speaker 0"}},
	}))
	want := []AttributionPerson{{Handle: "ada@acme.example", Name: "Ada Fenwick", Invited: MarkYes, NamedAsSpeaker: MarkUnknown, Spoke: MarkYes, MatchedBy: domain.MatchedByName}}
	if !reflect.DeepEqual(m.People, want) || m.Unnamed != 4 {
		t.Fatalf("people = %+v, unnamed %d; want %+v, 4", m.People, m.Unnamed, want)
	}
}

// A meeting summary filed as a markdown transcript, read before plaintext
// knew its lead-ins: they are no people, though its named speakers are.
func TestAttributionReadsNoPeopleFromAMarkdownSummarysLeadIns(t *testing.T) {
	meeting := transcribed(domain.Meeting{
		Participants: []domain.Participant{{DisplayName: "Ada reinforced"}, {DisplayName: "Ben"}},
		Utterances:   []domain.Utterance{{Speaker: "Ada reinforced"}, {Speaker: "Ben's framing"}, {Speaker: "Ben"}},
	})
	meeting.Parts[0].MediaType = "text/markdown"
	m := Attribution(meeting)
	if m == nil {
		t.Fatal("no matrix")
	}
	for _, p := range m.People {
		if p.Name != "Ben" {
			t.Fatalf("people = %+v, want Ben alone", m.People)
		}
	}
}

func TestAttributionTakesAnInferredLabelForItsAttendeeAndSaysSo(t *testing.T) {
	m := Attribution(transcribed(domain.Meeting{
		Participants:      []domain.Participant{{DisplayName: "Ada Fenwick", Handle: "ada@acme.example"}},
		Utterances:        []domain.Utterance{{Speaker: "Speaker 0"}, {Speaker: "Speaker 1"}},
		SpeakerInferences: []domain.SpeakerInference{{Label: "Speaker 0", Name: "Ada Fenwick", Handle: "ada@acme.example", Rule: domain.InferredBySelfIntroduction}},
	}))
	want := []AttributionPerson{
		{Handle: "ada@acme.example", Name: "Ada Fenwick", Invited: MarkYes, NamedAsSpeaker: MarkUnknown, Spoke: MarkYes, MatchedBy: domain.MatchedByInference},
	}
	if !reflect.DeepEqual(m.People, want) || m.Unnamed != 1 {
		t.Fatalf("people = %+v, unnamed %d; want %+v, 1", m.People, m.Unnamed, want)
	}
}
