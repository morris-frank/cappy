package domain

import (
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
// "[INT]  agricommander" are one title and "Zoe / Bruno " is "zoe bruno".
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

	teams := map[int]bool{}
	for i, capture := range captures {
		if capture.SourceKind == sourceTeams {
			teams[sets.find(i)] = true
		}
	}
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
