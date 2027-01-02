package contract_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	gen "github.com/morris-frank/cappy/internal/gen/contract/meeting"
	"github.com/morris-frank/cappy/internal/meeting/contract"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

func meeting() domain.Meeting {
	return domain.Meeting{
		Date:          "2026-08-04",
		OccurredAt:    time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC),
		DateSource:    domain.DateSourceProvided,
		DatePrecision: domain.DatePrecisionDateTime,
		Title:         "Soil trial interpretation",
		Sources:       []string{"teams"},
		Participants: []domain.Participant{
			{DisplayName: "Mara Fraser", Handle: "fraser@acme.test", Role: "organizer"},
			{DisplayName: "Tess Vos", Role: "attendee"},
		},
		Parts: []domain.Part{{
			Kind:        domain.KindTranscript,
			Canonical:   true,
			IntakeID:    "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
			ContentHash: "sha256:" + zeros(64),
			MediaType:   "text/vtt",
		}},
		SourceURL:  "https://teams.microsoft.example/l/meetup-join/x",
		SeriesKey:  "meeting-series",
		Utterances: []domain.Utterance{{Speaker: "Mara Fraser", Text: "The block responded.", Timed: true, Start: time.Second, End: 4 * time.Second}},
	}
}

func zeros(n int) string {
	out := make([]byte, n)
	for i := range out {
		out[i] = '0'
	}
	return string(out)
}

// One writer and one reader, and what one writes the other reads back
// unchanged.
func TestRoundTrip(t *testing.T) {
	original := meeting()

	encoded, err := json.Marshal(contract.ToDocument(original))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var document gen.MeetingDocument
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatalf("unmarshal: %v; document = %s", err, encoded)
	}
	roundTripped, err := contract.FromDocument(document)
	if err != nil {
		t.Fatalf("FromDocument() error = %v, want nil", err)
	}

	if !roundTripped.OccurredAt.Equal(original.OccurredAt) {
		t.Errorf("OccurredAt = %v, want %v", roundTripped.OccurredAt, original.OccurredAt)
	}
	if roundTripped.Date != original.Date {
		t.Errorf("Date = %q, want %q", roundTripped.Date, original.Date)
	}
	if roundTripped.Title != original.Title || roundTripped.SeriesKey != original.SeriesKey {
		t.Errorf("metadata lost: %+v", roundTripped)
	}
	if len(roundTripped.Utterances) != 1 || roundTripped.Utterances[0].End != 4*time.Second {
		t.Errorf("Utterances = %+v, want the timings preserved", roundTripped.Utterances)
	}
	// The second participant has no handle. An absent optional must survive as
	// empty, not as a nil dereference or an empty-string claim.
	if roundTripped.Participants[1].Handle != "" {
		t.Errorf("Participants[1].Handle = %q, want empty", roundTripped.Participants[1].Handle)
	}
}

// A quarantined meeting is one with no date at all. It must encode as null
// rather than as a zero date, which would claim the year 1.
func TestToDocumentWritesNullForAQuarantinedMeeting(t *testing.T) {
	quarantined := meeting()
	quarantined.Date, quarantined.OccurredAt = "", time.Time{}

	encoded, err := json.Marshal(contract.ToDocument(quarantined))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if decoded["date"] != nil || decoded["occurredAt"] != nil {
		t.Errorf("date = %v, occurredAt = %v; want both null", decoded["date"], decoded["occurredAt"])
	}
}

// An absent title is null, not "". The empty string would read as a meeting
// somebody deliberately named nothing.
func TestToDocumentDistinguishesAbsentFromEmpty(t *testing.T) {
	untitled := meeting()
	untitled.Title, untitled.SourceURL, untitled.SeriesKey = "", "", ""

	encoded, err := json.Marshal(contract.ToDocument(untitled))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, field := range []string{"title", "sourceUrl", "seriesKey"} {
		if value, present := decoded[field]; !present || value != nil {
			t.Errorf("%s = %v (present %v), want null", field, value, present)
		}
	}
}

