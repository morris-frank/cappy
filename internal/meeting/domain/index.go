package domain

import (
	"sort"
	"strings"
)

// StoredMeeting is one meeting document as the index reads it back: the meeting
// itself, the hash it is stored under, and the format version it was written
// at.
//
// Version is here because it is the only ordering a stored document carries. A
// release writes one version and never chooses (contract.SchemaVersion), so a
// higher version was written later — which is what lets the index recognise the
// v2 re-assembly of a meeting whose v1 document is still in the store, holding
// the same captures. Within one version the store says nothing about which of
// two documents came first; see Index.
type StoredMeeting struct {
	Hash    string
	Version int
	Meeting Meeting
}

// DuplicateSignal is one piece of evidence that two rows may be one meeting.
//
// Evidence, not a score. Automatic merging happens on the three hard
// identifiers and nothing else; everything a heuristic would
// catch is surfaced here for a human to answer with an override, and naming
// what was observed is what makes that answerable. A number would not be.
type DuplicateSignal string

const (
	// SignalSharedArtifact means the two documents hold a captured artifact in
	// common, so they are two assemblies over one set of captures rather than
	// two meetings. It survives to a row only where neither document
	// supersedes the other — see Index.
	SignalSharedArtifact DuplicateSignal = "shared-artifact"
	// SignalSeries means both name the same recurring series on the same date.
	SignalSeries DuplicateSignal = "series"
	// SignalSourceURL means both point at the same original.
	SignalSourceURL DuplicateSignal = "source-url"
	// SignalTitle means both carry the same title.
	//
	// The same title, not a similar one: whitespace is normalised and nothing
	// else. "The sources wrote the same title" is an observation, while "the
	// sources wrote titles I consider equivalent" is a judgement, and a
	// judgement is what an override is for.
	SignalTitle DuplicateSignal = "title"
)

// duplicateSignals is the order signals are written in, so the same corpus
// indexes to the same bytes.
var duplicateSignals = []DuplicateSignal{
	SignalSharedArtifact, SignalSeries, SignalSourceURL, SignalTitle,
}

// DuplicateCandidate is another row this one may be the same meeting as.
type DuplicateCandidate struct {
	MeetingHash string
	Signals     []DuplicateSignal
}

// IndexRow is one line of the index: one meeting, the document it was read
// from, and what a reader needs in order to decide whether to open it.
//
// The meeting travels whole rather than field by field, because the row is a
// projection of it and a copy of thirteen fields would be thirteen chances to
// project one of them differently from the note that renders the same meeting.
type IndexRow struct {
	MeetingHash string
	Label       string
	Meeting     Meeting
	Duplicates  []DuplicateCandidate
}

// Label is the legible name for this meeting: the date it is filed under and
// the source's own title for it.
//
// A projection and never an identity. It is empty for a meeting
// with neither a date nor a title, which is a real shape — a quarantined
// capture whose source stated no subject — and the index fills that in from the
// row's own key, the only thing left that distinguishes it.
//
// The vault's note filename is the other projection of these same two facts,
// and deliberately not this function: a filename is path-safe and
// length-bounded, so it strips the characters a path or a wikilink minds and
// cuts the result at 80 bytes, and a label that did either would be lying about
// the title for the sake of a filesystem nobody is asking it about.
func (m Meeting) Label() string {
	parts := make([]string, 0, 2)
	if m.Date != "" {
		parts = append(parts, m.Date)
	}
	if title := strings.Join(strings.Fields(m.Title), " "); title != "" {
		parts = append(parts, title)
	}
	return strings.Join(parts, " ")
}

// StatusReason says why the status is what it is, in one sentence.
//
// Prose here and structure in the document. The document carries availability
// per kind and no reason at all, because availability *is* the reason and a
// second prose copy of it there would be the same fact in two places; the index
// row is read without the document open and does not carry availability, so it
// needs the sentence. Derived in one place either way.
func (m Meeting) StatusReason() string {
	held := m.Availability()
	switch m.Status() {
	case StatusQuarantined:
		return "no capture resolved a date, so there is nowhere to file it"
	case StatusNeedsTranscript:
		return "a recording is held and no transcript has arrived yet"
	default:
		switch held.Recording {
		case HeldPresent:
			return "the transcript and the recording are both held"
		default:
			return "the transcript is held"
		}
	}
}

