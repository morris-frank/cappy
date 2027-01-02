// Package domain holds the meeting unit: what a meeting is, and the rules by
// which captured artifacts become one.
//
// The rules are few and deliberately blunt. Meetings never match across dates,
// and they merge on identifiers a source asserted, and otherwise only where
// two recorders of one call resemble each other narrowly or two transcripts
// of one date hold the same words (resemblance.go) — never on a similar title, a shared attendee list, or an overlapping time
// alone. Everything else a heuristic would catch, this leaves as two meetings,
// because two meetings a human merges
// is a five-second correction and one meeting a human has to split is a
// document that quietly contains somebody else's conversation.
package domain

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// Kind is what a captured artifact is.
type Kind string

const (
	KindTranscript Kind = "transcript"
	KindRecording  Kind = "recording"
)

// DateSource and DatePrecision are what a meeting's date rests on and how much
// of it is real. The values are the resolutions cappy actually performs, and no
// more: a container-measured instant off an .mp4 or .m4a needs a media
// dependency cappy does not have. Each arrives with the code that emits it,
// because modelled state must be reachable.
type (
	DateSource    string
	DatePrecision string
)

const (
	DateSourceProvided       DateSource = "source-provided"
	DateSourceFilenameParsed DateSource = "filename-parsed"
	// DateSourceAsserted is an operator's date override, never a capture's.
	DateSourceAsserted DateSource = "operator-asserted"

	DatePrecisionDateTime DatePrecision = "datetime"
	DatePrecisionDate     DatePrecision = "date"
	// DatePrecisionApproximate is a day whose instant is a proxy for the
	// start: a recording's filename stamp or a Teams artifact's publication,
	// each at or after the meeting began.
	DatePrecisionApproximate DatePrecision = "approximate"
)

// DefaultZone is the operator's zone, and the one a calendar date is resolved
// in. Not UTC: a UTC default files an evening meeting in Berlin under the
// following day, which is the kind of error nobody notices until they cannot
// find a meeting they remember attending.
const DefaultZone = "Europe/Berlin"

// Status is the verdict on an assembled meeting, and what the review surface
// filters on.
//
// Derived from the meeting rather than stored on it, so there is no second copy
// to fall out of step with the parts and the date it is a function of.
type Status string

const (
	// StatusReady has everything it is ever going to have.
	StatusReady Status = "ready"
	// StatusNeedsTranscript is holding a recording whose transcript has not
	// arrived and still might.
	StatusNeedsTranscript Status = "needs-transcript"
	// StatusQuarantined has no resolvable date, so it is held back rather than
	// rejected. Holding it back is what makes the date a gate rather than a
	// crash.
	StatusQuarantined Status = "quarantined"
)

// Held is what cappy has of one kind of part.
type Held string

const (
	// HeldPresent means a canonical part of this kind is in the store.
	HeldPresent Held = "present"
	// HeldExpected means none is held and the source is still live. It says
	// "not known to be absent" and promises nothing: a source that was not
	// consulted is not a source that found nothing.
	HeldExpected Held = "expected"
)

// Availability is what cappy holds of a meeting, per kind. Per kind because a
// transcript and a recording go missing for different reasons.
type Availability struct {
	Transcript Held
	Recording  Held
}

// EvidenceField names a document field that assembly resolves from one capture
// among several. The aggregates — sources and parts — are functions of the whole
// group and rest on no single capture, so they are not here.
type EvidenceField string

const (
	EvidenceDate         EvidenceField = "date"
	EvidenceTitle        EvidenceField = "title"
	EvidenceSourceURL    EvidenceField = "sourceUrl"
	EvidenceSeriesKey    EvidenceField = "seriesKey"
	EvidenceSummary      EvidenceField = "summary"
	EvidenceParticipants EvidenceField = "participants"
	EvidenceSpeakers     EvidenceField = "speakers"
	EvidenceUtterances   EvidenceField = "utterances"
)

// EvidenceFields is the order evidence is written in, and the order the schema's
// enum lists.
//
// A fixed order rather than the order assembly happened to resolve them in,
// because the document is addressed by its own content hash: a reshuffle would
// give an unchanged meeting a new address and rewrite its note for no change in
// meaning.
var EvidenceFields = []EvidenceField{
	EvidenceDate, EvidenceTitle, EvidenceSourceURL, EvidenceSeriesKey,
	EvidenceSummary, EvidenceParticipants, EvidenceSpeakers, EvidenceUtterances,
}

// Evidence is one resolved field and the capture it rests on.
//
// Assembly takes the best-evidenced date and otherwise the first non-empty value
// in the group's stable order, on the grounds that taking one source's word for
// it is at least attributable. This is where the attribution is recorded rather
// than merely claimed: without it, a meeting assembled from a Teams roster and a
// legacy title reads as though one source said both.
type Evidence struct {
	Field      EvidenceField
	IntakeID   string
	SourceKind string
}

// Attribution is one name this meeting mentions, and which of the three name
// lists asserted it.
//
// The lists answer different questions and are allowed to disagree — Participants
// is who the source said was there, Speakers is who the source said spoke, and
// the speakers in Utterances are what the transcript labelled its turns. Where
// they disagree the disagreement is the fact, and this is the one place it can be
// read off.
//
// Matched on the exact label and nothing else. No identity resolution and no
// fuzzy match: folding "Ada Fenwick" into "A. Fenwick" would be inventing an
// attendee, and this package's whole posture is that two rows a human merges
// beat one row a human has to split.
type Attribution struct {
	Label             string
	InRoster          bool
	StatedAsSpeaker   bool
	SpokeInTranscript bool
}

// Participant is somebody the source said was at the meeting. A label, never an
// identity: two people share a name, and one person changes theirs.
type Participant struct {
	DisplayName string
	Handle      string
	Role        string
}

// Utterance is one turn of the transcript.
//
// Timed says whether Start and End are measurements at all. A transcript
// grammar of bare `Speaker: text` lines carries no timing, and 225 of the
// imported legacy transcripts are exactly that; rendering 00:00:00-00:00:00 on
// every one of their turns would assert a measurement nobody made, several
// hundred times per note. Untimed rather than zero, and a flag rather than two
// pointers, for the same reason Worktree.DirtyKnown is a flag: the absence is a
// fact about the source, and it belongs beside the value it qualifies.
type Utterance struct {
	Speaker string
	Text    string
	Timed   bool
	Start   time.Duration
	End     time.Duration
}