// A transcript with no timing writes null, not zero. Zero is a measurement, and
// a reader that cannot tell it from the absence of one will eventually average
// the two.
func TestToDocumentWritesNullTimingForAnUntimedTurn(t *testing.T) {
	untimed := meeting()
	untimed.Utterances = []domain.Utterance{{Speaker: "Unknown", Text: "The block responded."}}

	encoded, err := json.Marshal(contract.ToDocument(untimed))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded struct {
		Utterances []map[string]any `json:"utterances"`
	}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(decoded.Utterances) != 1 {
		t.Fatalf("utterances = %v, want one", decoded.Utterances)
	}
	for _, field := range []string{"startMs", "endMs"} {
		if value, present := decoded.Utterances[0][field]; !present || value != nil {
			t.Errorf("%s = %v (present %v), want null", field, value, present)
		}
	}

	var document gen.MeetingDocument
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatalf("unmarshal document: %v; document = %s", err, encoded)
	}
	back, err := contract.FromDocument(document)
	if err != nil {
		t.Fatalf("FromDocument() error = %v, want nil", err)
	}
	if back.Utterances[0].Timed {
		t.Errorf("Utterances[0] = %+v, want it read back as untimed", back.Utterances[0])
	}
}

// The two fields the one-off legacy import produced, and the only two things
// that ever will. A source's summary is not one cappy wrote, and a source's
// speaker list is not the speakers in utterances[] — both have to survive the
// round trip verbatim or the distinction is lost the first time a document is
// re-read.
func TestRoundTripCarriesTheSourcesSummaryAndSpeakers(t *testing.T) {
	imported := meeting()
	imported.Summary = "The inoculant response tracks phosphorus."
	imported.Speakers = []string{"Unknown", "Mara Fraser"}

	encoded, err := json.Marshal(contract.ToDocument(imported))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var document gen.MeetingDocument
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatalf("unmarshal: %v; document = %s", err, encoded)
	}
	back, err := contract.FromDocument(document)
	if err != nil {
		t.Fatalf("FromDocument() error = %v, want nil", err)
	}

	if back.Summary != imported.Summary {
		t.Errorf("Summary = %q, want %q", back.Summary, imported.Summary)
	}
	if len(back.Speakers) != 2 || back.Speakers[0] != "Unknown" || back.Speakers[1] != "Mara Fraser" {
		t.Errorf("Speakers = %v, want them verbatim and in order", back.Speakers)
	}
}

// A meeting no source summarised writes null rather than "": an empty string
// reads as a source that was asked and answered with nothing.
func TestToDocumentWritesNullForAnAbsentSummary(t *testing.T) {
	encoded, err := json.Marshal(contract.ToDocument(meeting()))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if value, present := decoded["summary"]; !present || value != nil {
		t.Errorf("summary = %v (present %v), want null", value, present)
	}
}

func TestFromDocumentRefusesAnUnknownSchemaVersion(t *testing.T) {
	document := contract.ToDocument(meeting())
	document.SchemaVersion = contract.SchemaVersion + 1

	if _, err := contract.FromDocument(document); err == nil {
		t.Error("FromDocument() error = nil, want a refusal to guess at a future document")
	}
}

// The derived three are written into the document and not read back out of it.
// Materialising them is deliberate: the document is read by things that are not
// this binary, and re-deriving "is this waiting for a transcript" from parts[]
// and sources[] would make every such reader reimplement domain rules it cannot
// see. What keeps the copy honest is that a document round-tripped through the
// domain has to come out saying exactly what it said going in.
func TestRoundTripRederivesTheDerivedFields(t *testing.T) {
	original := contract.ToDocument(meeting())

	back, err := contract.FromDocument(original)
	if err != nil {
		t.Fatalf("FromDocument() error = %v, want nil", err)
	}
	again := contract.ToDocument(back)

	if again.Status != original.Status {
		t.Errorf("Status = %q, want %q", again.Status, original.Status)
	}
	if again.Availability != original.Availability {
		t.Errorf("Availability = %+v, want %+v", again.Availability, original.Availability)
	}
	if len(again.Attribution) != len(original.Attribution) {
		t.Fatalf("Attribution = %+v, want %+v", again.Attribution, original.Attribution)
	}
	for i := range original.Attribution {
		if again.Attribution[i] != original.Attribution[i] {
			t.Errorf("Attribution[%d] = %+v, want %+v", i, again.Attribution[i], original.Attribution[i])
		}
	}
}

