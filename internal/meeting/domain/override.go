package domain

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// OverrideKind is what an operator asserted about two captures, or about one.
//
// Six kinds, and the list is closed. Three are the corrections automatic
// grouping can be wrong in. Two answer a capture assembly cannot place at all:
// date files one no source dated, and exclude says one is not a meeting. The
// sixth, withdraw, corrects an operator instead: it takes a record back and
// asserts nothing in its place — no relation, no identifier, no capture — so
// it adds no grouping rule, and without it a wrong record could only be
// revoked by asserting a replacement nobody believes. There is no kind that
// asserts a new identifier — the three hard identifiers that merge are
// complete, and an override that could add one would be a heuristic wearing an
// operator's name; an asserted date is no merge key either (Capture.mergeKeys).
type OverrideKind string

const (
	// OverrideLink says two captures are one meeting although no source said so.
	OverrideLink OverrideKind = "link"
	// OverrideSeparate says an automatic grouping is wrong. It denies one
	// source-asserted key and nothing else — see Override.Validate for the
	// bytes it cannot deny.
	OverrideSeparate OverrideKind = "separate"
	// OverridePrefer says which capture is canonical within its kind, in
	// place of the order assembly would otherwise have taken.
	OverridePrefer OverrideKind = "prefer"
	// OverrideWithdraw takes back the record its Revokes names, and is
	// otherwise inert: assembly reads no withdraw.
	OverrideWithdraw OverrideKind = "withdraw"
	// OverrideDate files a capture no source dated under the day Date names.
	// It places a quarantined meeting and nothing else: a date any capture
	// resolved outranks it, and the sidecar never learns it. With a Time it
	// asserts the start itself, and outranks every capture's.
	OverrideDate OverrideKind = "date"
	// OverrideExclude says a capture is not a meeting: it assembles into
	// nothing and its documents leave the index, while its bytes stay in
	// custody.
	OverrideExclude OverrideKind = "exclude"
)

// The ways an override is refused. Each is an operator's mistake rather than a
// failure, which is why they are sentinels a command can turn into a message
// naming what to fix.
var (
	// ErrOverrideKind names a kind that is not one of the six.
	ErrOverrideKind = errors.New("meeting: unknown override kind")
	// ErrOverrideRevokes is a withdraw naming no record, or naming one by
	// something that is not a record's hash.
	ErrOverrideRevokes = errors.New("meeting: a withdraw names the override it takes back by hash")
	// ErrOverrideDate is a date override naming no calendar day, or a day on
	// any other kind.
	ErrOverrideDate = errors.New("meeting: a date override names one day as YYYY-MM-DD, and an optional start as HH:MM, and no other kind names either")
	// ErrOverrideAnchors names the wrong number of anchors for the kind.
	ErrOverrideAnchors = errors.New("meeting: wrong number of anchors for this override kind")
	// ErrOverrideAnchorShape names an anchor that is not a content hash.
	ErrOverrideAnchorShape = errors.New("meeting: an override anchor is a captured artifact's content hash")
	// ErrOverrideIdenticalBytes is the one absolute here: a separate cannot
	// split identical bytes. Identical content hashes are byte identity rather
	// than a heuristic somebody could be wrong about, so there is nothing there
	// for an operator to deny.
	ErrOverrideIdenticalBytes = errors.New("meeting: a separate override cannot split identical bytes")
)