// Capture is one stored artifact offered to assembly, carrying what the source
// asserted about it at fetch time.
//
// It is the meeting context's own type rather than the intake context's:
// contexts collaborate through narrow APIs, and the composition root is what
// turns one context's facts into the other's. That translation is not overhead
// — it is the one place where "what Teams said" becomes "what cappy believes",
// and having a place for that is the point.
type Capture struct {
	IntakeID    string
	SourceKind  string
	Kind        Kind
	ContentHash string
	MediaType   string
	// CapturedAt is when custody took the bytes, a claim about cappy and not
	// about the meeting: it never dates one, and only breaks a tie in
	// transcriptRank.
	CapturedAt time.Time

	// The three source-asserted keys. With an identical ContentHash, PairKey and
	// OccurrenceKey make up the complete and closed set of hard identifiers that
	// merge automatically, and SeriesKey a fourth with one use only: it joins a
	// transcript filed through serve's page, Granular's live call, with the
	// Teams capture of that call on the same date, and two Teams captures only
	// where one is a session of the call holding no transcript
	// (joinRestartedSessions), every occurrence of a series sharing one. Nothing
	// else merges but resemblance and a live filing's start, neither a key
	// (resemblance.go), and no override adds a fifth.
	PairKey       string
	OccurrenceKey string
	SeriesKey     string

	OccurredAt          time.Time
	OccurredAtSource    DateSource
	OccurredAtPrecision DatePrecision

	// Live is a transcript a live filer, Granular, took from the call's own
	// captions, OccurredAt being when its captions began: joinLiveFilings
	// joins it to the recording of that call on time alone.
	Live bool

	Title        string
	SourceURL    string
	Participants []Participant

	// Speakers and Summary are what the source claimed, not what cappy worked
	// out. Speakers is a roster of names the source said spoke, which is a
	// different claim from the speakers in Utterances; Summary is a summary the
	// source itself carried, and cappy writes none.
	Speakers []string
	Summary  string

	// Utterances is the decoded transcript, empty for a recording. A transcript
	// whose grammar carries no timing yields untimed utterances rather than
	// zero-length ones; see Utterance.Timed.
	Utterances []Utterance
}

// Part is one capture as it appears in the assembled meeting.
type Part struct {
	Kind        Kind
	Canonical   bool
	IntakeID    string
	ContentHash string
	MediaType   string
}

// Meeting is one occurrence, assembled.
type Meeting struct {
	// Identities are the tokens by which this meeting recognises its own earlier
	// output, so a projection can tell "the meeting I already published" from "a
	// different meeting with the same name". A set rather than a single value —
	// see identify.
	Identities []string

	// Date is the calendar date in the operator's zone, or empty on a
	// quarantined meeting — one whose date could not be resolved at all.
	Date string
	// OccurredAt is the resolved instant, zero at date precision. Zero rather
	// than midnight: synthesising a time would make a guess indistinguishable
	// from a fact. At approximate precision it is a measured proxy, labelled.
	OccurredAt    time.Time
	DateSource    DateSource
	DatePrecision DatePrecision

	Title        string
	Sources      []string
	Participants []Participant
	Parts        []Part
	SourceURL    string
	SeriesKey    string
	Speakers     []string
	Summary      string
	Utterances   []Utterance

	// SpeakerInferences is who the unnamed labels of Utterances are taken
	// for (InferSpeakers), beside them and never in them. Stored, because the
	// other transcripts it may rest on are not.
	SpeakerInferences []SpeakerInference

	// Evidence is which capture each resolved field came from, in EvidenceFields
	// order. Stored rather than derived because it is the one thing here that
	// cannot be recovered from the assembled meeting: once the group's values
	// have been folded into one Meeting, nothing left in it says whose they were.
	Evidence []Evidence

	// Overrides are the operator overrides that shaped this meeting, sorted by
	// hash. Only the ones that changed the outcome: an override naming captures
	// this run did not see, or asserting what the sources already said, appears
	// nowhere — a document listing an override that made no difference to it
	// would be a claim a reader cannot check against anything.
	Overrides []AppliedOverride
}

// Availability reports what cappy holds of this meeting, per kind.
func (m Meeting) Availability() Availability {
	return Availability{
		Transcript: m.held(KindTranscript),
		Recording:  m.held(KindRecording),
	}
}

// Holding is one thing cappy holds of a meeting, as a reader names it: its
// transcript, or its recording as audio or video where the recording's media
// type says which, and plainly a recording where it says neither.
type Holding string

const (
	HoldingTranscript Holding = "transcript"
	HoldingAudio      Holding = "audio"
	HoldingVideo      Holding = "video"
	HoldingRecording  Holding = "recording"
)

// Holdings names what cappy holds of this meeting, its canonical parts as
// Availability reads them, transcript first. A kind it holds no part of is
// left out rather than named missing: HeldExpected promises nothing either
// way, so a reader drawing these draws only what is there.
func (m Meeting) Holdings() []Holding {
	var holdings []Holding
	if _, ok := m.CanonicalPart(KindTranscript); ok {
		holdings = append(holdings, HoldingTranscript)
	}
	if part, ok := m.CanonicalPart(KindRecording); ok {
		switch {
		case strings.HasPrefix(part.MediaType, "audio/"):
			holdings = append(holdings, HoldingAudio)
		case strings.HasPrefix(part.MediaType, "video/"):
			holdings = append(holdings, HoldingVideo)
		default:
			holdings = append(holdings, HoldingRecording)
		}
	}
	return holdings
}

// held answers for one kind. Canonical rather than any part, because the
// canonical one is what the meeting is read from — a second retained recording
// does not make a meeting any more transcribed.
func (m Meeting) held(kind Kind) Held {
	if _, ok := m.CanonicalPart(kind); ok {
		return HeldPresent
	}
	return HeldExpected
}

// CanonicalPart is the part of this kind the meeting is addressed by, if it
// has one.
//
// Canonical rather than any part of the kind, because a meeting reassembled
// from a re-fetched transcript carries both and only one of them is what the
// meeting says it holds. It is here rather than at each reader for the reason
// every rule in this file is: what "the recording" means is the meeting's to
// say, and two readers deciding it separately is how a browser comes to name a
// file the availability says is not held.
func (m Meeting) CanonicalPart(kind Kind) (Part, bool) {
	for _, part := range m.Parts {
		if part.Kind == kind && part.Canonical {
			return part, true
		}
	}
	return Part{}, false
}

// Status is the verdict on this meeting.
//
// Quarantine outranks a missing transcript: a meeting with no date has nowhere
// to be filed, so what it is still waiting for does not yet matter.
func (m Meeting) Status() Status {
	switch {
	case m.Quarantined():
		return StatusQuarantined
	case m.Availability().Transcript == HeldExpected:
		return StatusNeedsTranscript
	default:
		return StatusReady
	}
}

// Attribution reports every name this meeting mentions and who said it, sorted
// by label.
//
// A blank label is not a name and is dropped: a transcript grammar that labels a
// turn with nothing has attributed it to nobody, and carrying an empty row would
// put an anonymous speaker on the same footing as a named one.
func (m Meeting) Attribution() []Attribution {
	rows := make(map[string]*Attribution, len(m.Participants)+len(m.Speakers))
	mark := func(label string, assert func(*Attribution)) {
		label = strings.TrimSpace(label)
		if label == "" {
			return
		}
		row, ok := rows[label]
		if !ok {
			row = &Attribution{Label: label}
			rows[label] = row
		}
		assert(row)
	}

	for _, participant := range m.Participants {
		mark(participant.DisplayName, func(row *Attribution) { row.InRoster = true })
	}
	for _, speaker := range m.Speakers {
		mark(speaker, func(row *Attribution) { row.StatedAsSpeaker = true })
	}
	for _, utterance := range m.Utterances {
		mark(utterance.Speaker, func(row *Attribution) { row.SpokeInTranscript = true })
	}

	labels := make([]string, 0, len(rows))
	for label := range rows {
		labels = append(labels, label)
	}
	sort.Strings(labels)

	out := make([]Attribution, 0, len(labels))
	for _, label := range labels {
		out = append(out, *rows[label])
	}
	return out
}