// Evidence is the one of the four that is not a function of the meeting: it is a
// function of the captures, and the document is all that is left of those. So it
// is the one that has to survive the round trip rather than be recomputed.
func TestRoundTripCarriesEvidence(t *testing.T) {
	original := meeting()
	original.Evidence = []domain.Evidence{
		{Field: domain.EvidenceDate, IntakeID: "019fda81-83cf-72d1-bd4a-f55b6715f8ae", SourceKind: "teams"},
		{Field: domain.EvidenceTitle, IntakeID: "019fda81-83cf-72d1-bd4a-f55b6715f8bb", SourceKind: "onedrive"},
	}

	back, err := contract.FromDocument(contract.ToDocument(original))
	if err != nil {
		t.Fatalf("FromDocument() error = %v, want nil", err)
	}

	if len(back.Evidence) != len(original.Evidence) {
		t.Fatalf("Evidence = %+v, want %+v", back.Evidence, original.Evidence)
	}
	for i := range original.Evidence {
		if back.Evidence[i] != original.Evidence[i] {
			t.Errorf("Evidence[%d] = %+v, want %+v", i, back.Evidence[i], original.Evidence[i])
		}
	}
}

// A v1 document reads. This test used to assert the opposite — that a v1
// document "is not readable by this build" — on the grounds that it would come
// back with three derived fields it never carried. It does not: status,
// availability and attribution are re-derived from the meeting and never read
// back, and the only fields a v1 document lacks are evidence[] and overrides[],
// which come back empty because they were never recorded. What reversed the
// decision is the corpus (Q35): the store holds hundreds of v1 documents whose
// producer has been deleted, so a reader that refused them would look at the
// meeting corpus and see almost none of it.
func TestFromDocumentReadsThePreviousSchemaVersion(t *testing.T) {
	document := contract.ToDocument(meeting())
	document.SchemaVersion = 1
	document.Evidence, document.Overrides = nil, nil

	read, err := contract.FromDocument(document)
	if err != nil {
		t.Fatalf("FromDocument() error = %v, want a v1 document to read", err)
	}
	if len(read.Evidence) != 0 || len(read.Overrides) != 0 {
		t.Errorf("Evidence = %+v, Overrides = %+v; want both empty on a v1 document",
			read.Evidence, read.Overrides)
	}
	// Derived rather than read back, so a v1 document still knows what it is.
	if read.Status() != domain.StatusReady {
		t.Errorf("Status() = %q, want the verdict derived from the parts", read.Status())
	}
}

// A version this build has never written is refused, which is the half of the
// old test that still holds: reading a v3 document as a v2 one would be
// guessing at what changed.
func TestFromDocumentRefusesAVersionItHasNotSeen(t *testing.T) {
	for _, version := range []int{0, contract.SchemaVersion + 1} {
		document := contract.ToDocument(meeting())
		document.SchemaVersion = version

		if _, err := contract.FromDocument(document); err == nil {
			t.Errorf("FromDocument() error = nil for version %d, want a refusal", version)
		}
	}
}

