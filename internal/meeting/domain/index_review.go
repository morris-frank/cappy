package domain

import (
	"sort"
	"strings"
	"time"
)

// ReviewSignal is why a pair of rows is put in front of somebody to decide:
// one observation, never a score, as DuplicateSignal is.
type ReviewSignal string

// The signals ReviewPairs ranks by, strongest first. Series, source URL and
// title are Index's own (DuplicateSignal); overlap and date are read only for
// a filed transcript nothing else partners.
const (
	ReviewSeries    ReviewSignal = ReviewSignal(SignalSeries)
	ReviewSourceURL ReviewSignal = ReviewSignal(SignalSourceURL)
	// ReviewOverlap is the same date and time spans that overlap.
	ReviewOverlap ReviewSignal = "overlap"
	ReviewTitle   ReviewSignal = ReviewSignal(SignalTitle)
	// ReviewDate is the same date and nothing more: a filed transcript's
	// only candidates where it carries no instant and no title they share.
	ReviewDate ReviewSignal = "date"
)

// reviewOrder is the ranking: a shared series key, then the same date with
// overlapping times, then the same title.
var reviewOrder = []ReviewSignal{ReviewSeries, ReviewSourceURL, ReviewOverlap, ReviewTitle, ReviewDate}

// filedSource is intake's spelling of a local file, which is what a
// transcript filed through serve's page — Granular's live call — is.
const filedSource = "local-file"

// ReviewPair is two rows that may be one meeting, for a person to answer.
type ReviewPair struct {
	A, B IndexRow
	// Signals are what was observed between them, strongest first.
	Signals []ReviewSignal
	// Anchors are the capture of each side an override names, A's then B's.
	Anchors [2]string
	// Linkable says assembly would apply a link between the anchors: both
	// sides are dated, and on one date. A filed transcript dated by its
	// filer's assertion alone counts, as group counts it, so y is offered for
	// it beside a meeting of its day and for no pair across two days.
	Linkable bool
}

// ReviewPairs are the pairs a person may decide, strongest first: every pair
// Index names a candidate on a signal other than a shared artifact, and every
// filed transcript no such pair partners beside each meeting of its date. A
// pair an override in force already decides — a link or a separate naming a
// capture of each side — is left out, so a pair answered once is never asked
// again.
//
// It decides nothing. Cappy never merges a pair by resemblance: the
// operator's decision of 2026-10-30, the same day's that refused extending
// what cappy reads of Graph to find a partner. A shared artifact is not here
// because it is not a question of two meetings: it is one meeting's bytes in
// two assemblies, which Index already surfaces and a link cannot express.
func ReviewPairs(rows []IndexRow, inForce []Override) []ReviewPair {
	offers := offering{decided: decidedPairs(inForce), seen: make(map[string]bool)}
	partnered := offers.duplicates(rows)
	offers.filedSameDate(rows, partnered)
	sortReview(offers.pairs)
	return offers.pairs
}

// decidedPairs is the capture pairs a link or separate in force names, each
// unordered: a pair answered once, never asked again.
func decidedPairs(inForce []Override) map[string]bool {
	decided := make(map[string]bool)
	for _, override := range inForce {
		if (override.Kind == OverrideLink || override.Kind == OverrideSeparate) && len(override.Anchors) == 2 {
			decided[unordered(override.Anchors[0], override.Anchors[1])] = true
		}
	}
	return decided
}

// offering collects the pairs offered, each once, in the order first offered.
type offering struct {
	decided map[string]bool
	seen    map[string]bool
	pairs   []ReviewPair
}

// offer decides whether two rows become a pair: not one offered already, with
// a signal, sharing no part and undecided by an override; the lower hash is A.
func (o *offering) offer(a, b IndexRow, signals []ReviewSignal) {
	key := unordered(a.MeetingHash, b.MeetingHash)
	if o.seen[key] || len(signals) == 0 || sharesPart(a.Meeting, b.Meeting) || decidedBetween(o.decided, a.Meeting, b.Meeting) {
		return
	}
	o.seen[key] = true
	if b.MeetingHash < a.MeetingHash {
		a, b = b, a
	}
	o.pairs = append(o.pairs, ReviewPair{
		A: a, B: b, Signals: rank(signals),
		Anchors:  [2]string{anchorOf(a.Meeting), anchorOf(b.Meeting)},
		Linkable: linkable(a.Meeting, b.Meeting),
	})
}