// SpeakerLabels is who this meeting's sources said spoke: the roster of
// speakers the source asserted and the labels the transcript put on its own
// turns, folded together and sorted by label.
//
// Who spoke rather than who was there, which is a different claim and already
// has a field. Participants is an invitation list — a standing meeting of
// twelve where two people talked lists twelve — so a browse row drawn from it
// would say the same thing about every occurrence of that meeting. Folded
// through Attribution rather than beside it, so the three name lists are
// reconciled in exactly one place, on the exact label and with no identity
// resolution.
func (m Meeting) SpeakerLabels() []string {
	labels := make([]string, 0, len(m.Speakers))
	for _, row := range m.Attribution() {
		if row.StatedAsSpeaker || row.SpokeInTranscript {
			labels = append(labels, row.Label)
		}
	}
	return labels
}

// PublishOutcome is what publishing one meeting's note did. It lives in the
// domain rather than in the vault adapter because the application layer reports
// on it and a context's app must not reach for its adapters.
type PublishOutcome string

const (
	// OutcomePublished wrote a new note.
	OutcomePublished PublishOutcome = "published"
	// OutcomeUnchanged found cappy's own note already rendered from exactly
	// this meeting document. The second run of an unchanged meeting.
	OutcomeUnchanged PublishOutcome = "unchanged"
	// OutcomeUpdated rewrote cappy's note for this meeting from a newer
	// document. Only a note still byte-for-byte as cappy wrote it is rewritten,
	// which is what makes the common case work: a meeting publishes from its
	// recording alone, its transcript arrives on a later day, and the note the
	// operator finds has the words in it rather than a placeholder.
	OutcomeUpdated PublishOutcome = "updated"
	// OutcomeStale found cappy's note for this meeting rendered from an older
	// document, and found the file changed since cappy wrote it. The note is
	// left alone: cappy cannot tell the operator's annotation from the text it
	// wrote itself, so anything it did not write exactly is reported rather
	// than replaced. What would change this is a note format that fences
	// cappy's region off from the human's — until then, reporting beats
	// guessing.
	OutcomeStale PublishOutcome = "stale"
	// OutcomeResealed found cappy's note with a broken seal over exactly the
	// text cappy would render now, and rewrote the seal alone.
	OutcomeResealed PublishOutcome = "resealed"
	// OutcomeForeign found a file under this name that cappy did not write.
	OutcomeForeign PublishOutcome = "foreign"
	// OutcomeDuplicate found a second note carrying this meeting's identity —
	// the one a meeting that absorbed another left behind — that somebody wrote
	// into. It is reported and kept; an untouched one is removed.
	OutcomeDuplicate PublishOutcome = "duplicate"
	// OutcomeQuarantined declined to publish a meeting with no date. The date
	// gate lives at the projection: a note with no date has nowhere to be filed
	// and would be found by nobody.
	OutcomeQuarantined PublishOutcome = "quarantined"
)

// Quarantined reports whether this meeting has no resolvable date. The date
// gate lives here and at the projection, not at capture: a connector that
// refused a dateless artifact would discard bytes cappy cannot get back, and
// holding the meeting back costs nothing. Connectors are permissive; explicit
// input is strict.
func (m Meeting) Quarantined() bool { return m.Date == "" }

// Assemble groups captures into meetings, under the operator overrides in
// force.
//
// The output is deterministic — same captures in any order, same meetings in
// the same order — because the vault Markdown is a projection of it and a
// projection that reshuffles produces a diff every day for no reason. Overrides
// keep that property: they are folded to the ones in force, and every place one
// is consulted iterates them in hash order.
//
// An override is an input to assembly and nothing else. It never edits a stored
// document and never touches fetched bytes: re-assembling under a new override
// produces a *new* document, and the view the operator corrected stays
// addressable at its own hash.
func Assemble(captures []Capture, overrides []Override, zone *time.Location) []Meeting {
	if zone == nil {
		zone = time.UTC
	}
	overrides = InForce(overrides)

	groups := group(excluding(captures, overrides), overrides, zone)

	meetings := make([]Meeting, 0, len(groups))
	for _, members := range groups {
		meetings = append(meetings, assembleOne(members, overrides, zone))
	}

	sort.Slice(meetings, func(i, j int) bool { return meetings[i].less(meetings[j]) })
	return meetings
}

func (m Meeting) less(other Meeting) bool {
	if m.Date != other.Date {
		return m.Date < other.Date
	}
	if !m.OccurredAt.Equal(other.OccurredAt) {
		return m.OccurredAt.Before(other.OccurredAt)
	}
	// Two meetings on one day at one instant still need a stable order, and the
	// bytes are the only thing left that distinguishes them.
	return firstHash(m.Parts) < firstHash(other.Parts)
}

func firstHash(parts []Part) string {
	if len(parts) == 0 {
		return ""
	}
	return parts[0].ContentHash
}

// grouping is one meeting's captures, and the overrides that decided which
// captures those are.
type grouping struct {
	members []Capture
	applied []Override
}

// group never matches across dates and merges only on an identical
// contentHash, pairKey or occurrenceKey, or a seriesKey joining a filed
// transcript with one Teams occurrence or a restarted call's sessions — both
// rules absolute — then on
// resemblance between recorders, then on the same words (joinSameWords),
// then each live filing to its recorded call
// on time (joinLiveFilings), and then applies the operator's link and
// separate overrides on top of them.
//
// Union-find rather than a single pass over one key, because the identifiers
// chain: a recording sharing a callId with transcript A, which shares a
// contentCorrelationId with transcript B, is one meeting with both.
//
// A key's captures are joined pairwise rather than each to the first one seen,
// which costs nothing at these sizes and is what makes a separate override an
// edge that can be removed. Denying "these two" out of a chain built from
// first-seen would have denied a relation that depends on which capture the
// fetch happened to return first.
func group(captures []Capture, overrides []Override, zone *time.Location) []grouping {
	sets := newUnionFind(len(captures))
	asserted := assertedDates(overrides)
	denied := separations(overrides)
	suppressed := joinKeys(sets, captures, byDatedKey(captures, zone, asserted), denied)
	for hash := range joinResemblances(sets, captures, zone, denied) {
		suppressed[hash] = true
	}
	for hash := range joinSameWords(sets, captures, zone, asserted, denied) {
		suppressed[hash] = true
	}
	for hash := range joinLiveFilings(sets, captures, zone, denied) {
		suppressed[hash] = true
	}
	byHash := firstHolders(captures)
	applications := applyLinks(sets, captures, overrides, byHash, zone, asserted)
	applications = append(applications, shapingSeparations(sets, overrides, byHash, suppressed)...)
	return groupsByRoot(sets, captures, applications)
}

// unionFind is the disjoint sets over capture indices that group joins.
type unionFind []int

func newUnionFind(n int) unionFind {
	parent := make(unionFind, n)
	for i := range parent {
		parent[i] = i
	}
	return parent
}