// The document has to be the schema's own shape, because the schema is what a
// reader that is not cappy reads it through.
func TestToDocumentWritesTheDerivedFields(t *testing.T) {
	subject := meeting()
	subject.Speakers = []string{"Mara Fraser"}

	encoded, err := json.Marshal(contract.ToDocument(subject))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if decoded["status"] != string(domain.StatusReady) {
		t.Errorf("status = %v, want %q", decoded["status"], domain.StatusReady)
	}
	availability, _ := decoded["availability"].(map[string]any)
	if availability["transcript"] != string(domain.HeldPresent) {
		t.Errorf("availability.transcript = %v, want %q", availability["transcript"], domain.HeldPresent)
	}
	// A meeting assembled from a transcript alone has no recording, and this one
	// is not frozen, so the recording is a gap rather than an ending.
	if availability["recording"] != string(domain.HeldExpected) {
		t.Errorf("availability.recording = %v, want %q", availability["recording"], domain.HeldExpected)
	}
	rows, _ := decoded["attribution"].([]any)
	if len(rows) != 2 {
		t.Fatalf("attribution = %v, want one row per distinct name", decoded["attribution"])
	}
	// Empty rather than absent: an empty array is "nothing resolved from a single
	// capture", and the key going missing would be a document the schema refuses.
	if _, present := decoded["evidence"]; !present {
		t.Errorf("evidence missing; document = %s", encoded)
	}
}

func TestRoundTripCarriesTheOverridesThatShapedTheDocument(t *testing.T) {
	original := meeting()
	original.Overrides = []domain.AppliedOverride{
		{Hash: "sha256:" + zeros(63) + "1", Kind: domain.OverrideLink, Reason: "one call, two organizers' drives"},
		{Hash: "sha256:" + zeros(63) + "2", Kind: domain.OverridePrefer, Reason: "the second transcript is the complete one"},
	}

	back, err := contract.FromDocument(contract.ToDocument(original))
	if err != nil {
		t.Fatalf("FromDocument() error = %v, want nil", err)
	}

	if len(back.Overrides) != len(original.Overrides) {
		t.Fatalf("Overrides = %+v, want %+v", back.Overrides, original.Overrides)
	}
	for i := range original.Overrides {
		if back.Overrides[i] != original.Overrides[i] {
			t.Errorf("Overrides[%d] = %+v, want %+v", i, back.Overrides[i], original.Overrides[i])
		}
	}
}

// The reason travels with the document rather than only living in the override
// record, because it is what tells a reader six months later that a human
// shaped this and why. A hash alone would send them looking for a file.
func TestToDocumentWritesAnOverridesArray(t *testing.T) {
	subject := meeting()
	subject.Overrides = []domain.AppliedOverride{
		{Hash: "sha256:" + zeros(63) + "1", Kind: domain.OverrideSeparate, Reason: "the callId was reused"},
	}

	encoded, err := json.Marshal(contract.ToDocument(subject))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	overrides, _ := document["overrides"].([]any)
	if len(overrides) != 1 {
		t.Fatalf("overrides = %v, want one entry", document["overrides"])
	}
	row, _ := overrides[0].(map[string]any)
	for key, want := range map[string]any{
		"overrideHash": "sha256:" + zeros(63) + "1",
		"kind":         "separate",
		"reason":       "the callId was reused",
	} {
		if row[key] != want {
			t.Errorf("overrides[0].%s = %v, want %v", key, row[key], want)
		}
	}
}

// A correction recorded without a reason carries no reason key at all, and
// reads back as none: an empty string would fail the schema's minLength.
func TestAnOverrideWithoutAReasonWritesNoReasonKey(t *testing.T) {
	subject := meeting()
	subject.Overrides = []domain.AppliedOverride{{Hash: "sha256:" + zeros(63) + "1", Kind: domain.OverrideLink}}

	encoded, err := json.Marshal(contract.ToDocument(subject))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(encoded), `"reason"`) {
		t.Errorf("document = %s, want no reason key", encoded)
	}
	var back gen.MeetingDocument
	if err := json.Unmarshal(encoded, &back); err != nil {
		t.Fatalf("the document fails its own schema: %v", err)
	}
	read, err := contract.FromDocument(back)
	if err != nil {
		t.Fatalf("FromDocument: %v", err)
	}
	if got := read.Overrides; len(got) != 1 || got[0].Reason != "" {
		t.Errorf("read back = %+v, want one override with no reason", got)
	}
}