// contentHashPattern is the shape an anchor has to have. Checked here rather
// than trusted, because an anchor that is nearly a hash — a bare hex digest, a
// truncated one — matches no capture and the override then does nothing at all,
// silently, which is the failure an operator has no way to see.
var contentHashPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// Override is one operator assertion about how captures relate.
//
// Anchored on captured-artifact content hashes, never on meeting-document
// hashes: a document's hash changes every time the meeting is re-assembled, so
// an override anchored on one would come loose the first time a transcript
// arrived for a recording it had already corrected. The captures are the
// durable thing: identical bytes are the same object, always.
//
// The record is immutable and the store is append-only, so a change of mind is
// a new record naming the one it supersedes in Revokes rather than an edit —
// which is what keeps "what did cappy believe last Tuesday" answerable.
type Override struct {
	// Hash is the record's own content hash: its identity, its address, and
	// what a later record's Revokes names. Assigned by the store on write and
	// recomputed on read; a record cannot contain it.
	Hash string

	Kind OverrideKind
	// Anchors are the captures this override is about, as content hashes: two
	// for link and separate, one for prefer, date and exclude, none for
	// withdraw.
	Anchors []string
	// Date is the calendar day a date override asserts, as YYYY-MM-DD, and
	// empty on every other kind.
	Date string
	// Time is the start a date override may assert on Date, as HH:MM in the
	// operator's zone.
	Time string
	// Reason is optional: the reason a person records a correction is that
	// they wanted it, and AssertedBy, RecordedAt and RunID say who and when.
	Reason string
	// Revokes is the Hash of the record this one supersedes, empty for a fresh
	// assertion.
	Revokes string

	// RecordedAt and RunID are when this was written and by which run. The run
	// log is the audit trail — there is no second one — and RunID is the edge
	// into it.
	RecordedAt time.Time
	RunID      string
	// AssertedBy is the reader who asserted it where a surface knew one (a
	// page behind IAP or serve --operator's); empty from a terminal, whose
	// run is its only witness.
	AssertedBy string
}

// AppliedOverride is one override as the meeting document carries it: enough
// for a reader to see that a human shaped this document and why, and to go and
// read the record itself.
//
// Not the whole Override, because the rest of it is about captures rather than
// about this meeting: a reader holding the document already has the parts, and
// the anchors would be the same hashes twice.
type AppliedOverride struct {
	Hash   string
	Kind   OverrideKind
	Reason string
}

// Applied renders this override as the document carries it.
func (o Override) Applied() AppliedOverride {
	return AppliedOverride{Hash: o.Hash, Kind: o.Kind, Reason: o.Reason}
}

// anchorCount is how many captures each kind is about. A map rather than a
// switch so that adding a kind without saying how many captures it names does
// not compile into "zero".
var anchorCount = map[OverrideKind]int{
	OverrideLink:     2,
	OverrideSeparate: 2,
	OverridePrefer:   1,
	OverrideWithdraw: 0,
	OverrideDate:     1,
	OverrideExclude:  1,
}

// Validate reports whether this override is one cappy will store.
//
// Every check here is about the record alone. Whether the anchors name captures
// cappy actually holds is not checkable at this point and deliberately not
// required: an operator correcting a grouping they saw yesterday may record it
// before the next refresh runs, and refusing an override for captures not yet
// present would make the correction depend on the order two commands ran in.
func (o Override) Validate() error {
	want, known := anchorCount[o.Kind]
	if !known {
		return fmt.Errorf("%w: %q", ErrOverrideKind, o.Kind)
	}
	if o.Kind == OverrideWithdraw && !contentHashPattern.MatchString(o.Revokes) {
		return fmt.Errorf("%w: given %q", ErrOverrideRevokes, o.Revokes)
	}
	if _, err := time.Parse(time.DateOnly, o.Date); (o.Kind == OverrideDate) != (err == nil) {
		return fmt.Errorf("%w: %s given %q", ErrOverrideDate, o.Kind, o.Date)
	}
	if _, err := time.Parse("15:04", o.Time); o.Time != "" && (o.Kind != OverrideDate || err != nil) {
		return fmt.Errorf("%w: %s given %q", ErrOverrideDate, o.Kind, o.Time)
	}
	if len(o.Anchors) != want {
		return fmt.Errorf("%w: %s takes %d, given %d", ErrOverrideAnchors, o.Kind, want, len(o.Anchors))
	}
	for _, anchor := range o.Anchors {
		if !contentHashPattern.MatchString(anchor) {
			return fmt.Errorf("%w: %q", ErrOverrideAnchorShape, anchor)
		}
	}
	if want == 2 && o.Anchors[0] == o.Anchors[1] {
		if o.Kind == OverrideSeparate {
			return fmt.Errorf("%w: %s", ErrOverrideIdenticalBytes, o.Anchors[0])
		}
		return fmt.Errorf("%w: %s names one capture twice", ErrOverrideAnchors, o.Kind)
	}
	return nil
}

// Relation is what two overrides have to share to be the same assertion: the
// kind, and the captures, in either order. It is what the store refuses a
// second in-force copy of — a relation asserted twice is one belief, and two
// records of it would have to be revoked twice. A withdraw's relation is the
// record it takes back, which is all it asserts.
func (o Override) Relation() string {
	if o.Kind == OverrideWithdraw {
		return string(o.Kind) + "\x00" + o.Revokes
	}
	anchors := append([]string{}, o.Anchors...)
	sort.Strings(anchors)
	return string(o.Kind) + "\x00" + strings.Join(anchors, "\x00")
}