// find is iterative with path halving rather than recursive, so a
// pathological chain of captures cannot put a stack depth in the way of a
// day's meetings.
func (parent unionFind) find(i int) int {
	for parent[i] != i {
		parent[i] = parent[parent[i]]
		i = parent[i]
	}
	return i
}

func (parent unionFind) union(a, b int) { parent[parent.find(a)] = parent.find(b) }

// byDatedKey indexes captures by every merge key they carry, the series key
// included.
//
// A key is qualified by its date, which is what makes "never match across
// dates" structural rather than a check somebody can forget.
func byDatedKey(captures []Capture, zone *time.Location, asserted map[string]string) map[string][]int {
	byKey := make(map[string][]int, len(captures)*3)
	for i, capture := range captures {
		for _, key := range capture.mergeKeys(zone) {
			byKey[key] = append(byKey[key], i)
		}
		if key := capture.seriesKey(zone, asserted); key != "" {
			byKey[key] = append(byKey[key], i)
		}
	}
	return byKey
}

// joinKeys joins each key's captures pairwise, minus the pairs a separate
// denies, and returns which separates removed an edge.
func joinKeys(sets unionFind, captures []Capture, byKey map[string][]int, denied map[string]Override) map[string]bool {
	suppressed := make(map[string]bool, len(denied))
	for _, key := range sortedMapKeys(byKey) {
		members := byKey[key]
		series := isSeriesKey(key)
		if series && !oneOccurrence(captures, members) {
			joinRestartedSessions(sets, captures, members, denied, suppressed)
			continue
		}
		for a := 0; a < len(members); a++ {
			for b := a + 1; b < len(members); b++ {
				i, j := members[a], members[b]
				// A series key joins across the two sides only: two Teams
				// captures sharing one are two occurrences of a series.
				if series && captures[i].seriesSide() == captures[j].seriesSide() {
					continue
				}
				// A key on identical bytes is not deniable: identical content
				// hashes are byte identity rather than a source's claim, so
				// there is no assertion for an operator to overrule. The
				// keys somebody asserted are pairKey, occurrenceKey and
				// seriesKey, and those groupings are the overridable ones.
				if override, ok := denied[unordered(captures[i].ContentHash, captures[j].ContentHash)]; ok && deniable(key) {
					suppressed[override.Hash] = true
					continue
				}
				sets.union(i, j)
			}
		}
	}
	return suppressed
}

// firstHolders maps each hash to the first capture holding it. First rather
// than all: identical bytes are one object, so any of them anchors the same
// relation and they are in one group already.
func firstHolders(captures []Capture) map[string]int {
	byHash := make(map[string]int, len(captures))
	for i, capture := range captures {
		if _, taken := byHash[capture.ContentHash]; !taken {
			byHash[capture.ContentHash] = i
		}
	}
	return byHash
}

// applyLinks joins the operator's links, after every key, and returns those
// that shaped the result.
//
// Links last, so that "the sources already said so" is answerable: an
// override that asserts what the automatic rules produced anyway shaped
// nothing, and does not go into the document as though it had.
//
// A link outranks a separate where an operator recorded both. A link is a
// positive claim that two captures are one meeting; a separate denies the
// keys two captures share, which is not a claim that no other reason to
// merge exists.
func applyLinks(sets unionFind, captures []Capture, overrides []Override, byHash map[string]int, zone *time.Location, asserted map[string]string) []application {
	var applications []application
	for _, override := range overrides {
		if override.Kind != OverrideLink {
			continue
		}
		i, j, ok := anchored(byHash, override)
		if !ok {
			continue
		}
		// §5 is absolute, and an override is not a fourth hard identifier
		// (§6): a link across two dates, or between captures whose dates are
		// unknown, is not applied. Unknown is not a date two captures share.
		//
		// A capture's date is the one it is filed under, an operator's asserted
		// day where no source dated it: a transcript filed through serve with no
		// key, Granular's, carries no instant and is dated only by its filer
		// (fileDated). That day is as much a date as an instant's, so a link
		// between such a filing and the Teams capture of that day applies, and
		// one to another day still does not. Rejected: requiring an instant on
		// both sides, which left every link to such a filing recorded and never
		// applied, so the one way to join a keyless filing to its call did
		// nothing. This is a link only, never resemblance: no key is derived
		// from an asserted day but the series one a filer stamped.
		date := captures[i].day(zone, asserted)
		if date == "" || date != captures[j].day(zone, asserted) {
			continue
		}
		if sets.find(i) == sets.find(j) {
			continue
		}
		sets.union(i, j)
		applications = append(applications, application{override: override, at: []int{i}})
	}
	return applications
}

// shapingSeparations returns the separates that shaped the outcome, read once
// every union has settled.
//
// A separate denies every source-asserted key the two captures share
// — the pairKey and occurrenceKey groupings being the
// overridable ones — and nothing more. Where a third capture still chains
// them together they stay one meeting: the operator said these two are not
// the same call, not that nothing else in the group is.
//
// So it shaped the outcome only if it removed an edge *and* the two ended
// up apart — and then it shaped both resulting meetings, so both name it.
func shapingSeparations(sets unionFind, overrides []Override, byHash map[string]int, suppressed map[string]bool) []application {
	var applications []application
	for _, override := range overrides {
		if override.Kind != OverrideSeparate || !suppressed[override.Hash] {
			continue
		}
		i, j, ok := anchored(byHash, override)
		if !ok || sets.find(i) == sets.find(j) {
			continue
		}
		applications = append(applications, application{override: override, at: []int{i, j}})
	}
	return applications
}

// groupsByRoot collects the captures into one grouping per set, in root
// order, each naming the overrides applied to it.
func groupsByRoot(sets unionFind, captures []Capture, applications []application) []grouping {
	appliedTo := make(map[int][]Override, len(applications))
	for _, applied := range applications {
		for _, index := range applied.at {
			root := sets.find(index)
			appliedTo[root] = append(appliedTo[root], applied.override)
		}
	}

	byRoot := make(map[int][]Capture, len(captures))
	roots := make([]int, 0, len(captures))
	for i, capture := range captures {
		root := sets.find(i)
		if _, ok := byRoot[root]; !ok {
			roots = append(roots, root)
		}
		byRoot[root] = append(byRoot[root], capture)
	}

	sort.Ints(roots)
	groups := make([]grouping, 0, len(roots))
	for _, root := range roots {
		groups = append(groups, grouping{members: byRoot[root], applied: appliedTo[root]})
	}
	return groups
}

// application is one override and the captures it acted on, held until the
// unions have settled — a root read before the last union names a group that no
// longer exists.
type application struct {
	override Override
	at       []int
}

// separations indexes the separate overrides by the pair of captures each one
// denies.
func separations(overrides []Override) map[string]Override {
	denied := make(map[string]Override)
	for _, override := range overrides {
		if override.Kind == OverrideSeparate {
			denied[unordered(override.Anchors[0], override.Anchors[1])] = override
		}
	}
	return denied
}

// anchored resolves an override's two anchors to captures this run holds.
func anchored(byHash map[string]int, override Override) (int, int, bool) {
	i, iok := byHash[override.Anchors[0]]
	j, jok := byHash[override.Anchors[1]]
	return i, j, iok && jok
}