// duplicates offers every held candidate Index names on a signal other than a
// shared artifact, overlap added where observed, and returns the rows such a
// candidate partners, offered or not.
func (o *offering) duplicates(rows []IndexRow) map[string]bool {
	byHash := make(map[string]IndexRow, len(rows))
	for _, row := range rows {
		byHash[row.MeetingHash] = row
	}
	partnered := make(map[string]bool)
	for _, row := range rows {
		for _, candidate := range row.Duplicates {
			other, held := byHash[candidate.MeetingHash]
			var signals []ReviewSignal
			for _, signal := range candidate.Signals {
				if signal != SignalSharedArtifact {
					signals = append(signals, ReviewSignal(signal))
				}
			}
			if !held || len(signals) == 0 {
				continue
			}
			partnered[row.MeetingHash], partnered[other.MeetingHash] = true, true
			if overlaps(row.Meeting, other.Meeting) {
				signals = append(signals, ReviewOverlap)
			}
			o.offer(row, other, signals)
		}
	}
	return partnered
}

// filedSameDate offers each dated filed-only row nothing partnered beside
// every other row of its date that is not filed-only, on the date, overlap and
// a shared title.
func (o *offering) filedSameDate(rows []IndexRow, partnered map[string]bool) {
	for _, row := range rows {
		if !filedOnly(row.Meeting) || partnered[row.MeetingHash] || row.Meeting.Date == "" {
			continue
		}
		for _, other := range rows {
			if other.MeetingHash == row.MeetingHash || filedOnly(other.Meeting) || other.Meeting.Date != row.Meeting.Date {
				continue
			}
			signals := []ReviewSignal{ReviewDate}
			if overlaps(row.Meeting, other.Meeting) {
				signals = append(signals, ReviewOverlap)
			}
			if title := normalize(row.Meeting.Title); title != "" && title == normalize(other.Meeting.Title) {
				signals = append(signals, ReviewTitle)
			}
			o.offer(row, other, signals)
		}
	}
}

// sortReview orders pairs by their strongest signal, then A's date newest
// first, then their hashes, stably.
func sortReview(pairs []ReviewPair) {
	sort.SliceStable(pairs, func(i, j int) bool {
		si, sj := strength(pairs[i].Signals[0]), strength(pairs[j].Signals[0])
		if si != sj {
			return si < sj
		}
		if di, dj := pairs[i].A.Meeting.Date, pairs[j].A.Meeting.Date; di != dj {
			return di > dj
		}
		return unordered(pairs[i].A.MeetingHash, pairs[i].B.MeetingHash) < unordered(pairs[j].A.MeetingHash, pairs[j].B.MeetingHash)
	})
}

// rank is signals once each, strongest first, the bare date dropped where
// anything stronger was observed.
func rank(signals []ReviewSignal) []ReviewSignal {
	have := make(map[ReviewSignal]bool, len(signals))
	for _, signal := range signals {
		have[signal] = true
	}
	out := make([]ReviewSignal, 0, len(have))
	for _, signal := range reviewOrder {
		if have[signal] && (signal != ReviewDate || len(out) == 0) {
			out = append(out, signal)
		}
	}
	return out
}

func strength(signal ReviewSignal) int {
	for i, s := range reviewOrder {
		if s == signal {
			return i
		}
	}
	return len(reviewOrder)
}

// filedOnly is a meeting every capture of which is a filed local file: a
// transcript somebody filed, Granular's among them, that no source joined.
func filedOnly(m Meeting) bool {
	if len(m.Sources) == 0 {
		return false
	}
	for _, source := range m.Sources {
		if source != filedSource {
			return false
		}
	}
	return true
}