// Index projects the stored documents into index rows: one row per meeting,
// with the documents a later assembly has replaced left out, and the pairs that
// may be one meeting named on both sides.
//
// One row per *meeting*, and the store holds one object per *assembly*. A
// meeting is routinely assembled twice — Teams publishes a recording and its
// transcript at different moments, and every schema version re-writes the
// document of every meeting it re-assembles — so without a supersession rule
// the common case would put two rows in a review surface that is capped at
// roughly ten items by design (Q39).
//
// The rule is containment on the two things a document says about its own
// provenance, and it claims nothing beyond them: a document is superseded when
// another holds every capture it holds and honours every override it names, and
// is strictly larger in the captures or later in the format version. Both
// halves are needed. Captures only ever join a group, so containment of parts
// is the ordinary "the transcript arrived" case; but an operator's `separate`
// splits a group, so a document naming a correction is never superseded by one
// that does not, however many captures the second one holds.
//
// Where that leaves two documents unordered — the same captures under a
// `prefer`, or a revocation that dropped a capture again — the index says so
// instead of choosing: both are rows, and each names the other with
// SignalSharedArtifact. Surfaced, never collapsed, and the fix for the
// ambiguity is not a cleverer rule here but an ordering the documents do not
// carry today: nothing records which assembly wrote which document, so a run
// edge from the old hash to the new is what would decide it.
//
// withdrawn is every override hash a later record revoked. A document naming
// one is an assembly no pass would write today, so those hashes count for
// nothing in the containment, and a document naming one is replaced by one
// over the same captures that names none — whatever date it resolved, since
// the withdrawn override may be what moved it.
func Index(stored []StoredMeeting, withdrawn map[string]bool) []IndexRow {
	current, rows := currentRows(indexDocuments(stored, withdrawn))
	attachDuplicates(rows, current)
	return rows
}

// indexDocuments reads each stored document's comparison sets, with the
// withdrawn overrides dropped and the document marked stale for naming one,
// sorted so supersession and the candidate walk both read the documents in one
// order whatever order the store listed them in.
func indexDocuments(stored []StoredMeeting, withdrawn map[string]bool) []indexed {
	ordered := make([]indexed, 0, len(stored))
	for _, document := range stored {
		entry := indexed{
			document:  document,
			parts:     partHashes(document.Meeting),
			overrides: overrideHashes(document.Meeting),
			dated:     overridesOf(document.Meeting, OverrideDate),
			links:     overridesOf(document.Meeting, OverrideLink),
		}
		for hash := range entry.overrides {
			if withdrawn[hash] {
				delete(entry.overrides, hash)
				entry.stale = true
			}
		}
		ordered = append(ordered, entry)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].document.less(ordered[j].document) })
	return ordered
}

// currentRows keeps the documents no other supersedes, in order, and the row
// each one projects to; the two slices are index-aligned.
func currentRows(ordered []indexed) ([]indexed, []IndexRow) {
	rows := make([]IndexRow, 0, len(ordered))
	current := make([]indexed, 0, len(ordered))
	for i, candidate := range ordered {
		if supersededWithin(ordered, i) {
			continue
		}
		label := candidate.document.Meeting.Label()
		if label == "" {
			// Neither a date nor a title. The hash is the only thing left that
			// distinguishes this row, and a projection that named nothing would
			// be worse than one that names its own key.
			label = shortHash(candidate.document.Hash)
		}
		current = append(current, candidate)
		rows = append(rows, IndexRow{
			MeetingHash: candidate.document.Hash,
			Label:       label,
			Meeting:     candidate.document.Meeting,
		})
	}
	return current, rows
}

// supersededWithin reports whether any other document in ordered replaces the
// one at i.
func supersededWithin(ordered []indexed, i int) bool {
	for j, other := range ordered {
		if i != j && supersedes(other, ordered[i]) {
			return true
		}
	}
	return false
}