// unordered names a pair of captures the same way whichever order they arrive
// in: an operator who separates A from B has separated B from A.
func unordered(a, b string) string {
	if b < a {
		a, b = b, a
	}
	return a + "\x00" + b
}

// deniable says whether a merge key is one a source asserted, and so one an
// operator may deny. The hash key is byte identity and is not.
func deniable(key string) bool { return !strings.Contains(key, "\x00hash:") }

func sortedMapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// mergeKeys are the keys group joins this capture on: each identifier,
// qualified by the calendar date. A dateless capture has none and merges with
// nothing, because its date is unknown and unknown is not a value two things
// can share.
func (c Capture) mergeKeys(zone *time.Location) []string {
	date := calendarDate(c.OccurredAt, zone)
	if date == "" {
		return nil
	}
	identifiers := c.identifiers()
	keys := make([]string, 0, len(identifiers))
	for _, identifier := range identifiers {
		keys = append(keys, date+"\x00"+identifier)
	}
	return keys
}

// Reach is what one pass has to assemble: its own captures, and every held
// capture that groups with one of them, however far the chain runs.
//
// A pass fetches what a source listed this time, which is rarely the whole of
// a meeting. On 2026-09-22 a pass took a Teams transcript and the organiser's
// OneDrive recording before Teams had published its own recording, the one
// capture carrying both the recording's bytes and the transcript's keys; the
// pass on the 23rd took all three and assembled one meeting; and a later pass
// that listed the transcript and the drive copy but not the Teams recording
// assembled two again and republished both, splitting the note. Assembly is
// deterministic over its input, so the grouping was only ever as stable as the
// subset a pass happened to hold. Closing that subset over custody on the same
// keys group joins on — and the links in force, which join two captures just
// as surely — makes a meeting the function of what cappy holds, not of what
// one source listed on one pass.
//
// held is every meeting capture in custody, and may include the pass's own:
// a capture is one intake, so an IntakeID already in pass is not taken twice,
// and the pass's copy wins because it is the one already read for its words.
// The result is pass, then the reached held captures in held's order.
func Reach(held, pass []Capture, overrides []Override, zone *time.Location) []Capture {
	reach := newReachSet(overrides, zone)
	out := append([]Capture{}, pass...)
	taken := make(map[string]bool, len(pass))
	for _, capture := range pass {
		taken[capture.IntakeID] = true
		reach.want(capture)
	}
	for grew := true; grew; {
		grew = false
		for _, capture := range held {
			if taken[capture.IntakeID] || !reach.wants(capture) {
				continue
			}
			taken[capture.IntakeID], grew = true, true
			out = append(out, capture)
			reach.want(capture)
		}
	}
	return out
}

// Unassembled is every held capture no stored meeting holds, by intake or by
// bytes, and pass does not already carry: the captures a pass that took custody
// and stopped before assembling left behind, which no later pass reaches
// unless one fetches the same meeting again.
func Unassembled(held, pass []Capture, stored []StoredMeeting) []Capture {
	taken := make(map[string]bool)
	for _, capture := range pass {
		taken[capture.IntakeID] = true
	}
	for _, document := range stored {
		for _, part := range document.Meeting.Parts {
			taken[part.IntakeID], taken[part.ContentHash] = true, true
		}
	}
	var out []Capture
	for _, capture := range held {
		if !taken[capture.IntakeID] && !taken[capture.ContentHash] {
			out = append(out, capture)
		}
	}
	return out
}

// Overlapping is every held capture, not in pass, of an index row that shares
// a captured artifact with another row: two assemblies of one meeting neither
// supersedes, which a whole assembly over custody replaces.
func Overlapping(held, pass []Capture, rows []IndexRow) []Capture {
	overlap := make(map[string]bool)
	for _, row := range rows {
		if !slices.ContainsFunc(row.Duplicates, func(c DuplicateCandidate) bool {
			return slices.Contains(c.Signals, SignalSharedArtifact)
		}) {
			continue
		}
		for _, part := range row.Meeting.Parts {
			overlap[part.IntakeID] = true
		}
	}
	for _, capture := range pass {
		delete(overlap, capture.IntakeID)
	}
	var out []Capture
	for _, capture := range held {
		if overlap[capture.IntakeID] {
			out = append(out, capture)
		}
	}
	return out
}

// reachSet is what Reach has wanted so far. A link is anchored on bytes
// rather than on a dated key, so the closure follows both: the dated keys
// group joins on, and the content hashes a link names. group still decides
// whether a link applies. A dated series key is wanted from the other side
// only, so a Teams pass does not reach every Teams occurrence it could never
// join.
type reachSet struct {
	zone     *time.Location
	asserted map[string]string
	links    map[string][]string
	keys     map[string]bool
	hashes   map[string]bool
	series   map[seriesSide]map[string]bool
	// near is every wanted recorder's capture, which resemblance may join.
	near []Capture
	// said is the dates of wanted transcripts: held ones carry no words, so
	// every transcript of such a date is reached and read for joinSameWords.
	said map[string]bool
}

func newReachSet(overrides []Override, zone *time.Location) *reachSet {
	if zone == nil {
		zone = time.UTC
	}
	inForce := InForce(overrides)
	links := make(map[string][]string)
	for _, override := range inForce {
		if override.Kind == OverrideLink {
			a, b := override.Anchors[0], override.Anchors[1]
			links[a] = append(links[a], b)
			links[b] = append(links[b], a)
		}
	}
	return &reachSet{
		zone:     zone,
		asserted: assertedDates(inForce),
		links:    links,
		keys:     map[string]bool{},
		hashes:   map[string]bool{},
		series:   map[seriesSide]map[string]bool{seriesTeams: {}, seriesFiled: {}},
		said:     map[string]bool{},
	}
}

// want marks everything capture would join to as wanted.
func (r *reachSet) want(capture Capture) {
	for _, key := range capture.mergeKeys(r.zone) {
		r.keys[key] = true
	}
	if key := capture.seriesKey(r.zone, r.asserted); key != "" {
		r.series[capture.seriesSide().other()][key] = true
		if capture.seriesSide() == seriesTeams {
			// Another session of the call (joinRestartedSessions).
			r.series[seriesTeams][key] = true
		}
	}
	for _, linked := range r.links[capture.ContentHash] {
		r.hashes[linked] = true
	}
	if recorders[capture.SourceKind] || capture.Live {
		r.near = append(r.near, capture)
	}
	if day := capture.day(r.zone, r.asserted); day != "" && transcribes(capture) {
		r.said[day] = true
	}
}

// wants says whether capture joins something already wanted.
func (r *reachSet) wants(capture Capture) bool {
	if r.hashes[capture.ContentHash] {
		return true
	}
	if key := capture.seriesKey(r.zone, r.asserted); key != "" && r.series[capture.seriesSide()][key] {
		return true
	}
	for _, key := range capture.mergeKeys(r.zone) {
		if r.keys[key] {
			return true
		}
	}
	if day := capture.day(r.zone, r.asserted); day != "" && transcribes(capture) && r.said[day] {
		return true
	}
	for _, near := range r.near {
		if resembles(near, capture, r.zone) || liveGap(near, capture, r.zone) >= 0 || liveGap(capture, near, r.zone) >= 0 {
			return true
		}
	}
	return false
}

