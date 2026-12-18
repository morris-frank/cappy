package domain

import (
	"sort"
	"strings"
)

// Order is how a browse list is arranged. Two, because there are two questions
// a reader opens this corpus with: "what happened lately" and "what did this
// person say".
//
// A browse order and never the index's. domain.Index emits its rows oldest
// first and must keep doing so — the index is addressed by its own bytes, so
// reordering it would rewrite a file for a corpus nothing changed — and this
// is a rule about what a reader is shown. The two cannot drift because the
// sort is applied to the rows the index produced rather than instead of them.
type Order string

const (
	// OrderNewest is the default: the most recent meeting at the top, which is
	// the one a reader of a meeting corpus is most often looking for.
	OrderNewest Order = "newest"
	// OrderSpeakers groups the corpus by who spoke, so the meetings one person
	// talked in sit together.
	OrderSpeakers Order = "speakers"
)

// Sort arranges rows for a reader, leaving the caller's slice alone.
//
// A copy rather than an in-place sort, because the rows are the projection and
// the projection has other readers in the same process: a browser that sorted
// the slice it was handed would reorder what the caller still holds.
func Sort(rows []IndexRow, order Order) []IndexRow {
	sorted := make([]IndexRow, len(rows))
	copy(sorted, rows)

	less := byRecency
	if order == OrderSpeakers {
		less = bySpeakers
	}
	sort.SliceStable(sorted, func(i, j int) bool { return less(sorted[i], sorted[j]) })
	return sorted
}

// byRecency is newest first, with the undated rows above all of them.
//
// Above rather than below, and it is a decision rather than where empty
// strings happen to sort. A row with no date has no position on a timeline at
// all, so putting it at the bottom would be a claim that it is the oldest
// thing in the corpus — which is exactly the claim quarantine exists to
// refuse. It is also the one row on this list that needs a person, and the top
// is where a reader looks.
func byRecency(row, other IndexRow) bool {
	if dated, theirs := row.Meeting.Date != "", other.Meeting.Date != ""; dated != theirs {
		return !dated
	}
	if row.Meeting.Date != other.Meeting.Date {
		return row.Meeting.Date > other.Meeting.Date
	}
	if !row.Meeting.OccurredAt.Equal(other.Meeting.OccurredAt) {
		return row.Meeting.OccurredAt.After(other.Meeting.OccurredAt)
	}
	// The hash ascending, which is the only tiebreak two documents of one
	// moment carry and is what keeps one corpus drawing in one order.
	return row.MeetingHash < other.MeetingHash
}

// bySpeakers is alphabetical by who spoke, with the meetings nobody is
// recorded as speaking in last.
//
// Last here and not first, for the reason the undated rows are first above:
// "nobody spoke" is a gap in a sort key rather than a meeting needing
// attention, and a reader who asked to sort by speaker is looking for a name.
// Ties fall through to recency, so the meetings one person spoke in are still
// newest first among themselves.
func bySpeakers(row, other IndexRow) bool {
	mine, theirs := speakerKey(row), speakerKey(other)
	if named, they := mine != "", theirs != ""; named != they {
		return named
	}
	if mine != theirs {
		return mine < theirs
	}
	return byRecency(row, other)
}

func speakerKey(row IndexRow) string {
	return strings.ToLower(strings.Join(row.Meeting.SpeakerLabels(), ", "))
}