// attachDuplicates names, on each row, every other row that may be the same
// meeting, so a pair appears on both sides. current is index-aligned with rows.
func attachDuplicates(rows []IndexRow, current []indexed) {
	for i := range rows {
		for j := range rows {
			if i == j {
				continue
			}
			if signals := signalsBetween(current[i], current[j]); len(signals) > 0 {
				rows[i].Duplicates = append(rows[i].Duplicates, DuplicateCandidate{
					MeetingHash: rows[j].MeetingHash,
					Signals:     signals,
				})
			}
		}
	}
}

// indexed is one stored document with the two sets every comparison reads, so a
// corpus of n documents hashes its parts n times rather than n² times.
type indexed struct {
	document  StoredMeeting
	parts     map[string]bool
	overrides map[string]bool
	// dated is the overrides among them that only asserted a day.
	dated map[string]bool
	// links is the overrides among them that joined captures.
	links map[string]bool
	// stale is naming an override no longer in force.
	stale bool
}

// less orders documents by the meeting they describe and then by their own
// hash, which is the only tiebreak left for two documents describing one
// meeting.
func (s StoredMeeting) less(other StoredMeeting) bool {
	if s.Meeting.Date != other.Meeting.Date {
		return s.Meeting.Date < other.Meeting.Date
	}
	if !s.Meeting.OccurredAt.Equal(other.Meeting.OccurredAt) {
		return s.Meeting.OccurredAt.Before(other.Meeting.OccurredAt)
	}
	return s.Hash < other.Hash
}

// supersedes reports whether keep replaces drop.
//
// Two documents that share no capture are not two versions of one meeting at
// all, and the check falls out of the containment: an empty intersection cannot
// satisfy a superset. Note that this asks nothing about dates — §5's "never
// match across dates" governs *matching two meetings*, and this is one meeting
// assembled twice, established by byte identity rather than by resemblance. A
// re-assembly that resolved a better date is exactly the case that would be
// lost by qualifying it.
func supersedes(keep, drop indexed) bool {
	if !covers(keep.parts, drop.parts) || !keepsAssertions(keep, drop) {
		return false
	}
	if len(keep.parts) != len(drop.parts) {
		return len(keep.parts) > len(drop.parts)
	}
	// The same bytes: one meeting assembled twice. A later release wins. Within
	// one release, two assemblies that resolved different dates both stay, as a
	// shared-artifact pair for somebody to answer. Two on the same date used to
	// both stay too, and both claimed one note name; now the assembly holding
	// more assertions, then the one that reached more captures of those bytes,
	// then the one that resolved a time, and the hash last, so the answer never
	// depends on the store's order.
	switch {
	case keep.stale != drop.stale:
		return drop.stale
	case keep.document.Version != drop.document.Version:
		return keep.document.Version > drop.document.Version
	case drop.document.Meeting.Quarantined() && len(keep.overrides) > len(drop.overrides): // an asserted date placed it
		return true
	case keep.document.Meeting.Date != drop.document.Meeting.Date:
		return false
	case len(keep.overrides) != len(drop.overrides):
		return len(keep.overrides) > len(drop.overrides)
	case len(keep.document.Meeting.Parts) != len(drop.document.Meeting.Parts):
		return len(keep.document.Meeting.Parts) > len(drop.document.Meeting.Parts)
	case keep.document.Meeting.OccurredAt.IsZero() != drop.document.Meeting.OccurredAt.IsZero():
		return drop.document.Meeting.OccurredAt.IsZero()
	}
	return keep.document.Hash < drop.document.Hash
}

// keepsAssertions reports whether keep honours every override drop names: it
// names it too, the override is a link, or it only asserted a day and keep is
// on that day. A link only joins, so keep covering drop's captures honours it;
// keep may not name it, since a link another one already satisfied shaped
// nothing. A filing dated by its filer and then joined to its Teams call is the
// date case: Teams dates the joined meeting, so it names no date override, and
// requiring one kept the filing's own assembly as a second meeting.
func keepsAssertions(keep, drop indexed) bool {
	for hash := range drop.overrides {
		if keep.overrides[hash] || drop.links[hash] {
			continue
		}
		if !drop.dated[hash] || keep.document.Meeting.Date != drop.document.Meeting.Date {
			return false
		}
	}
	return true
}

