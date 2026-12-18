// Package contract maps between internal/intake/domain's Intake and the
// generated schemas/intake-sidecar.schema.json interchange type, and between
// its AgentSession and Turn and the agent-session sidecar and turn schemas'.
// Nothing here carries business behavior; it only translates.
package contract

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/gen/contract/intakesidecar"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
)

// SchemaVersion is the sidecar version this package writes. It is a constant
// rather than a parameter: one release writes exactly one version, and a
// caller that could choose would eventually choose wrong.
const SchemaVersion = 1

// ToSidecar maps an Intake and the run that captured it to the interchange
// record written beside the bytes.
//
// runID is a parameter rather than a field on Intake. The run is runlog's
// concept, and an Intake exists in cappy's other capture path (`cappy-corpus ingest`)
// before any run id has been minted; making it a field would force that path
// to carry an empty one.
func ToSidecar(intake domain.Intake, runID domain.RunRef) intakesidecar.IntakeSidecar {
	sidecar := intakesidecar.IntakeSidecar{
		SchemaVersion: SchemaVersion,
		IntakeId:      intakesidecar.UuidV7(intake.ID),
		RunId:         intakesidecar.UuidV7(runID),
		CapturedAt:    intake.CapturedAt,
		Source: intakesidecar.Source{
			Kind:    intakesidecar.SourceKind(intake.Source.Kind),
			Locator: intake.Source.Locator,
		},
		Artifact: intakesidecar.Artifact{
			Kind:         intake.Artifact.Kind,
			ContentHash:  intake.Artifact.ContentHash,
			MediaType:    intake.Artifact.MediaType,
			QuickXorHash: optional(intake.Artifact.QuickXorHash),
		},
	}

	// An association nothing filled is omitted rather than written as an empty
	// object: a local file asserts nothing beyond its bytes, and an empty block
	// would read as "the source was asked and had nothing to say".
	if association, ok := associationToSidecar(intake.Association); ok {
		sidecar.Association = association
	}

	return sidecar
}

func associationToSidecar(association domain.Association) (*intakesidecar.Association, bool) {
	out := &intakesidecar.Association{
		PairKey:       optional(association.PairKey),
		OccurrenceKey: optional(association.OccurrenceKey),
		SeriesKey:     optional(association.SeriesKey),
		Title:         optional(association.Title),
		SourceUrl:     optional(association.SourceURL),
		Summary:       optional(association.Summary),
		Speakers:      association.Speakers,
	}
	if len(association.Citation) > 0 {
		citation := json.RawMessage(association.Citation)
		out.Citation = &citation
	}
	if !association.AddedAt.IsZero() {
		addedAt := association.AddedAt
		out.AddedAt = &addedAt
	}
	out.Zotero = ZoteroToSidecar(association.Zotero)

	if !association.OccurredAt.IsZero() {
		occurredAt := association.OccurredAt
		source := intakesidecar.AssociationOccurredAtSource(association.OccurredAtSource)
		precision := intakesidecar.AssociationOccurredAtPrecision(association.OccurredAtPrecision)
		out.OccurredAt = &occurredAt
		out.OccurredAtSource = &source
		out.OccurredAtPrecision = &precision
	}

	for _, participant := range association.Participants {
		out.Participants = append(out.Participants, intakesidecar.Participant{
			DisplayName: optional(participant.DisplayName),
			Handle:      optional(participant.Handle),
			Role:        intakesidecar.ParticipantRole(participant.Role),
		})
	}

	empty := *out
	return out, empty.OccurredAt != nil || len(empty.Participants) > 0 ||
		empty.PairKey != nil || empty.OccurrenceKey != nil || empty.SeriesKey != nil ||
		empty.Title != nil || empty.SourceUrl != nil ||
		empty.Summary != nil || len(empty.Speakers) > 0 || empty.Citation != nil || empty.AddedAt != nil || empty.Zotero != nil
}

// FromSidecar maps an interchange record back to a domain Intake and the run
// that captured it, re-checking the invariants the JSON Schema cannot express
// structurally — which for this record is the one NewIntake owns: a date and
// the evidence for it are inseparable.
//
// location is supplied by the caller because the sidecar deliberately does not
// record one: the path is a projection of the content hash, and whoever just
// opened the file already knows it.
func FromSidecar(sidecar intakesidecar.IntakeSidecar, location string) (domain.Intake, domain.RunRef, error) {
	if sidecar.SchemaVersion != SchemaVersion {
		return domain.Intake{}, "", fmt.Errorf(
			"intake: sidecar schemaVersion %d, this cappy writes %d", sidecar.SchemaVersion, SchemaVersion)
	}

	intake, err := domain.NewIntake(
		domain.IntakeID(sidecar.IntakeId),
		domain.Source{
			Kind:    domain.SourceKind(sidecar.Source.Kind),
			Locator: sidecar.Source.Locator,
		},
		sidecar.CapturedAt,
		domain.CapturedArtifact{
			Ref:          artifact.Ref{Kind: sidecar.Artifact.Kind, Location: location, ContentHash: sidecar.Artifact.ContentHash, MediaType: sidecar.Artifact.MediaType},
			QuickXorHash: value(sidecar.Artifact.QuickXorHash),
		},
		associationFromSidecar(sidecar.Association),
	)
	if err != nil {
		return domain.Intake{}, "", err
	}

	return intake, domain.RunRef(sidecar.RunId), nil
}