// identifiers returns the values this capture may merge on with any other.
// SeriesKey is not among them and never will be: every occurrence of a weekly
// standup carries the same one, so merging on it would collapse a quarter of
// meetings into a single document. It is a fourth key of narrower reach,
// seriesKey's, and not an identity: a token every occurrence shares would
// recognise one occurrence's note as another's.
func (c Capture) identifiers() []string {
	found := make([]string, 0, 3)
	for _, id := range []struct{ kind, value string }{
		// Identical bytes are one meeting, and this is the one identifier
		// that satisfies "an override is an assertion, never an inference"
		// without anybody having to state it: the bytes are the identity
		// intake holds a capture by, so two captures of one hash are one
		// object reached twice, which is the strongest assertion there is and
		// no resemblance at all. Teams writes a meeting's recording into the
		// organiser's OneDrive, so the Teams and the drive capture of one call
		// share a sha256 and are joined here, and nowhere else — the drive
		// copy carries neither of the Teams keys. Still qualified by the date,
		// as every key is: never matching across dates stays absolute.
		{hashIdentifier, c.ContentHash},
		{"pair", c.PairKey},
		{"occurrence", c.OccurrenceKey},
	} {
		if id.value != "" {
			// Namespaced, so a pairKey that happens to equal another capture's
			// occurrenceKey does not merge them by coincidence.
			found = append(found, id.kind+":"+id.value)
		}
	}
	return found
}

// seriesSide is which side of the series join a capture is on: a Teams
// capture, a transcript filed through serve's page with the call's series
// stamped by its filer, or neither.
type seriesSide int

const (
	seriesNone seriesSide = iota
	seriesTeams
	seriesFiled
)

func (s seriesSide) other() seriesSide {
	switch s {
	case seriesTeams:
		return seriesFiled
	case seriesFiled:
		return seriesTeams
	}
	return seriesNone
}

// The source kinds the series join and transcriptRank read, intake's own spellings: a filing
// through serve's page is a local file.
const (
	sourceTeams     = "teams"
	sourceJamie     = "jamie"
	sourceLocalFile = "local-file"
)

func (c Capture) seriesSide() seriesSide {
	if c.SeriesKey == "" {
		return seriesNone
	}
	switch c.SourceKind {
	case sourceTeams:
		return seriesTeams
	case sourceLocalFile:
		return seriesFiled
	}
	// Slack and HubSpot carry a channel or a thread as their series, which
	// no Teams meeting shares and nothing filed stamps.
	return seriesNone
}

// seriesIdentifier namespaces a series key among the dated keys group joins on.
const seriesIdentifier = "series"

// seriesKey is the dated key on which a transcript filed live, by Granular
// through serve's page, joins the Teams capture of the same call: the
// operator's decision of 2026-10-30. Granular knows the call's thread and its
// organiser and nothing Teams keys a capture by, so its filing stamps the
// series key Teams' meetingId is (teams.SeriesKey), and that is all the two
// share. A series key alone names every occurrence of a recurring meeting,
// so it joins only across the two sides, on one date, and only where the
// Teams side is one occurrence (oneOccurrence): never two Teams captures,
// directly or through a filed one. "" where the capture is on neither side
// or its date is unknown. A filed transcript is dated by its filer's
// assertion, a date override, so that is its date here too.
//
// Rejected: merging a filing on an overlapping schedule and the same
// participants, because back-to-back calls with the same people — 27
// October's LGroup follow-up and Quick debrief — would merge wrongly, and
// access derives from the attendee list, so a wrong merge is a wrong reader
// (resemblance joins recorders only, inside a late start, or on the same
// words, joinSameWords); and stamping the key at filing from the filer's calendar,
// which would extend what cappy reads of Graph. A Granular call filed with no
// key stays unmerged until a person links it, on serve's merge review, to the
// Teams call of its asserted day (group's link loop).
func (c Capture) seriesKey(zone *time.Location, asserted map[string]string) string {
	if c.seriesSide() == seriesNone {
		return ""
	}
	date := c.day(zone, asserted)
	if date == "" {
		return ""
	}
	return date + "\x00" + seriesIdentifier + ":" + c.SeriesKey
}

// filedBeside says a capture is a filing that yields canonical to Teams: one
// joined on its series, or any filed local file in a meeting a Teams capture
// is part of, which only a series or a link puts there.
func (c Capture) filedBeside(withTeams bool) bool {
	return c.seriesSide() == seriesFiled || withTeams && c.SourceKind == sourceLocalFile
}

// transcriptRank is the fixed source ranking that chooses which of a
// meeting's transcripts it is read from, lowest first. Teams' own transcript
// is the call's record, with its speakers and timing, as the series-key
// decision of 2026-10-30 already says; then Jamie's, a recorder's transcript
// of the meeting; then Granular's live captions, a local filing stamped with
// the call's series key (seriesFiled), which nothing else stamps; then any
// other transcript filed or fetched. A tie is broken by the earliest capture,
// then by bytes. Every other transcript stays a listed non-canonical part,
// and no words are fused: the canonical transcript's are the meeting's whole.
//
// Rejected: scoring each transcript's quality from its words (coverage,
// speaker labels, timing), which would make the choice a model of the bytes
// a reader cannot check, and fusing turns across transcripts, which would
// make words no source produced. A Granular filing with no key cannot be
// told from any other filing, so it ranks with them.
func (c Capture) transcriptRank() int {
	switch {
	case c.SourceKind == sourceTeams:
		return 0
	case c.SourceKind == sourceJamie:
		return 1
	case c.seriesSide() == seriesFiled:
		return 2
	}
	return 3
}

// joinRestartedSessions joins a dated series key's Teams sessions holding no
// transcript to the one session that holds one: a call whose recording was
// stopped and started again, which Teams keeps as two sessions of one meeting,
// the first often a recording alone (the operator's decision of 2026-11-15).
// A recording alone joins no words, so nothing a reader reads is lost; two
// sessions each holding a transcript stay two meetings, since one meeting
// reads one transcript (transcriptRank), and a recording alone beside them
// could be either's, so it joins neither. A capture naming no session is
// left out. A filing on the key still joins nothing (oneOccurrence).
func joinRestartedSessions(sets unionFind, captures []Capture, members []int, denied map[string]Override, suppressed map[string]bool) {
	sessions := map[string][]int{}
	transcribed := map[string]bool{}
	for _, i := range members {
		c := captures[i]
		if c.seriesSide() != seriesTeams || c.OccurrenceKey == "" {
			continue
		}
		sessions[c.OccurrenceKey] = append(sessions[c.OccurrenceKey], i)
		transcribed[c.OccurrenceKey] = transcribed[c.OccurrenceKey] || c.Kind == KindTranscript
	}
	if len(transcribed) == 0 {
		return
	}
	anchor := ""
	for _, session := range sortedMapKeys(sessions) {
		if transcribed[session] {
			if anchor != "" {
				return
			}
			anchor = session
		}
	}
	if anchor == "" {
		return
	}
	for session, held := range sessions {
		if session != anchor && !separated(captures, held, sessions[anchor], denied, suppressed) {
			sets.union(held[0], sessions[anchor][0])
		}
	}
}