// covers reports whether outer holds every member of inner.
func covers(outer, inner map[string]bool) bool {
	if len(inner) > len(outer) {
		return false
	}
	for member := range inner {
		if !outer[member] {
			return false
		}
	}
	return true
}

func partHashes(meeting Meeting) map[string]bool {
	hashes := make(map[string]bool, len(meeting.Parts))
	for _, part := range meeting.Parts {
		hashes[part.ContentHash] = true
	}
	return hashes
}

func overridesOf(meeting Meeting, kind OverrideKind) map[string]bool {
	hashes := map[string]bool{}
	for _, override := range meeting.Overrides {
		if override.Kind == kind {
			hashes[override.Hash] = true
		}
	}
	return hashes
}

func overrideHashes(meeting Meeting) map[string]bool {
	hashes := make(map[string]bool, len(meeting.Overrides))
	for _, override := range meeting.Overrides {
		hashes[override.Hash] = true
	}
	return hashes
}

// signalsBetween is the evidence that two rows may be one meeting, in
// duplicateSignals order.
//
// Every signal but the first is qualified by an identical date, because
// meetings never match across dates and that is absolute. The
// first is not, for the reason supersedes gives: a shared capture is not a
// resemblance between two meetings, it is one meeting's captures appearing in
// two documents, and two assemblies that resolved different dates are precisely
// the pair worth surfacing.
func signalsBetween(row, other indexed) []DuplicateSignal {
	found := make(map[DuplicateSignal]bool, len(duplicateSignals))

	for hash := range row.parts {
		if other.parts[hash] {
			found[SignalSharedArtifact] = true
			break
		}
	}

	meeting, theirs := row.document.Meeting, other.document.Meeting
	if date := meeting.Date; date != "" && date == theirs.Date {
		if key := meeting.SeriesKey; key != "" && key == theirs.SeriesKey {
			found[SignalSeries] = true
		}
		if url := meeting.SourceURL; url != "" && url == theirs.SourceURL {
			found[SignalSourceURL] = true
		}
		if title := normalize(meeting.Title); title != "" && title == normalize(theirs.Title) {
			found[SignalTitle] = true
		}
	}

	signals := make([]DuplicateSignal, 0, len(found))
	for _, signal := range duplicateSignals {
		if found[signal] {
			signals = append(signals, signal)
		}
	}
	return signals
}

func normalize(title string) string { return strings.Join(strings.Fields(title), " ") }

// shortHash is the hash in the length the vault's note names use. Eight hex
// characters distinguish the handful of documents a human ever compares by eye.
func shortHash(hash string) string {
	short := strings.TrimPrefix(hash, "sha256:")
	if len(short) > 8 {
		short = short[:8]
	}
	return short
}

// Kin are the documents that are this meeting by the rule identity already
// rests on: one assembled on the same date that holds any of the same captured
// bytes. A note records the document it was rendered from, so a note naming
// one of these is this meeting's note however it was assembled — which is what
// lets the hosted bucket's assembly adopt a note a workstation published from
// its own custody, whose identity tokens the bucket's documents cannot recover.
//
// A shared content hash and nothing weaker: never a title, a date alone or a
// file name, because a resemblance adopted here would rewrite somebody else's
// meeting's note. The date qualifies the bytes as it does in grouping, so a
// recording reused on two days claims neither day's note for the other.
//
// A note whose marioRender names a kin document is that meeting's and is
// updated in place under its own name; a title, a date or a file name only
// says where to look. A note records one identity token and a document
// recovers only hash tokens, so without this rule the bucket published 142
// second notes beside the ones this workstation had written from its own
// custody on 2026-09-24.
func Kin(meeting Meeting, stored []StoredMeeting) []string {
	if meeting.Date == "" {
		return nil
	}
	own := partHashes(meeting)
	delete(own, "")

	kin := make(map[string]bool)
	for _, document := range stored {
		if document.Meeting.Date != meeting.Date {
			continue
		}
		for _, part := range document.Meeting.Parts {
			if part.ContentHash != "" && own[part.ContentHash] {
				kin[document.Hash] = true
				break
			}
		}
	}
	return sortedKeys(kin)
}