// A meeting nobody has corrected — nearly all of them — carries the field as an
// empty array rather than omitting it, because the schema requires it and a
// reader that has to tell absent from empty has one less thing to guess at.
func TestToDocumentWritesAnEmptyOverridesArrayForAnUncorrectedMeeting(t *testing.T) {
	encoded, err := json.Marshal(contract.ToDocument(meeting()))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	overrides, ok := document["overrides"].([]any)
	if !ok || len(overrides) != 0 {
		t.Fatalf("overrides = %v, want an empty array", document["overrides"])
	}
}

// The document does not hold a meeting's identities, and a meeting read back
// without any has one note name to take and loses it to any other meeting of
// the same date and title. Its content hashes still determine the hash
// tokens assembly gave it, which is every identity a note written from the
// document records.
func TestFromDocumentRecoversTheIdentitiesItsBytesDetermine(t *testing.T) {
	assembled := domain.Assemble([]domain.Capture{{
		IntakeID:    "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		SourceKind:  "teams",
		Kind:        domain.KindTranscript,
		ContentHash: "sha256:" + zeros(64),
		MediaType:   "text/vtt",
		OccurredAt:  time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC),
	}}, nil, time.UTC)[0]

	back, err := contract.FromDocument(contract.ToDocument(assembled))
	if err != nil {
		t.Fatalf("FromDocument() error = %v, want nil", err)
	}
	if !slices.Equal(back.Identities, assembled.Identities) || len(back.Identities) != 1 {
		t.Errorf("Identities = %v, want the assembled %v", back.Identities, assembled.Identities)
	}
}

// A meeting is derived from its parts' bytes, and its document says so — and
// says nothing about which build or pass assembled it, because the document's
// bytes are its address.
func TestToDocumentWritesTheMeetingsProvenance(t *testing.T) {
	subject := meeting()
	twin := subject.Parts[0]
	twin.Canonical, twin.IntakeID = false, "019fda81-83cf-72d1-bd4a-f55b6715f8af"
	subject.Parts = append(subject.Parts, twin)

	got := contract.ToDocument(subject).Provenance
	if got == nil {
		t.Fatal("Provenance = nil, want the meeting's block")
	}
	if got.Claim != gen.ProvenanceClaimDerived {
		t.Errorf("Claim = %q, want derived", got.Claim)
	}
	if want := []gen.ContentHash{gen.ContentHash(subject.Parts[0].ContentHash)}; !slices.Equal(got.Inputs, want) {
		t.Errorf("Inputs = %v, want each part's bytes once: %v", got.Inputs, want)
	}
	if got.Tool != nil || got.Version != nil || got.RunId != nil || got.Model != nil {
		t.Errorf("Provenance = %+v, want nothing that moves with the build or the pass", got)
	}
}

// The compatibility note, held against real records: a document written
// before provenance arrived reads unchanged, and re-encoding it writes exactly
// the block the fixture beside it carries — which is that record, copied, with
// what this release adds.
func TestARealRecordWithoutProvenanceReadsAndGainsIt(t *testing.T) {
	without := readFixture(t, "adopt", "bucket")
	with := readFixture(t, "provenance")

	stored, err := contract.Decode(documentHashOf(t, "adopt", "bucket"), without)
	if err != nil {
		t.Fatalf("Decode() of a record without provenance: %v", err)
	}
	if _, err := contract.Decode(documentHashOf(t, "provenance"), with); err != nil {
		t.Fatalf("Decode() of a record with provenance: %v", err)
	}
	var fixture struct{ Provenance json.RawMessage }
	if err := json.Unmarshal(with, &fixture); err != nil {
		t.Fatal(err)
	}
	reencoded, err := json.MarshalIndent(contract.ToDocument(stored.Meeting).Provenance, "  ", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(reencoded, fixture.Provenance) {
		t.Errorf("re-encoding the old record wrote provenance\n%s\nwant the fixture's\n%s", reencoded, fixture.Provenance)
	}
}

func fixtureFile(t *testing.T, dir ...string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(append(append([]string{"..", "..", "..", "testdata", "meeting"}, dir...), "*.meeting.json")...))
	if err != nil || len(matches) != 1 {
		t.Fatalf("fixture under %v: %v, %v", dir, matches, err)
	}
	return matches[0]
}