func sharesPart(a, b Meeting) bool {
	own := partHashes(a)
	for _, part := range b.Parts {
		if part.ContentHash != "" && own[part.ContentHash] {
			return true
		}
	}
	return false
}

func decidedBetween(decided map[string]bool, a, b Meeting) bool {
	for _, x := range a.Parts {
		for _, y := range b.Parts {
			if decided[unordered(x.ContentHash, y.ContentHash)] {
				return true
			}
		}
	}
	return false
}

// anchorOf is the capture an override about this meeting names: its
// canonical transcript, else any canonical part, else its first.
func anchorOf(m Meeting) string {
	if part, ok := m.CanonicalPart(KindTranscript); ok {
		return part.ContentHash
	}
	for _, part := range m.Parts {
		if part.Canonical {
			return part.ContentHash
		}
	}
	if len(m.Parts) > 0 {
		return m.Parts[0].ContentHash
	}
	return ""
}

// linkable is group's rule for a link, read off the meetings: one known date
// on both sides. A meeting's Date is its instant's day, else the day asserted
// for an undated member (assertDate), which is the day group resolves for
// that member's capture; an undated capture joins nothing but by a link or a
// series, so an asserted meeting's anchor is the capture the day was asserted
// for, or a Teams one with an instant of that day. Requiring an instant too
// would refuse y on exactly the pair a link exists to join: a filing with no
// key and the call it recorded.
func linkable(a, b Meeting) bool {
	return a.Date != "" && a.Date == b.Date && anchorOf(a) != "" && anchorOf(b) != ""
}

// overlaps is the same date and spans that meet: each from its instant to its
// last timed utterance's end, or the instant alone where none is timed.
func overlaps(a, b Meeting) bool {
	if a.Date == "" || a.Date != b.Date || a.OccurredAt.IsZero() || b.OccurredAt.IsZero() {
		return false
	}
	aStart, aEnd := span(a)
	bStart, bEnd := span(b)
	return !aStart.After(bEnd) && !bStart.After(aEnd)
}

func span(m Meeting) (time.Time, time.Time) {
	var longest time.Duration
	for _, u := range m.Utterances {
		if u.Timed && u.End > longest {
			longest = u.End
		}
	}
	return m.OccurredAt, m.OccurredAt.Add(longest)
}

// Excerpt is where two transcripts say the most alike, as an index into
// each's utterances, for a reader to compare by eye. Display only: it decides
// nothing and no pair is offered or merged on it.
type Excerpt struct {
	A, B  int
	Found bool
}

// excerptReach bounds the alignment's walk, so a pair of long calls costs a
// page draw what two of reasonable length would.
const excerptReach = 400

// AlignedExcerpt is the pair of utterances, one from each transcript, sharing
// the most words of four letters or more, past each's opening; Found is false
// where no pair shares two.
func AlignedExcerpt(a, b []Utterance, opening int) Excerpt {
	words := func(utterances []Utterance) []map[string]bool {
		if len(utterances) > excerptReach {
			utterances = utterances[:excerptReach]
		}
		out := make([]map[string]bool, len(utterances))
		for i, u := range utterances {
			out[i] = map[string]bool{}
			for _, word := range strings.FieldsFunc(strings.ToLower(u.Text), notLetter) {
				if len(word) >= 4 {
					out[i][word] = true
				}
			}
		}
		return out
	}
	aw, bw := words(a), words(b)
	best := Excerpt{}
	most := 1
	for i := min(opening, len(aw)); i < len(aw); i++ {
		for j := min(opening, len(bw)); j < len(bw); j++ {
			shared := 0
			for word := range aw[i] {
				if bw[j][word] {
					shared++
				}
			}
			if shared > most {
				most, best = shared, Excerpt{A: i, B: j, Found: true}
			}
		}
	}
	return best
}

func notLetter(r rune) bool {
	return ('a' > r || r > 'z') && ('0' > r || r > '9') && r <= 127
}
