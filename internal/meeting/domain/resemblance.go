package domain

import (
	"hash/fnv"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Resemblance is the one join no source asserted: the operator's decision of
// 2026-11-15, once the whole corpus was hosted and every call Jamie and Teams
// both recorded showed twice in the week. Neither source names anything the
// other does: Jamie keys a meeting by its own id and the recorder's mailbox
// event, Teams by the call. So two captures from different recorders —
// Jamie against Teams or the organiser's OneDrive copy, that copy against
// Teams where their bytes differ, or two people's Jamie — are one meeting when they started within
// resemblanceWindow of each other on one date and either carry one title or
// share most of their attendees by address. Two Teams calls are never chained
// through it (joinResemblances).
//
// Two Jamie captures join only where each names its recorder and the two
// differ: one recorder restarting a call is two captures of one title
// minutes apart whose words are halves, which merging would hide.
//
// Rejected, still: a similar title or shared attendees with nothing else,
// and any window wider than a late start, because back-to-back calls with the
// same people — 27 October's LGroup follow-up and Quick debrief — would merge,
// and access derives from the attendee list. A wrong join is undone with
// `corpus override separate`, which denies it like any asserted key.
const resemblanceWindow = 15 * time.Minute

// recorders is the sources resemblance joins across, by intake's spelling.
var recorders = map[string]bool{sourceTeams: true, sourceOneDrive: true, sourceJamie: true}

const sourceOneDrive = "onedrive"

// resembles says whether two captures are one call by resemblance.
func resembles(a, b Capture, zone *time.Location) bool {
	if !recorders[a.SourceKind] || !recorders[b.SourceKind] {
		return false
	}
	if a.SourceKind == b.SourceKind {
		ra, rb := a.recorder(), b.recorder()
		if a.SourceKind != sourceJamie || ra == "" || rb == "" || ra == rb {
			return false
		}
	}
	date := calendarDate(a.OccurredAt, zone)
	if date == "" || date != calendarDate(b.OccurredAt, zone) {
		return false
	}
	if gap := a.OccurredAt.Sub(b.OccurredAt); gap > resemblanceWindow || gap < -resemblanceWindow {
		return false
	}
	if title := titleKey(a.Title); title != "" && title == titleKey(b.Title) {
		return true
	}
	return mostlySharedAttendees(a.Participants, b.Participants)
}

// recorder is the address of the attendee whose own recorder took the
// capture, "" where the source names none.
func (c Capture) recorder() string {
	for _, p := range c.Participants {
		if p.Role == "recorder" {
			return strings.ToLower(strings.TrimSpace(p.Handle))
		}
	}
	return ""
}

// titleKey folds case and punctuation, so "[INT] AgriCommander" and
// "[INT]  agricommander" are one title and "Zoe / Bram " is "zoe bram".
func titleKey(title string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}

// mostlySharedAttendees is two addresses or more in common and at least
// three in five of all of them: a source names an address, and a name grants
// nothing, so names are not compared.
func mostlySharedAttendees(a, b []Participant) bool {
	addresses := func(participants []Participant) map[string]bool {
		set := map[string]bool{}
		for _, p := range participants {
			if handle := strings.ToLower(strings.TrimSpace(p.Handle)); handle != "" {
				set[handle] = true
			}
		}
		return set
	}
	left, right := addresses(a), addresses(b)
	shared := 0
	for handle := range left {
		if right[handle] {
			shared++
		}
	}
	union := len(left) + len(right) - shared
	return shared >= 2 && shared*5 >= union*3
}

// joinResemblances joins the captures that resemble each other, after every
// asserted key, minus the pairs a separate denies, and returns which
// separates removed an edge. Pairs are walked by instant, so the outcome does
// not depend on the order a pass listed them in. A pair whose two meetings
// both already hold a Teams capture is left apart: two calls would be one.
func joinResemblances(sets unionFind, captures []Capture, zone *time.Location, denied map[string]Override) map[string]bool {
	order := make([]int, 0, len(captures))
	for i, capture := range captures {
		if recorders[capture.SourceKind] && !capture.OccurredAt.IsZero() {
			order = append(order, i)
		}
	}
	byInstant(captures, order)
	teams := teamsHeld(sets, captures)
	suppressed := map[string]bool{}
	for a, i := range order {
		for _, j := range order[a+1:] {
			if captures[j].OccurredAt.Sub(captures[i].OccurredAt) > resemblanceWindow {
				break
			}
			ri, rj := sets.find(i), sets.find(j)
			if ri == rj || teams[ri] && teams[rj] || !resembles(captures[i], captures[j], zone) {
				continue
			}
			if override, ok := denied[unordered(captures[i].ContentHash, captures[j].ContentHash)]; ok {
				suppressed[override.Hash] = true
				continue
			}
			sets.union(i, j)
			teams[sets.find(i)] = teams[ri] || teams[rj]
		}
	}
	return suppressed
}

// byInstant sorts capture indices by instant, then bytes, then intake, so a
// join's outcome does not depend on the order a pass listed them in.
func byInstant(captures []Capture, order []int) {
	sort.Slice(order, func(a, b int) bool {
		x, y := captures[order[a]], captures[order[b]]
		if !x.OccurredAt.Equal(y.OccurredAt) {
			return x.OccurredAt.Before(y.OccurredAt)
		}
		if x.ContentHash != y.ContentHash {
			return x.ContentHash < y.ContentHash
		}
		return x.IntakeID < y.IntakeID
	})
}

// teamsHeld is the sets already holding a Teams capture.
func teamsHeld(sets unionFind, captures []Capture) map[int]bool {
	teams := map[int]bool{}
	for i, capture := range captures {
		if capture.SourceKind == sourceTeams {
			teams[sets.find(i)] = true
		}
	}
	return teams
}

// joinSameWords joins two transcripts of one date that hold the same words:
// the strongest evidence two captures are one call, and the one every
// recorder and filed copy carries whatever title, attendees or start it
// names. The operator's goal of 2027-01-02, one copy per meeting, measured on
// the hosted history that day: every same-day pair sharing a tenth of its
// six-word phrases was one conversation, the closest two meetings shared a
// fiftieth (a read-out agenda), and no time window held them all — a
// recorder joining late, a Teams copy timed at publication, a file with no
// title. So no window and no title: the date and the two captures' words,
// and the guards resemblance keeps — two Teams calls are never chained, and
// a separate denies the join.
//
// Shared words are not enough where one capture also holds another
// conversation: a recorder left running from the meeting before shared half
// its words with the call. So each capture's words must run through the
// other's (contains), or one capture's through a Teams or OneDrive copy,
// which is one call's own record: a recorder that joined late.
//
// This supersedes the rejection of 2026-10-30 (seriesKey) of merging on
// transcript similarity; a shared title or roster alone still joins nothing.
func joinSameWords(sets unionFind, captures []Capture, zone *time.Location, asserted map[string]string, denied map[string]Override) map[string]bool {
	byDay := map[string][]int{}
	for i, capture := range captures {
		if day := capture.day(zone, asserted); day != "" && transcribes(capture) && len(capture.Utterances) > 0 {
			byDay[day] = append(byDay[day], i)
		}
	}
	teams := teamsHeld(sets, captures)
	suppressed := map[string]bool{}
	said := map[int]wording{}
	for _, day := range sortedMapKeys(byDay) {
		order := byDay[day]
		byInstant(captures, order)
		for _, i := range order {
			said[i] = phrases(captures[i].Utterances)
		}
		for a, i := range order {
			for _, j := range order[a+1:] {
				ri, rj := sets.find(i), sets.find(j)
				if ri == rj || teams[ri] && teams[rj] || !sameWords(captures[i], captures[j], said[i], said[j]) {
					continue
				}
				if override, ok := denied[unordered(captures[i].ContentHash, captures[j].ContentHash)]; ok {
					suppressed[override.Hash] = true
					continue
				}
				sets.union(i, j)
				teams[sets.find(i)] = teams[ri] || teams[rj]
			}
		}
	}
	return suppressed
}

// transcribes says a capture's words may join it: a transcript a recorder
// took or somebody filed.
func transcribes(c Capture) bool {
	return c.Kind == KindTranscript && (recorders[c.SourceKind] || c.SourceKind == sourceLocalFile)
}

// The same-words bar: of the shorter transcript's six-word phrases at least
// sameWordsShare percent, and never fewer than sameWordsFloor, in the other;
// and of a transcript's tenths at least containedTenths each with one
// phrase in twenty of the other's, for its words to run through the other's.
const (
	phraseWords     = 6
	sameWordsFloor  = 50
	sameWordsShare  = 10
	containedTenths = 8
	tenthShare      = 20
)

// wording is a transcript's six-word phrases, case and punctuation folded and
// each hashed: in order, and as a set.
type wording struct {
	order []uint64
	set   map[uint64]bool
}

func phrases(utterances []Utterance) wording {
	var words []string
	for _, u := range utterances {
		words = append(words, strings.Fields(titleKey(u.Text))...)
	}
	w := wording{set: map[uint64]bool{}}
	for i := 0; i+phraseWords <= len(words); i++ {
		h := fnv.New64a()
		for _, word := range words[i : i+phraseWords] {
			h.Write([]byte(word))
			h.Write([]byte{0})
		}
		w.order = append(w.order, h.Sum64())
		w.set[h.Sum64()] = true
	}
	return w
}

func sameWords(a, b Capture, wa, wb wording) bool {
	small, large := wa.set, wb.set
	if len(small) > len(large) {
		small, large = large, small
	}
	shared := 0
	for phrase := range small {
		if large[phrase] {
			shared++
		}
	}
	if shared < sameWordsFloor || shared*100 < len(small)*sameWordsShare {
		return false
	}
	inB, inA := wa.containedIn(wb), wb.containedIn(wa)
	return inB && inA || inB && callRecord(b) || inA && callRecord(a)
}

// containedIn says w's words run through other's: most tenths of w hold
// phrases other holds too.
func (w wording) containedIn(other wording) bool {
	tenths := 0
	for k := range 10 {
		part := w.order[k*len(w.order)/10 : (k+1)*len(w.order)/10]
		shared := 0
		for _, phrase := range part {
			if other.set[phrase] {
				shared++
			}
		}
		if len(part) > 0 && shared*tenthShare >= len(part) {
			tenths++
		}
	}
	return tenths >= containedTenths
}

// callRecord is a capture that is one call's own record, never a recorder's
// that may run on into the next.
func callRecord(c Capture) bool { return c.SourceKind == sourceTeams || c.SourceKind == sourceOneDrive }

// Regrouped is every held capture, not in pass, of a meeting the rules in
// force group across more than one index row: two documents a rule written
// after them would assemble as one, which no pass reaches unless one fetches
// the meeting again.
func Regrouped(held, pass []Capture, rows []IndexRow, overrides []Override, zone *time.Location) []Capture {
	if zone == nil {
		zone = time.UTC
	}
	rowOf := map[string]int{}
	for i, row := range rows {
		for _, part := range row.Meeting.Parts {
			rowOf[part.IntakeID] = i
		}
	}
	inPass := map[string]bool{}
	for _, capture := range pass {
		inPass[capture.IntakeID] = true
	}
	overrides = InForce(overrides)
	want := map[string]bool{}
	for _, grouped := range group(excluding(held, overrides), overrides, zone) {
		seen := map[int]bool{}
		for _, member := range grouped.members {
			if row, ok := rowOf[member.IntakeID]; ok {
				seen[row] = true
			}
		}
		if len(seen) < 2 {
			continue
		}
		for _, member := range grouped.members {
			want[member.IntakeID] = true
		}
	}
	var out []Capture
	for _, capture := range held {
		if want[capture.IntakeID] && !inPass[capture.IntakeID] {
			out = append(out, capture)
		}
	}
	return out
}

// joinLiveFilings joins each live filing (Capture.Live) whose meeting holds no
// recorder's capture yet to the one recorder capture of its call: the
// operator's decision of 2026-12-05 to merge Granular's calls aggressively,
// on time alone, since Granular names no address and no title a recorder
// does. Its call is the recorder capture of its date that started nearest it
// within resemblanceWindow, or else the one whose timed words span its start,
// for captions switched on late. One join per filing, so it never chains two
// recorded calls together; a denied pair is left apart and its separate
// returned as having removed an edge.
//
// Rejected: the pairwise resemblance rule, which wants a shared title or
// shared addresses Granular cannot supply, and any span join preferred over a
// near start, which would put a call's first minutes into the call before it.
func joinLiveFilings(sets unionFind, captures []Capture, zone *time.Location, denied map[string]Override) map[string]bool {
	suppressed := map[string]bool{}
	recorded := map[int]bool{}
	for i, capture := range captures {
		if recorders[capture.SourceKind] {
			recorded[sets.find(i)] = true
		}
	}
	for i, live := range captures {
		if !live.Live || recorded[sets.find(i)] {
			continue
		}
		best, bestGap := -1, time.Duration(-1)
		for j, near := range captures {
			if !recorders[near.SourceKind] {
				continue
			}
			gap := liveGap(near, live, zone)
			if gap < 0 || bestGap >= 0 && gap >= bestGap {
				continue
			}
			if override, ok := denied[unordered(live.ContentHash, near.ContentHash)]; ok {
				suppressed[override.Hash] = true
				continue
			}
			best, bestGap = j, gap
		}
		if best >= 0 {
			sets.union(i, best)
			recorded[sets.find(i)] = true
		}
	}
	return suppressed
}

// liveGap is how far the live filing live started from the recorder capture
// near, where it may be near's call: the gap within resemblanceWindow, or
// resemblanceWindow plus how far into near's timed words it started. -1 where
// live is not a live filing, the two are on different dates, or it started
// outside both.
func liveGap(near, live Capture, zone *time.Location) time.Duration {
	if !live.Live || !recorders[near.SourceKind] || near.OccurredAt.IsZero() || live.OccurredAt.IsZero() {
		return -1
	}
	if date := calendarDate(live.OccurredAt, zone); date != calendarDate(near.OccurredAt, zone) {
		return -1
	}
	gap := live.OccurredAt.Sub(near.OccurredAt)
	if gap.Abs() <= resemblanceWindow {
		return gap.Abs()
	}
	var spoken time.Duration
	for _, u := range near.Utterances {
		if u.Timed {
			spoken = max(spoken, u.End)
		}
	}
	if gap > 0 && gap <= spoken {
		return resemblanceWindow + gap
	}
	return -1
}
