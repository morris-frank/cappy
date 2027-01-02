// Package contract maps between internal/meeting/domain's Meeting and the
// generated schemas/meeting.schema.json interchange type. Nothing here carries
// business behavior; it only translates.
package contract

import (
	"fmt"
	"slices"
	"time"

	"github.com/atombender/go-jsonschema/pkg/types"

	gen "github.com/morris-frank/cappy/internal/gen/contract/meeting"
	"github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// SchemaVersion is the document version this package writes. A constant rather
// than a parameter: one release writes one version, and a caller that could
// choose would eventually choose wrong.
const SchemaVersion = 2

// EarliestReadableVersion is the oldest document version this build reads.
//
// Reading is wider than writing, and it has to be: the store is immutable and
// content-addressed, so the version-1 documents already in it stay version 1
// for ever — the one-off import that wrote most of them has been deleted, and
// nothing will re-assemble them. A reader that accepted only what this release
// writes would look at the corpus and see almost none of it, which is the
// defect the corpus rule names rather than a property of the data.
//
// What a version-1 document does not carry is evidence[] and overrides[], and
// both come back empty. That is an absence and not a loss: neither was ever
// recorded, and an empty list says exactly that. A future version that *removed*
// a field a reader needs would not be readable this way, and would need a
// migration rather than a wider bound here.
const EarliestReadableVersion = 1

// ToDocument maps an assembled meeting to the canonical JSON record, one
// section at a time.
func ToDocument(meeting domain.Meeting) gen.MeetingDocument {
	return gen.MeetingDocument{
		SchemaVersion:     SchemaVersion,
		Date:              toDate(meeting.Date),
		OccurredAt:        toOccurredAt(meeting.OccurredAt),
		DateSource:        gen.MeetingDocumentDateSource(meeting.DateSource),
		DatePrecision:     gen.MeetingDocumentDatePrecision(meeting.DatePrecision),
		Title:             optional(meeting.Title),
		SourceUrl:         optional(meeting.SourceURL),
		SeriesKey:         optional(meeting.SeriesKey),
		Summary:           optional(meeting.Summary),
		Sources:           toSources(meeting.Sources),
		Participants:      toParticipants(meeting.Participants),
		Parts:             toParts(meeting.Parts),
		Speakers:          append([]string{}, meeting.Speakers...),
		Utterances:        toUtterances(meeting.Utterances),
		Evidence:          toEvidence(meeting.Evidence),
		Overrides:         toOverrides(meeting.Overrides),
		SpeakerInferences: toSpeakerInferences(meeting.SpeakerInferences),

		// Status, Availability and Attribution are derived, and materialising
		// them here is deliberate duplication rather than a second source of
		// truth. The document exists to be read by things that are not this
		// binary, and asking such a reader
		// to re-derive "is this waiting for a transcript" from parts[] and
		// sources[] is asking it to reimplement domain rules it cannot see.
		// FromDocument therefore does not read them back, and the round-trip
		// test is what keeps the copy honest.
		Status:       gen.MeetingDocumentStatus(meeting.Status()),
		Availability: availability(meeting.Availability()),
		Attribution:  toAttribution(meeting.Attribution()),
		Provenance:   toProvenance(Provenance(meeting)),
	}
}

// FromDocument maps a stored document back to a meeting, one section at a
// time, each the twin of ToDocument's.
func FromDocument(document gen.MeetingDocument) (domain.Meeting, error) {
	if err := readable(document.SchemaVersion); err != nil {
		return domain.Meeting{}, err
	}
	// Evidence and overrides are read back; status, availability and
	// attribution are not. The three are functions of what is already in the
	// meeting, so recomputing them is free and cannot disagree with it.
	// Evidence is a function of the captures and overrides of the override
	// store, neither of which the document holds — it is all that is left of
	// both.
	meeting := domain.Meeting{
		Date:              fromDate(document.Date),
		OccurredAt:        fromOccurredAt(document.OccurredAt),
		DateSource:        domain.DateSource(document.DateSource),
		DatePrecision:     domain.DatePrecision(document.DatePrecision),
		Title:             value(document.Title),
		SourceURL:         value(document.SourceUrl),
		SeriesKey:         value(document.SeriesKey),
		Summary:           value(document.Summary),
		Sources:           fromSources(document.Sources),
		Participants:      fromParticipants(document.Participants),
		Parts:             fromParts(document.Parts),
		Speakers:          append([]string{}, document.Speakers...),
		Utterances:        fromUtterances(document.Utterances),
		Evidence:          fromEvidence(document.Evidence),
		Overrides:         fromOverrides(document.Overrides),
		SpeakerInferences: fromSpeakerInferences(document.SpeakerInferences),
	}
	// Identities are not in the document, and without them every meeting
	// sharing a date and title with another has one candidate name and loses it
	// as foreign — 50 of them on the first publish into an empty vault.
	meeting.Identities = domain.RecoveredIdentities(meeting.Parts)
	return meeting, nil
}

func readable(version int) error {
	if version < EarliestReadableVersion || version > SchemaVersion {
		return fmt.Errorf(
			"meeting: document schema version %d, this build reads %d to %d",
			version, EarliestReadableVersion, SchemaVersion)
	}
	return nil
}

// toDate parses rather than carries the string so a malformed date cannot
// reach the document. The domain builds it with Format, so the parse can only
// fail if that changes — and then the document comes out date-less, which
// reads as a quarantined meeting rather than as the bug it would be. Making
// that distinction visible costs ToDocument an error return, and is worth
// doing the moment a second producer of Meeting.Date exists.
func toDate(date string) *types.SerializableDate {
	if date == "" {
		return nil
	}
	day, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return nil
	}
	return &types.SerializableDate{Time: day}
}