// InForce drops the overrides a later record revoked, and returns the rest
// sorted by hash.
//
// Revocation is by hash and transitive by construction: a record naming a
// revoked record's hash revokes something already gone, which is harmless and
// leaves the chain's newest assertion standing. A record naming a hash the
// store does not hold revokes nothing and stands on its own — the store is
// append-only and a missing target means the operator mistyped a hash, not that
// this record should vanish too.
func InForce(overrides []Override) []Override {
	revoked := make(map[string]bool, len(overrides))
	for _, override := range overrides {
		if override.Revokes != "" {
			revoked[override.Revokes] = true
		}
	}

	out := make([]Override, 0, len(overrides))
	for _, override := range overrides {
		if !revoked[override.Hash] {
			out = append(out, override)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Hash < out[j].Hash })
	return out
}

// excluding drops the captures an exclude in force names, before anything
// groups them: a capture that is not a meeting neither forms one nor joins one.
func excluding(captures []Capture, overrides []Override) []Capture {
	excluded := excludedHashes(overrides)
	if len(excluded) == 0 {
		return captures
	}
	out := make([]Capture, 0, len(captures))
	for _, capture := range captures {
		if !excluded[capture.ContentHash] {
			out = append(out, capture)
		}
	}
	return out
}

// Excluding drops every stored document holding a capture an exclude in force
// names, so the index files none of them. The documents stay in the store, as
// the bytes stay in custody: a withdraw brings them back.
func Excluding(stored []StoredMeeting, overrides []Override) []StoredMeeting {
	excluded := excludedHashes(InForce(overrides))
	if len(excluded) == 0 {
		return stored
	}
	out := make([]StoredMeeting, 0, len(stored))
	for _, document := range stored {
		if !slices.ContainsFunc(document.Meeting.Parts, func(p Part) bool { return excluded[p.ContentHash] }) {
			out = append(out, document)
		}
	}
	return out
}

// ExcludedBecause is the reason of an exclude in force naming one of
// meeting's captures, empty where none does.
func ExcludedBecause(meeting Meeting, overrides []Override) string {
	for _, override := range InForce(overrides) {
		if override.Kind == OverrideExclude && slices.ContainsFunc(meeting.Parts, func(p Part) bool { return p.ContentHash == override.Anchors[0] }) {
			return override.Reason
		}
	}
	return ""
}

func excludedHashes(overrides []Override) map[string]bool {
	excluded := make(map[string]bool)
	for _, override := range overrides {
		if override.Kind == OverrideExclude {
			excluded[override.Anchors[0]] = true
		}
	}
	return excluded
}

// assertDate files a meeting under the day a date override in force names for
// one of its members, and returns applied with that override added. A day
// alone files only a meeting no capture dated; a day with a time is the
// operator's reading of the start, which outranks every capture's, and drops
// the date evidence the captures gave. The lowest hash wins where two
// members are each given one, a timed one before any day alone, for the
// determinism Assemble owes.
func assertDate(meeting *Meeting, members []Capture, overrides []Override, applied []Override, zone *time.Location, rests map[EvidenceField]Evidence) []Override {
	for _, timed := range []bool{true, false} {
		for _, override := range overrides {
			if override.Kind != OverrideDate || (override.Time != "") != timed || !slices.ContainsFunc(members, func(c Capture) bool { return c.ContentHash == override.Anchors[0] }) {
				continue
			}
			if !timed {
				if meeting.Date != "" {
					return applied
				}
				meeting.Date, meeting.DateSource, meeting.DatePrecision = override.Date, DateSourceAsserted, DatePrecisionDate
				return append(applied, override)
			}
			at, err := time.ParseInLocation("2006-01-02 15:04", override.Date+" "+override.Time, zone)
			if err != nil {
				continue
			}
			meeting.Date, meeting.OccurredAt, meeting.DateSource, meeting.DatePrecision = override.Date, at, DateSourceAsserted, DatePrecisionDateTime
			delete(rests, EvidenceDate)
			return append(applied, override)
		}
	}
	return applied
}
