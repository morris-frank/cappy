package main

import (
	"reflect"
	"testing"
	"time"

	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

func TestMeetingMetadataIsFilledFromItsIndexRow(t *testing.T) {
	row := meetingdomain.IndexRow{MeetingHash: "sha256:m", Meeting: meetingdomain.Meeting{
		Date:       "2026-10-01",
		DateSource: meetingdomain.DateSourceFilenameParsed,
		Sources:    []string{"teams", "slack"},
		Participants: []meetingdomain.Participant{
			{DisplayName: "Ada", Handle: "ada@acme.example"},
			{DisplayName: "A guest"},
		},
		Parts:    []meetingdomain.Part{{ContentHash: "sha256:p"}},
		Evidence: []meetingdomain.Evidence{{Field: meetingdomain.EvidenceSummary, SourceKind: "granular"}},
	}}
	want := &corpusapp.Metadata{
		Date: "2026-10-01", DateSource: "filename-parsed", DateClaim: provenance.Derived,
		NeedsTranscript: true,
		Participants:    []string{"ada@acme.example"},
		Sources:         []string{"teams", "slack"},
		Claim:           provenance.Derived,
		SummaryBy:       "granular",
		Inputs:          []string{"sha256:p"},
		Attribution:     meetingapp.Attribution(row.Meeting),
	}
	if got := meetingMetadata(row, nil); !reflect.DeepEqual(got, want) {
		t.Errorf("metadata = %+v, want %+v", got, want)
	}
	row.Meeting.Date, row.Meeting.DateSource = "2026-10-02", meetingdomain.DateSourceProvided
	if got := meetingMetadata(row, nil).DateClaim; got != provenance.Measured {
		t.Errorf("a source-provided date is %q, want measured", got)
	}
	row.Meeting.OccurredAt = time.Date(2026, 10, 2, 9, 30, 0, 0, time.UTC)
	if got := meetingMetadata(row, nil).Time; got != "11:30" {
		t.Errorf("a meeting at 09:30 UTC is at %q, want 11:30 in the operator's zone", got)
	}
	row.Meeting.DatePrecision = meetingdomain.DatePrecisionApproximate
	if got := meetingMetadata(row, nil).Clock(); got != "~11:30" {
		t.Errorf("an approximate start reads %q, want ~11:30", got)
	}
}

// A filer's naming is drawn only where no source stated an attendee list:
// a keyless filing alone carries it, and once joined to its Teams call the
// call's attendees are the meeting's, the naming left out.
func TestMeetingMetadataDrawsAFilersNamingOnlyWhereNoSourceListedAttendees(t *testing.T) {
	named := map[string]meetingapp.Filing{"sha256:filed": {Named: meetingapp.FilerNamed{People: []string{"Robin Ames"}, Claim: meetingapp.FilerAsserted}}}
	row := meetingdomain.IndexRow{MeetingHash: "sha256:m", Meeting: meetingdomain.Meeting{
		Parts: []meetingdomain.Part{{Kind: meetingdomain.KindTranscript, ContentHash: "sha256:filed", Canonical: true}},
	}}
	meta := meetingMetadata(row, named)
	if meta.Named == nil || !reflect.DeepEqual(*meta.Named, named["sha256:filed"].Named) || len(meta.Participants) != 0 {
		t.Errorf("a keyless filing's metadata = %+v, want the filer's naming and no attendees", meta)
	}
	if entry := (corpusapp.Document{Metadata: meta}).Entry(); entry.Named != 1 || len(entry.Participants) != 0 {
		t.Errorf("its listing = %+v, want one named and no attendees", entry)
	}

	row.Meeting.Parts = append(row.Meeting.Parts, meetingdomain.Part{Kind: meetingdomain.KindRecording, ContentHash: "sha256:call", Canonical: true})
	row.Meeting.Participants = []meetingdomain.Participant{{DisplayName: "Robin Ames", Handle: "robin@acme.example"}}
	if meta := meetingMetadata(row, named); meta.Named != nil || !reflect.DeepEqual(meta.Participants, []string{"robin@acme.example"}) {
		t.Errorf("joined to its call = %+v, want the call's attendees and no naming", meta)
	}
}

// A filing's recorded origin is its meeting's source label however the
// meeting was assembled: joined to its Teams call, the meeting keeps the
// call's source and its own beside granular, and a listing narrows by each.
func TestMeetingMetadataKeepsAJoinedFilingsOriginBesideItsSources(t *testing.T) {
	filed := map[string]meetingapp.Filing{"sha256:filed": {Origin: meetingapp.OriginGranular}}
	row := meetingdomain.IndexRow{MeetingHash: "sha256:m", Meeting: meetingdomain.Meeting{
		Sources:      []string{"local-file", "teams"},
		Participants: []meetingdomain.Participant{{DisplayName: "Robin Ames", Handle: "robin@acme.example"}},
		Parts: []meetingdomain.Part{
			{Kind: meetingdomain.KindTranscript, ContentHash: "sha256:call", Canonical: true},
			{Kind: meetingdomain.KindTranscript, ContentHash: "sha256:filed"},
		},
	}}
	meta := meetingMetadata(row, filed)
	if meta.Origin != "granular" || !reflect.DeepEqual(meta.Sources, []string{"local-file", "teams"}) || meta.Named != nil {
		t.Errorf("a joined Granular filing's metadata = %+v, want granular beside both sources and no naming", meta)
	}
	entry := (corpusapp.Document{Source: "local-file", Metadata: meta}).Entry()
	if got := entry.SourceLabels(); !reflect.DeepEqual(got, []string{"local-file", "teams", "granular"}) {
		t.Errorf("its listing's source labels = %v, want each source and granular", got)
	}
	if meta := meetingMetadata(row, nil); meta.Origin != "" {
		t.Errorf("a meeting no filer recorded an origin for draws %q", meta.Origin)
	}
}

// The index carries what each meeting holds, so the calendar draws it from
// the listing alone.
func TestMeetingMetadataSaysWhatTheMeetingHolds(t *testing.T) {
	row := meetingdomain.IndexRow{MeetingHash: "sha256:m", Meeting: meetingdomain.Meeting{
		Date: "2026-10-01", Sources: []string{"teams"},
		Parts: []meetingdomain.Part{
			{Kind: meetingdomain.KindTranscript, Canonical: true, ContentHash: "sha256:t", MediaType: "text/vtt"},
			{Kind: meetingdomain.KindRecording, Canonical: true, ContentHash: "sha256:r", MediaType: "video/mp4"},
		},
	}}
	if got := meetingMetadata(row, nil).Holds; !reflect.DeepEqual(got, []string{"transcript", "video"}) {
		t.Errorf("holds = %v, want [transcript video]", got)
	}
}