func fromDate(date *types.SerializableDate) string {
	if date == nil {
		return ""
	}
	return date.Format(time.DateOnly)
}

func toOccurredAt(occurredAt time.Time) *time.Time {
	if occurredAt.IsZero() {
		return nil
	}
	return &occurredAt
}

func fromOccurredAt(occurredAt *time.Time) time.Time {
	if occurredAt == nil {
		return time.Time{}
	}
	return *occurredAt
}

func toSources(sources []string) []gen.MeetingDocumentSourcesElem {
	out := make([]gen.MeetingDocumentSourcesElem, 0, len(sources))
	for _, source := range sources {
		out = append(out, gen.MeetingDocumentSourcesElem(source))
	}
	return out
}

func fromSources(sources []gen.MeetingDocumentSourcesElem) []string {
	out := make([]string, 0, len(sources))
	for _, source := range sources {
		out = append(out, string(source))
	}
	return out
}

func toParticipants(participants []domain.Participant) []gen.Participant {
	out := make([]gen.Participant, 0, len(participants))
	for _, participant := range participants {
		out = append(out, gen.Participant{
			DisplayName: participant.DisplayName,
			Handle:      optional(participant.Handle),
			Role:        optional(participant.Role),
		})
	}
	return out
}

func fromParticipants(participants []gen.Participant) []domain.Participant {
	out := make([]domain.Participant, 0, len(participants))
	for _, participant := range participants {
		out = append(out, domain.Participant{
			DisplayName: participant.DisplayName,
			Handle:      value(participant.Handle),
			Role:        value(participant.Role),
		})
	}
	return out
}

func toParts(parts []domain.Part) []gen.Part {
	out := make([]gen.Part, 0, len(parts))
	for _, part := range parts {
		out = append(out, gen.Part{
			Kind:        gen.PartKind(part.Kind),
			Canonical:   part.Canonical,
			IntakeId:    gen.UuidV7(part.IntakeID),
			ContentHash: gen.ContentHash(part.ContentHash),
			MediaType:   part.MediaType,
		})
	}
	return out
}

func fromParts(parts []gen.Part) []domain.Part {
	out := make([]domain.Part, 0, len(parts))
	for _, part := range parts {
		out = append(out, domain.Part{
			Kind:        domain.Kind(part.Kind),
			Canonical:   part.Canonical,
			IntakeID:    string(part.IntakeId),
			ContentHash: string(part.ContentHash),
			MediaType:   part.MediaType,
		})
	}
	return out
}

func toUtterances(utterances []domain.Utterance) []gen.Utterance {
	out := make([]gen.Utterance, 0, len(utterances))
	for _, utterance := range utterances {
		line := gen.Utterance{Speaker: utterance.Speaker, Text: utterance.Text}
		// Null rather than zero on an untimed turn: 0 is a measurement and this
		// is the absence of one, and a reader that cannot tell them apart will
		// eventually average them.
		if utterance.Timed {
			start := int(utterance.Start.Milliseconds())
			end := int(utterance.End.Milliseconds())
			line.StartMs, line.EndMs = &start, &end
		}
		out = append(out, line)
	}
	return out
}

func fromUtterances(utterances []gen.Utterance) []domain.Utterance {
	out := make([]domain.Utterance, 0, len(utterances))
	for _, utterance := range utterances {
		turn := domain.Utterance{Speaker: utterance.Speaker, Text: utterance.Text}
		// Both or neither: a turn with one half of a span is a document cappy
		// never wrote, and reading it as half-timed would put a real zero next to
		// a real measurement.
		if utterance.StartMs != nil && utterance.EndMs != nil {
			turn.Timed = true
			turn.Start = time.Duration(*utterance.StartMs) * time.Millisecond
			turn.End = time.Duration(*utterance.EndMs) * time.Millisecond
		}
		out = append(out, turn)
	}
	return out
}

