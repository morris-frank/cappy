package app

import (
	"cmp"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/transform/plaintext"
)

// Mark is one cell of the attribution matrix.
type Mark string

const (
	MarkYes Mark = "yes"
	MarkNo  Mark = "no"
	// MarkUnmatched is a column that names somebody only by a bare name, which
	// may or may not be this person: a name is matched only where
	// domain.SpeakerAttendees takes it for exactly one attendee.
	MarkUnmatched Mark = "unmatched"
	// MarkUnknown is a column with nothing to rest on.
	MarkUnknown Mark = "unknown"
)

// AttributionColumn is what one column of the matrix rests on: the capture
// its list was read from, or, where Unknown says why, nothing.
type AttributionColumn struct {
	SourceKind string `json:"sourceKind,omitempty"`
	IntakeID   string `json:"intakeId,omitempty"`
	Unknown    string `json:"unknown,omitempty"`
}

// AttributionPerson is one row: a handle, or a bare name nobody matched,
// marked in each column independently.
type AttributionPerson struct {
	// Handle is empty for a bare name.
	Handle string `json:"handle,omitempty"`
	Name   string `json:"name,omitempty"`

	Invited        Mark `json:"invited"`
	NamedAsSpeaker Mark `json:"namedAsSpeaker"`
	Spoke          Mark `json:"spoke"`
	// MatchedBy is how a speaker's name was taken for this attendee, empty
	// where none was.
	MatchedBy domain.SpeakerMatch `json:"matchedBy,omitempty"`
}

// AttributionMatrix is who a meeting's three name lists say was there, named
// as speaker and spoke: the attendee list, the source's speaker list and the
// transcript's turn labels. It is the read model's alone, beside the rows the
// Projector answers, and domain.Meeting's Attribution is the document's.
//
// Unlike that one, a person is matched across columns by handle,
// case-insensitively, as MayRead compares them: a label equal to an attendee's
// handle, or one carrying an @, is that handle. A speaker's name that
// domain.SpeakerAttendees takes for exactly one attendee is that attendee's,
// MatchedBy saying how; every other label is a bare name, its own row. The
// matrix grants nothing: access still reads the attendee list. A handle absent
// from a column holding names is unmatched there, not no. Without a held
// transcript both speaker columns are unknown.
type AttributionMatrix struct {
	Invited        AttributionColumn   `json:"invited"`
	NamedAsSpeaker AttributionColumn   `json:"namedAsSpeaker"`
	Spoke          AttributionColumn   `json:"spoke"`
	People         []AttributionPerson `json:"people"`
	// Unnamed is how many speakers the transcript holds under a placeholder
	// ("Speaker 0", "SPEAKER_02", Unknown) nothing was inferred for: heard,
	// but nobody, so no row. An inferred one is its attendee's, MatchedBy
	// saying so.
	Unnamed int `json:"unnamed,omitempty"`
}

// Attribution is meeting's matrix, nil where no list names anybody.
func Attribution(meeting domain.Meeting) *AttributionMatrix {
	transcript := meeting.Availability().Transcript == domain.HeldPresent
	speakers, turns := heard(meeting, transcript)
	invited, namedAsSpeaker, spoke := attributionColumns(meeting, transcript, speakers, turns)

	person, unnamed := personLabel(meeting), map[string]bool{}
	inferred := map[string]domain.SpeakerInference{}
	for _, inference := range meeting.SpeakerInferences {
		if inference.Handle != "" {
			inferred[inference.Label] = inference
		}
	}
	people := func(labels []string) []string {
		var kept []string
		for _, label := range labels {
			_, named := inferred[strings.TrimSpace(label)]
			if domain.PlaceholderSpeaker(label) && !named {
				unnamed[strings.ToLower(strings.TrimSpace(label))] = true
			} else if named || person(label) {
				kept = append(kept, label)
			}
		}
		return kept
	}
	speakers, turns = people(speakers), people(turns)

	rows := newAttributionRows()
	for _, participant := range meeting.Participants {
		if name := strings.TrimSpace(participant.DisplayName); participant.Handle == "" && (domain.PlaceholderSpeaker(name) || !person(name)) {
			continue
		}
		rows.mark(invited, participant.Handle, participant.DisplayName)
	}
	links := domain.SpeakerAttendees(meeting.Participants, slices.Concat(speakers, turns))
	heardAs := func(column *matrixColumn, name string) {
		link, ok := links[strings.TrimSpace(name)]
		if inference, inferredAs := inferred[strings.TrimSpace(name)]; !ok && inferredAs {
			p := rows.handle(inference.Handle)
			p.Name, p.MatchedBy = cmp.Or(p.Name, inference.Name), cmp.Or(p.MatchedBy, domain.MatchedByInference)
			*column.cell(p) = MarkYes
			return
		}
		if !ok {
			rows.mark(column, "", name)
			return
		}
		column.bare = true
		p := rows.handle(strings.TrimSpace(meeting.Participants[link.Participant].Handle))
		p.Name, p.MatchedBy = cmp.Or(p.Name, strings.TrimSpace(name)), link.By
		*column.cell(p) = MarkYes
	}
	for _, speaker := range speakers {
		heardAs(namedAsSpeaker, speaker)
	}
	for _, turn := range turns {
		heardAs(spoke, turn)
	}

	settled := rows.settle(invited, namedAsSpeaker, spoke)
	if len(settled) == 0 && len(unnamed) == 0 {
		return nil
	}
	return &AttributionMatrix{Invited: invited.rests, NamedAsSpeaker: namedAsSpeaker.rests, Spoke: spoke.rests, People: settled, Unnamed: len(unnamed)}
}