func readFixture(t *testing.T, dir ...string) []byte {
	t.Helper()
	data, err := os.ReadFile(fixtureFile(t, dir...))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func documentHashOf(t *testing.T, dir ...string) string {
	t.Helper()
	name := filepath.Base(fixtureFile(t, dir...))
	return "sha256:" + name[:len(name)-len(".meeting.json")]
}

// Real records name what they hold: a Teams call with its transcript and
// recording, and a recording whose transcript has not arrived.
func TestRealRecordsNameWhatTheyHold(t *testing.T) {
	for _, tc := range []struct {
		dir  []string
		want []domain.Holding
	}{
		{[]string{"provenance"}, []domain.Holding{domain.HoldingVideo}},
	} {
		stored, err := contract.Decode(documentHashOf(t, tc.dir...), readFixture(t, tc.dir...))
		if err != nil {
			t.Fatal(err)
		}
		if got := stored.Meeting.Holdings(); !slices.Equal(got, tc.want) {
			t.Errorf("%v holds %v, want %v", tc.dir, got, tc.want)
		}
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "meeting", "one-name", "7b84164b.meeting.json"))
	if err != nil {
		t.Fatal(err)
	}
	stored, err := contract.Decode("sha256:7b84164b", data)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := stored.Meeting.Holdings(), []domain.Holding{domain.HoldingTranscript, domain.HoldingVideo}; !slices.Equal(got, want) {
		t.Errorf("a Teams call with its transcript holds %v, want %v", got, want)
	}
}

// Every section populated, through the bytes and back: what ToDocument writes,
// FromDocument reads into the same meeting, and that meeting writes the same
// bytes again. The section mappers are pairs, and this is what holds each pair
// to its twin.
func TestRoundTripOfAMeetingWithEverySectionPopulated(t *testing.T) {
	original := meeting()
	original.Summary = "The inoculant response tracks phosphorus."
	original.Speakers = []string{"Unknown", "Mara Fraser"}
	original.Sources = []string{"teams", "onedrive"}
	original.Parts = append(original.Parts, domain.Part{
		Kind:        domain.KindRecording,
		IntakeID:    "019fda81-83cf-72d1-bd4a-f55b6715f8bb",
		ContentHash: "sha256:" + zeros(63) + "1",
		MediaType:   "video/mp4",
	})
	original.Identities = domain.RecoveredIdentities(original.Parts)
	original.Utterances = append(original.Utterances, domain.Utterance{Speaker: "Tess Vos", Text: "Untimed."})
	original.Evidence = []domain.Evidence{
		{Field: domain.EvidenceDate, IntakeID: "019fda81-83cf-72d1-bd4a-f55b6715f8ae", SourceKind: "teams"},
		{Field: domain.EvidenceTitle, IntakeID: "019fda81-83cf-72d1-bd4a-f55b6715f8bb", SourceKind: "onedrive"},
	}
	original.Overrides = []domain.AppliedOverride{
		{Hash: "sha256:" + zeros(63) + "2", Kind: domain.OverrideLink, Reason: "one call, two organizers' drives"},
	}
	original.SpeakerInferences = []domain.SpeakerInference{
		{Label: "Speaker 0", Name: "Tess Vos", Handle: "tess@example.org", Rule: domain.InferredBySelfIntroduction, Evidence: []string{"turn:0"}, Confidence: 1},
	}

	encoded, err := json.Marshal(contract.ToDocument(original))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var document gen.MeetingDocument
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatalf("unmarshal: %v; document = %s", err, encoded)
	}
	back, err := contract.FromDocument(document)
	if err != nil {
		t.Fatalf("FromDocument() error = %v, want nil", err)
	}
	if !reflect.DeepEqual(back, original) {
		t.Errorf("round trip changed the meeting\n got %+v\nwant %+v", back, original)
	}
	reencoded, err := json.Marshal(contract.ToDocument(back))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !bytes.Equal(reencoded, encoded) {
		t.Errorf("re-encoding wrote\n%s\nwant\n%s", reencoded, encoded)
	}
}