func toEvidence(evidence []domain.Evidence) []gen.Evidence {
	out := make([]gen.Evidence, 0, len(evidence))
	for _, entry := range evidence {
		out = append(out, gen.Evidence{
			Field:      gen.EvidenceField(entry.Field),
			IntakeId:   gen.UuidV7(entry.IntakeID),
			SourceKind: entry.SourceKind,
		})
	}
	return out
}

func fromEvidence(evidence []gen.Evidence) []domain.Evidence {
	out := make([]domain.Evidence, 0, len(evidence))
	for _, entry := range evidence {
		out = append(out, domain.Evidence{
			Field:      domain.EvidenceField(entry.Field),
			IntakeID:   string(entry.IntakeId),
			SourceKind: entry.SourceKind,
		})
	}
	return out
}

func toOverrides(overrides []domain.AppliedOverride) []gen.AppliedOverride {
	out := make([]gen.AppliedOverride, 0, len(overrides))
	for _, override := range overrides {
		out = append(out, gen.AppliedOverride{
			OverrideHash: gen.ContentHash(override.Hash),
			Kind:         gen.AppliedOverrideKind(override.Kind),
			Reason:       optional(override.Reason),
		})
	}
	return out
}

// fromOverrides leaves an uncorrected meeting's overrides nil, where the other
// sections come back empty: that is how the reader has always built it.
func fromOverrides(overrides []gen.AppliedOverride) []domain.AppliedOverride {
	var out []domain.AppliedOverride
	for _, override := range overrides {
		out = append(out, domain.AppliedOverride{
			Hash:   string(override.OverrideHash),
			Kind:   domain.OverrideKind(override.Kind),
			Reason: value(override.Reason),
		})
	}
	return out
}

func toSpeakerInferences(inferences []domain.SpeakerInference) []gen.SpeakerInference {
	var out []gen.SpeakerInference
	for _, inference := range inferences {
		out = append(out, gen.SpeakerInference{
			Label:      inference.Label,
			Name:       inference.Name,
			Handle:     optional(inference.Handle),
			Rule:       gen.SpeakerInferenceRule(inference.Rule),
			Evidence:   append([]string{}, inference.Evidence...),
			Confidence: inference.Confidence,
		})
	}
	return out
}

func fromSpeakerInferences(inferences []gen.SpeakerInference) []domain.SpeakerInference {
	var out []domain.SpeakerInference
	for _, inference := range inferences {
		var evidence []string
		if len(inference.Evidence) > 0 {
			evidence = append(evidence, inference.Evidence...)
		}
		out = append(out, domain.SpeakerInference{
			Label:      inference.Label,
			Name:       inference.Name,
			Handle:     value(inference.Handle),
			Rule:       domain.SpeakerRule(inference.Rule),
			Evidence:   evidence,
			Confidence: inference.Confidence,
		})
	}
	return out
}

func toAttribution(rows []domain.Attribution) []gen.Attribution {
	out := make([]gen.Attribution, 0, len(rows))
	for _, row := range rows {
		out = append(out, gen.Attribution{
			Label:             row.Label,
			InRoster:          row.InRoster,
			StatedAsSpeaker:   row.StatedAsSpeaker,
			SpokeInTranscript: row.SpokeInTranscript,
		})
	}
	return out
}

// Provenance is a meeting's: derived from the bytes its parts hash to, each
// once in parts order. It names no tool, version or run, which the meeting
// schema's provenance description argues; the note carries the same block.
func Provenance(meeting domain.Meeting) provenance.Block {
	block := provenance.Block{Claim: provenance.Derived}
	for _, part := range meeting.Parts {
		if !slices.Contains(block.Inputs, part.ContentHash) {
			block.Inputs = append(block.Inputs, part.ContentHash)
		}
	}
	return block
}

func toProvenance(block provenance.Block) *gen.Provenance {
	out := &gen.Provenance{
		Claim:         gen.ProvenanceClaim(block.Claim),
		Tool:          optional(block.Tool),
		Version:       optional(block.Version),
		RunId:         optional(block.RunID),
		Model:         optional(block.Model),
		PromptVersion: optional(block.PromptVersion),
		Declined:      optional(block.Declined),
	}
	for _, input := range block.Inputs {
		out.Inputs = append(out.Inputs, gen.ContentHash(input))
	}
	return out
}

func availability(held domain.Availability) gen.Availability {
	return gen.Availability{
		Transcript: gen.Held(held.Transcript),
		Recording:  gen.Held(held.Recording),
	}
}

// optional distinguishes "the source said nothing" from "the source said
// nothing in particular": an absent value is null, not an empty string.
func optional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func value(pointer *string) string {
	if pointer == nil {
		return ""
	}
	return *pointer
}