// personLabel is whether a bare name can be a person. Every label can, but in
// a markdown transcript plaintext.Named decides: a summary filed as one was
// read, before plaintext knew better, with its lead-ins as speakers, and its
// stored document keeps them until it is re-assembled.
func personLabel(meeting domain.Meeting) func(string) bool {
	if part, ok := meeting.CanonicalPart(domain.KindTranscript); ok && part.MediaType == "text/markdown" {
		return func(label string) bool { return plaintext.Named(strings.TrimSpace(label)) }
	}
	return func(string) bool { return true }
}

// heard is the transcript's speaker list and turn labels, none where no
// transcript is held.
func heard(meeting domain.Meeting, transcript bool) (speakers, turns []string) {
	if !transcript {
		return nil, nil
	}
	for _, utterance := range meeting.Utterances {
		turns = append(turns, utterance.Speaker)
	}
	return meeting.Speakers, turns
}

// attributionColumns is the matrix's three columns, each resting on the
// capture its list was read from or unknown with the reason.
func attributionColumns(meeting domain.Meeting, transcript bool, speakers, turns []string) (invited, namedAsSpeaker, spoke *matrixColumn) {
	invited = &matrixColumn{
		rests: restsOn(meeting, domain.EvidenceParticipants, len(meeting.Participants) > 0, "no source stated an attendee list"),
		cell:  func(p *AttributionPerson) *Mark { return &p.Invited },
	}
	namedAsSpeaker = &matrixColumn{
		rests: restsOn(meeting, domain.EvidenceSpeakers, len(speakers) > 0, unheard(transcript, "the transcript names no speakers")),
		cell:  func(p *AttributionPerson) *Mark { return &p.NamedAsSpeaker },
	}
	spoke = &matrixColumn{
		rests: restsOn(meeting, domain.EvidenceUtterances, len(turns) > 0, unheard(transcript, "the transcript holds no turns")),
		cell:  func(p *AttributionPerson) *Mark { return &p.Spoke },
	}
	return invited, namedAsSpeaker, spoke
}

// attributionRows is the matrix's rows while Attribution marks them: handles
// in the order first marked, matched case-insensitively, then bare names.
type attributionRows struct {
	handles, names []*AttributionPerson
	byHandle       map[string]*AttributionPerson
}

func newAttributionRows() *attributionRows {
	return &attributionRows{byHandle: map[string]*AttributionPerson{}}
}

// mark says yes in column for whom handle and name identify. A name with no
// handle is a handle where it equals one already marked or carries an @, and
// otherwise a bare name, its own row unless column already has one so named.
func (r *attributionRows) mark(column *matrixColumn, handle, name string) {
	handle, name = strings.TrimSpace(handle), strings.TrimSpace(name)
	if handle == "" && (r.byHandle[strings.ToLower(name)] != nil || strings.Contains(name, "@")) {
		handle, name = name, ""
	}
	switch {
	case handle != "":
		p := r.handle(handle)
		if p.Name == "" {
			p.Name = name
		}
		*column.cell(p) = MarkYes
	case name != "":
		column.bare = true
		if !slices.ContainsFunc(r.names, func(p *AttributionPerson) bool { return p.Name == name && *column.cell(p) == MarkYes }) {
			p := &AttributionPerson{Name: name}
			*column.cell(p) = MarkYes
			r.names = append(r.names, p)
		}
	}
}

// handle is handle's row, added where none matches it.
func (r *attributionRows) handle(handle string) *AttributionPerson {
	key := strings.ToLower(handle)
	p := r.byHandle[key]
	if p == nil {
		p = &AttributionPerson{Handle: handle}
		r.byHandle[key] = p
		r.handles = append(r.handles, p)
	}
	return p
}

// settle fills every cell not marked yes, handles' rows before bare names'.
func (r *attributionRows) settle(columns ...*matrixColumn) []AttributionPerson {
	var people []AttributionPerson
	for _, p := range slices.Concat(r.handles, r.names) {
		for _, column := range columns {
			column.settle(p)
		}
		people = append(people, *p)
	}
	return people
}

// settle is p's cell in this column where its list did not say yes: unknown
// where the column rests on nothing, unmatched for a bare name or where the
// list held bare names, and otherwise no.
func (column *matrixColumn) settle(p *AttributionPerson) {
	switch at := column.cell(p); {
	case *at == MarkYes:
	case column.rests.Unknown != "":
		*at = MarkUnknown
	case p.Handle == "" || column.bare:
		*at = MarkUnmatched
	default:
		*at = MarkNo
	}
}

// matrixColumn is one column while Attribution builds it: what it rests on,
// the cell it marks in each row, and whether its list named anybody by a bare
// name, which leaves a handle absent from it unmatched rather than no.
type matrixColumn struct {
	rests AttributionColumn
	cell  func(*AttributionPerson) *Mark
	bare  bool
}

// restsOn is a column read from field's capture where its list names
// anybody, and unknown as unknown says otherwise.
func restsOn(meeting domain.Meeting, field domain.EvidenceField, named bool, unknown string) AttributionColumn {
	if !named {
		return AttributionColumn{Unknown: unknown}
	}
	column := AttributionColumn{}
	for _, evidence := range meeting.Evidence {
		if evidence.Field == field {
			column.SourceKind, column.IntakeID = evidence.SourceKind, evidence.IntakeID
		}
	}
	return column
}

func unheard(transcript bool, otherwise string) string {
	if !transcript {
		return "no transcript is held"
	}
	return otherwise
}