// separated says a separate override denies any pair across two sessions,
// marking it as having removed an edge.
func separated(captures []Capture, these, those []int, denied map[string]Override, suppressed map[string]bool) bool {
	for _, i := range these {
		for _, j := range those {
			if override, ok := denied[unordered(captures[i].ContentHash, captures[j].ContentHash)]; ok {
				suppressed[override.Hash] = true
				return true
			}
		}
	}
	return false
}

func isSeriesKey(key string) bool { return strings.Contains(key, "\x00"+seriesIdentifier+":") }

// oneOccurrence says whether a dated series key's Teams captures are one
// call: every one carrying the same occurrence key, or there being one. Two
// calls of one series on one day, or a capture that cannot say which it is,
// make the key ambiguous, and an ambiguous key joins nothing.
func oneOccurrence(captures []Capture, members []int) bool {
	occurrence, teams := "", 0
	for _, i := range members {
		if captures[i].seriesSide() != seriesTeams {
			continue
		}
		teams++
		if teams > 1 && (captures[i].OccurrenceKey == "" || captures[i].OccurrenceKey != occurrence) {
			return false
		}
		occurrence = captures[i].OccurrenceKey
	}
	return true
}

// day is the calendar date a capture is filed under: its instant's, else the
// day an operator asserted for it, as assertDate files its meeting; "" where
// neither says.
func (c Capture) day(zone *time.Location, asserted map[string]string) string {
	if date := calendarDate(c.OccurredAt, zone); date != "" {
		return date
	}
	return asserted[c.ContentHash]
}

// assertedDates is each date override's day, by the content hash it anchors.
func assertedDates(overrides []Override) map[string]string {
	dates := map[string]string{}
	for _, override := range overrides {
		if override.Kind == OverrideDate {
			dates[override.Anchors[0]] = override.Date
		}
	}
	return dates
}

func assembleOne(group grouping, overrides []Override, zone *time.Location) Meeting {
	members := orderMembers(group.members)
	members, applied := applyPrefers(members, overrides, group.applied)
	return buildMeeting(members, overrides, applied, zone)
}

// orderMembers sorts a group's captures in place and returns them.
//
// Transcripts first, those with words before those without, ranked as
// transcriptRank says, then recordings, a
// Teams recording over one filed beside it, joined on its series or by a
// link, then by bytes: a stable order the canonical choice and the parts
// list can both rest on. Ranking a filed recording only where a Teams
// capture shares its meeting leaves every other meeting's canonical
// recording where the bytes put it.
func orderMembers(members []Capture) []Capture {
	withTeams := slices.ContainsFunc(members, func(c Capture) bool { return c.SourceKind == sourceTeams })
	sort.SliceStable(members, func(i, j int) bool {
		a, b := members[i], members[j]
		if a.Kind != b.Kind {
			return a.Kind == KindTranscript
		}
		if a.Kind == KindTranscript {
			// A transcript held before its words were written (a Jamie
			// meeting read mid-recording) never outranks one that has them.
			if emptyA, emptyB := len(a.Utterances) == 0, len(b.Utterances) == 0; emptyA != emptyB {
				return emptyB
			}
			if rankA, rankB := a.transcriptRank(), b.transcriptRank(); rankA != rankB {
				return rankA < rankB
			}
			if !a.CapturedAt.Equal(b.CapturedAt) {
				return a.CapturedAt.Before(b.CapturedAt)
			}
			return a.ContentHash < b.ContentHash
		}
		if filedA, filedB := a.filedBeside(withTeams), b.filedBeside(withTeams); filedA != filedB {
			return filedB
		}
		return a.ContentHash < b.ContentHash
	})
	return members
}

// applyPrefers applies the operator's choice of canonical part to that order
// rather than instead of it: a prefer that names the capture the bytes would
// have chosen anyway has changed nothing, and saying so is what keeps the
// document's overrides[] a list of differences rather than of intentions.
func applyPrefers(members []Capture, overrides, applied []Override) ([]Capture, []Override) {
	for _, override := range overrides {
		if override.Kind != OverridePrefer {
			continue
		}
		promoted, changed := promote(members, override.Anchors[0])
		if changed {
			members, applied = promoted, append(applied, override)
		}
	}
	return members, applied
}

// buildMeeting makes the Meeting from its ordered members: the first of each
// kind is canonical, and the rest of the document rests on that choice.
func buildMeeting(members []Capture, overrides, applied []Override, zone *time.Location) Meeting {
	meeting := Meeting{Parts: make([]Part, 0, len(members))}
	rests := make(map[EvidenceField]Evidence, len(EvidenceFields))

	canonical := make(map[Kind]bool, 2)
	sources := make(map[string]bool, 2)
	var others []OtherTranscript
	for _, member := range members {
		isCanonical := !canonical[member.Kind]
		canonical[member.Kind] = true

		meeting.Parts = append(meeting.Parts, Part{
			Kind:        member.Kind,
			Canonical:   isCanonical,
			IntakeID:    member.IntakeID,
			ContentHash: member.ContentHash,
			MediaType:   member.MediaType,
		})
		sources[member.SourceKind] = true

		// The transcript is the material and the recording is retained but not
		// transcribed, so only a canonical transcript contributes
		// the meeting's words.
		if isCanonical && member.Kind == KindTranscript {
			meeting.Utterances = member.Utterances
			rests[EvidenceUtterances] = restsOn(EvidenceUtterances, member)
		} else if member.Kind == KindTranscript && len(member.Utterances) > 0 {
			others = append(others, OtherTranscript{ContentHash: member.ContentHash, Utterances: member.Utterances})
		}
	}

	meeting.Identities = identify(members)
	meeting.Sources = sortedKeys(sources)
	applyDate(&meeting, members, zone, rests)
	meeting.Overrides = appliedOverrides(assertDate(&meeting, members, overrides, applied, zone, rests))
	applyMetadata(&meeting, members, rests)
	meeting.SpeakerInferences = InferSpeakers(meeting.Participants, meeting.Utterances, others)
	meeting.Evidence = collectEvidence(rests)
	return meeting
}

// promote moves the capture with this content hash to the front of its kind,
// and reports whether that changed anything.
//
// A capture the group does not hold, or one already first of its kind, changes
// nothing: the first is an override about some other meeting, the second is an
// operator agreeing with the bytes.
func promote(members []Capture, hash string) ([]Capture, bool) {
	at := -1
	for i := range members {
		if members[i].ContentHash == hash {
			at = i
			break
		}
	}
	if at < 0 {
		return members, false
	}

	kind := members[at].Kind
	first := false
	for _, member := range members {
		if member.Kind == kind {
			first = member.ContentHash == hash
			break
		}
	}
	if first {
		return members, false
	}

	out := make([]Capture, 0, len(members))
	moved := false
	for i, member := range members {
		if i == at {
			continue
		}
		if !moved && member.Kind == kind {
			out = append(out, members[at])
			moved = true
		}
		out = append(out, member)
	}
	if !moved {
		// Unreachable while the loop above found an earlier member of this
		// kind, and cheap insurance against a capture disappearing from a
		// meeting if it ever stops being.
		out = append(out, members[at])
	}
	return out, true
}