func associationFromSidecar(association *intakesidecar.Association) domain.Association {
	if association == nil {
		return domain.Association{}
	}

	out := domain.Association{
		PairKey:       value(association.PairKey),
		OccurrenceKey: value(association.OccurrenceKey),
		SeriesKey:     value(association.SeriesKey),
		Title:         value(association.Title),
		SourceURL:     value(association.SourceUrl),
		Summary:       value(association.Summary),
		Speakers:      association.Speakers,
	}
	if association.Citation != nil {
		out.Citation = []byte(*association.Citation)
	}
	if association.AddedAt != nil {
		out.AddedAt = *association.AddedAt
	}
	out.Zotero = ZoteroFromSidecar(association.Zotero)

	if association.OccurredAt != nil {
		out.OccurredAt = *association.OccurredAt
	}
	if association.OccurredAtSource != nil {
		out.OccurredAtSource = domain.DateSource(*association.OccurredAtSource)
	}
	if association.OccurredAtPrecision != nil {
		out.OccurredAtPrecision = domain.DatePrecision(*association.OccurredAtPrecision)
	}

	for _, participant := range association.Participants {
		out.Participants = append(out.Participants, domain.Participant{
			DisplayName: value(participant.DisplayName),
			Handle:      value(participant.Handle),
			Role:        string(participant.Role),
		})
	}

	return out
}

// ZoteroToSidecar maps a Zotero item's metadata to the sidecar's block, which
// a later version held beside the capture is also written as. nil is nil.
func ZoteroToSidecar(item *domain.ZoteroItem) *intakesidecar.ZoteroItem {
	if item == nil {
		return nil
	}
	out := &intakesidecar.ZoteroItem{
		Version:          item.Version,
		ItemType:         item.ItemType,
		Date:             optional(item.Date),
		DOI:              optional(item.DOI),
		Url:              optional(item.URL),
		AbstractNote:     optional(item.AbstractNote),
		PublicationTitle: optional(item.PublicationTitle),
		Extra:            optional(item.Extra),
		DateModified:     optionalTime(item.DateModified),
		Collections:      item.Collections,
		BestAttachment:   optional(item.BestAttachment),
	}
	for _, c := range item.Creators {
		out.Creators = append(out.Creators, intakesidecar.ZoteroCreator{
			CreatorType: c.CreatorType, FirstName: optional(c.FirstName), LastName: optional(c.LastName), Name: optional(c.Name),
		})
	}
	for _, t := range item.Tags {
		tag := intakesidecar.ZoteroTag{Tag: t.Tag}
		if t.Automatic {
			automatic := intakesidecar.ZoteroTagType(1)
			tag.Type = &automatic
		}
		out.Tags = append(out.Tags, tag)
	}
	for _, n := range item.Notes {
		out.Notes = append(out.Notes, intakesidecar.ZoteroNote{Key: n.Key, Note: n.HTML, DateModified: optionalTime(n.DateModified)})
	}
	for _, a := range item.Attachments {
		attachment := intakesidecar.ZoteroAttachment{
			Key: a.Key, Title: optional(a.Title), ContentType: optional(a.ContentType), Md5: optional(a.MD5),
		}
		for _, n := range a.Annotations {
			attachment.Annotations = append(attachment.Annotations, intakesidecar.ZoteroAnnotation{
				Key:                 n.Key,
				AnnotationType:      n.Type,
				AnnotationText:      optional(n.Text),
				AnnotationComment:   optional(n.Comment),
				AnnotationColor:     optional(n.Color),
				AnnotationPageLabel: optional(n.PageLabel),
				DateModified:        optionalTime(n.DateModified),
			})
		}
		out.Attachments = append(out.Attachments, attachment)
	}
	return out
}

// ZoteroFromSidecar is ZoteroToSidecar's inverse. nil is nil.
func ZoteroFromSidecar(item *intakesidecar.ZoteroItem) *domain.ZoteroItem {
	if item == nil {
		return nil
	}
	out := &domain.ZoteroItem{
		Version:          item.Version,
		ItemType:         item.ItemType,
		Date:             value(item.Date),
		DOI:              value(item.DOI),
		URL:              value(item.Url),
		AbstractNote:     value(item.AbstractNote),
		PublicationTitle: value(item.PublicationTitle),
		Extra:            value(item.Extra),
		DateModified:     timeValue(item.DateModified),
		Collections:      item.Collections,
		BestAttachment:   value(item.BestAttachment),
	}
	for _, c := range item.Creators {
		out.Creators = append(out.Creators, domain.ZoteroCreator{
			CreatorType: c.CreatorType, FirstName: value(c.FirstName), LastName: value(c.LastName), Name: value(c.Name),
		})
	}
	for _, t := range item.Tags {
		out.Tags = append(out.Tags, domain.ZoteroTag{Tag: t.Tag, Automatic: t.Type != nil && *t.Type == 1})
	}
	for _, n := range item.Notes {
		out.Notes = append(out.Notes, domain.ZoteroNote{Key: n.Key, HTML: n.Note, DateModified: timeValue(n.DateModified)})
	}
	for _, a := range item.Attachments {
		attachment := domain.ZoteroAttachment{
			Key: a.Key, Title: value(a.Title), ContentType: value(a.ContentType), MD5: value(a.Md5),
		}
		for _, n := range a.Annotations {
			attachment.Annotations = append(attachment.Annotations, domain.ZoteroAnnotation{
				Key:          n.Key,
				Type:         n.AnnotationType,
				Text:         value(n.AnnotationText),
				Comment:      value(n.AnnotationComment),
				Color:        value(n.AnnotationColor),
				PageLabel:    value(n.AnnotationPageLabel),
				DateModified: timeValue(n.DateModified),
			})
		}
		out.Attachments = append(out.Attachments, attachment)
	}
	return out
}

func optionalTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func timeValue(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// optional turns "" into an absent field. The schema gives every optional
// string minLength 1, so writing an empty one would produce a sidecar cappy
// itself would refuse to read back.
func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func value(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