// appliedOverrides renders the overrides that shaped one meeting, in hash
// order, deduplicated — a link and a prefer can name the same record only by
// being the same record, but the order has to be stable either way, because the
// document is addressed by its own content hash.
func appliedOverrides(applied []Override) []AppliedOverride {
	if len(applied) == 0 {
		return nil
	}
	sorted := append([]Override{}, applied...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Hash < sorted[j].Hash })

	out := make([]AppliedOverride, 0, len(sorted))
	for i, override := range sorted {
		if i > 0 && override.Hash == sorted[i-1].Hash {
			continue
		}
		out = append(out, override.Applied())
	}
	return out
}

func restsOn(field EvidenceField, member Capture) Evidence {
	return Evidence{Field: field, IntakeID: member.IntakeID, SourceKind: member.SourceKind}
}

// collectEvidence emits what resolved, in EvidenceFields order. A field no
// capture supplied has no entry, which is a different statement from an entry
// naming nothing.
func collectEvidence(rests map[EvidenceField]Evidence) []Evidence {
	out := make([]Evidence, 0, len(rests))
	for _, field := range EvidenceFields {
		if entry, ok := rests[field]; ok {
			out = append(out, entry)
		}
	}
	return out
}

// identify returns every token this meeting may be recognised by: one per merge
// identifier its captures assert.
//
// A set, rather than a single chosen value, because no single value works. Teams
// publishes a recording and its transcript at different moments, so a meeting is
// routinely assembled once from one artifact and again, later, from both — and
// any function of the members can change when the members change. Picking the
// first part's hash moves when a transcript sorts ahead of a recording; picking
// the smallest pairKey moves when a member arrives carrying a smaller one, or
// carrying one where the first member had only a callId.
//
// A set has the property none of those have: captures only ever join a group, so
// a later assembly's set contains every earlier assembly's. A projection that
// asks "is this token one of mine" therefore always recognises its own output,
// which is the whole requirement — without it the vault ends up holding two
// notes for one meeting, the first of them the transcript-less one.
func identify(members []Capture) []string {
	tokens := make(map[string]bool, len(members)*3)
	for _, member := range members {
		for _, identifier := range member.identifiers() {
			tokens[digest(identifier)] = true
		}
	}
	return sortedKeys(tokens)
}

// hashIdentifier namespaces a content hash among a capture's identifiers.
const hashIdentifier = "hash"

// RecoveredIdentities are the identities a stored document still determines:
// one per part's content hash. The document does not hold the pairKey and
// occurrenceKey tokens, so this is a subset of what assembly gave the meeting —
// and a subset is enough, because every note cappy writes from it records one
// of these, and a later assembly's set contains them all.
func RecoveredIdentities(parts []Part) []string {
	tokens := make(map[string]bool, len(parts))
	for _, part := range parts {
		if part.ContentHash != "" {
			tokens[digest(hashIdentifier+":"+part.ContentHash)] = true
		}
	}
	return sortedKeys(tokens)
}

// digest hashes an identifier so every token has one shape, whatever it was
// derived from. A projection uses it as an opaque value — as a filename
// fragment, among other things — and a raw Graph identifier is neither
// fixed-length nor free of characters a path minds.
func digest(value string) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(value)))
}

// applyDate takes the best-evidenced date in the group. A datetime beats a
// date, and among equals the earliest wins — the meeting started when the
// earliest evidence says it did, and a transcript published later cannot make
// it start later.
func applyDate(meeting *Meeting, members []Capture, zone *time.Location, rests map[EvidenceField]Evidence) {
	var best *Capture
	for i := range members {
		candidate := &members[i]
		if candidate.OccurredAt.IsZero() {
			continue
		}
		if best == nil || better(*candidate, *best) {
			best = candidate
		}
	}
	if best == nil {
		return
	}

	meeting.Date = calendarDate(best.OccurredAt, zone)
	meeting.DateSource = best.OccurredAtSource
	meeting.DatePrecision = best.OccurredAtPrecision
	switch {
	case best.OccurredAtPrecision == DatePrecisionDateTime:
		meeting.OccurredAt = best.OccurredAt
	case best.SourceKind == sourceTeams || best.SourceKind == sourceOneDrive:
		// Teams and OneDrive measure their day-precision instant, only not the
		// start: the earliest is the nearest to it, and an approximate time
		// beats none so long as it says so.
		meeting.OccurredAt, meeting.DatePrecision = best.OccurredAt, DatePrecisionApproximate
	}
	// dateSource says what kind of evidence the date is; this says whose. A
	// meeting merged from two captures has two candidate dates, and which one
	// won is not recoverable from the winner alone.
	rests[EvidenceDate] = restsOn(EvidenceDate, *best)
}

func better(candidate, best Capture) bool {
	if candidate.OccurredAtPrecision != best.OccurredAtPrecision {
		return candidate.OccurredAtPrecision == DatePrecisionDateTime
	}
	return candidate.OccurredAt.Before(best.OccurredAt)
}

// applyMetadata takes the first non-empty value in the group's stable order,
// which puts the canonical transcript first. Merging rosters across captures
// would be guesswork; taking one source's word for it is at least attributable.
func applyMetadata(meeting *Meeting, members []Capture, rests map[EvidenceField]Evidence) {
	// Each field records the member it took, and only when it actually took
	// something: a capture that offered an empty title is not the reason the
	// meeting has none.
	for _, member := range members {
		if title := strings.TrimSpace(member.Title); meeting.Title == "" && title != "" {
			meeting.Title = title
			rests[EvidenceTitle] = restsOn(EvidenceTitle, member)
		}
		if meeting.SourceURL == "" && member.SourceURL != "" {
			meeting.SourceURL = member.SourceURL
			rests[EvidenceSourceURL] = restsOn(EvidenceSourceURL, member)
		}
		if meeting.SeriesKey == "" && member.SeriesKey != "" {
			meeting.SeriesKey = member.SeriesKey
			rests[EvidenceSeriesKey] = restsOn(EvidenceSeriesKey, member)
		}
		if summary := strings.TrimSpace(member.Summary); meeting.Summary == "" && summary != "" {
			meeting.Summary = summary
			rests[EvidenceSummary] = restsOn(EvidenceSummary, member)
		}
		if len(meeting.Participants) == 0 && len(member.Participants) > 0 {
			meeting.Participants = member.Participants
			rests[EvidenceParticipants] = restsOn(EvidenceParticipants, member)
		}
		if len(meeting.Speakers) == 0 && len(member.Speakers) > 0 {
			meeting.Speakers = member.Speakers
			rests[EvidenceSpeakers] = restsOn(EvidenceSpeakers, member)
		}
	}
}

// calendarDate is the day a human files the meeting under. An artifact whose
// instant is unknown has no date at all, which is what quarantines it.
func calendarDate(instant time.Time, zone *time.Location) string {
	if instant.IsZero() {
		return ""
	}
	return instant.In(zone).Format("2006-01-02")
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
