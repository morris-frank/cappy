package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// A subscription's quota as the vendor states it, which is the difference this
// type exists to draw. Exhausted() below infers a limit from a phrase in what
// an agent printed on its way out — it is a guess, and it arrives after the
// launch it describes has already failed. A Quota is a reading: it was asked
// for, it is about the account rather than about one process's last eight
// kilobytes, and it is available BEFORE a launch, which is what lets the
// rotation move on before a limit lands rather than after.
//
// Nothing here interprets a plan or predicts what the next launch will cost.
// Every field was stated by whatever was read.

// QuotaSpent is the utilization at which a window has nothing left.
//
// It is exactly 1 and not a margin below it on purpose: a lower threshold
// would be cappy guessing how much of the window the next launch needs, which
// is the kind of inference this type exists to replace. A window at 0.99 is
// one cappy will use and may hit the limit on, and the phrase match is still
// there for that.
const QuotaSpent = 1.0

// QuotaWindowKind is which of a subscription's limits a window belongs to. The
// vendor's own key is kept in Name; this is the classification cappy reasons
// about, so a window it has never seen before is carried rather than dropped.
type QuotaWindowKind string

const (
	// QuotaSession is the short rolling window a working session spends.
	QuotaSession QuotaWindowKind = "session"
	// QuotaWeekly is the longer window, which may be stated per model.
	QuotaWeekly QuotaWindowKind = "weekly"
	// QuotaOther is a window cappy does not recognise. It still counts
	// towards being spent: a limit cappy cannot name is still a limit, and
	// dropping it would report a parked subscription as having room.
	QuotaOther QuotaWindowKind = "other"
)

// QuotaWindow is one of a subscription's limits and how much of it is gone.
type QuotaWindow struct {
	// Name is the vendor's own key for this window, kept verbatim so a
	// reading can be traced back to the bytes it was parsed from.
	Name string
	Kind QuotaWindowKind
	// Model is which model this window constrains, empty where it constrains
	// all of them.
	Model string
	// Utilization is the share of the window already spent, 0 to 1. Values
	// above 1 are possible and are not clamped: a vendor reporting 1.2 is
	// stating something, and rounding it to "full" would lose it.
	Utilization float64
	// ResetsAt is when the window refills, zero where the source stated none
	// — which is not the same as never.
	ResetsAt time.Time
}

// Spent reports whether this window has nothing left.
func (w QuotaWindow) Spent() bool { return w.Utilization >= QuotaSpent }

// Quota is everything one reading said about one subscription.
type Quota struct {
	Windows []QuotaWindow
	// ReadAt is when the reading was taken. A quota is a measurement and
	// measurements go stale; MaxReadingAge is how fast.
	ReadAt time.Time
	// Spend is the account's metered spend, zero where none was stated.
	Spend Spend
	// Source is who took the reading: empty for this process's own ask,
	// SourceDesk for one measured on a desk and pushed here. A reading taken
	// elsewhere is evidence about the account, never this process's own.
	Source string `json:"source,omitempty"`
}

// SourceDesk is a reading a desk measured with its own login and pushed.
const SourceDesk = "desk"

// Fresh is a reading this process took itself under MaxReadingAge ago: one
// it may rank on as a measurement of now.
func (q Quota) Fresh(now time.Time) bool {
	return q.Known() && q.Source == "" && !q.ReadAt.IsZero() && now.Sub(q.ReadAt) <= MaxReadingAge
}

// AsOf is the reading as it stands at now. Each window holds until its own
// ResetsAt, independently, and past it is known empty as of the reset — so a
// reading whose every window has reset is still known, all empty, keeping its
// ReadAt and Source: stale, never fresh. A reading that is not Fresh drops the
// windows that stated no reset, which nothing bounds; left with none, it says
// nothing about now, and ok is false.
func (q Quota) AsOf(now time.Time) (Quota, bool) {
	fresh := q.Fresh(now)
	windows := make([]QuotaWindow, 0, len(q.Windows))
	for _, w := range q.Windows {
		switch {
		case w.ResetsAt.IsZero() && !fresh:
			continue
		case !w.ResetsAt.IsZero() && !now.Before(w.ResetsAt):
			w.Utilization = 0
		}
		windows = append(windows, w)
	}
	q.Windows = windows
	return q, q.Known()
}

// Spend is what an account has spent against the limit its owner set.
type Spend struct {
	Used, Limit float64
	Currency    string
}

// Capped is a spend at or over its limit: nothing more can be spent until
// somebody raises it, exactly as nothing can in a spent window.
func (s Spend) Capped() bool { return s.Limit > 0 && s.Used >= s.Limit }

// Known reports whether anything was read at all. The zero Quota is not "a
// subscription with nothing spent" — it is no reading, which is what a
// subscription cappy holds no token for has.
func (q Quota) Known() bool { return len(q.Windows) > 0 }

// Spent reports whether any window is out. Any, and not the session window
// alone: a weekly limit stops the next launch exactly as a session limit does,
// and which one bit is what Constraining answers.
func (q Quota) Spent() bool {
	for _, w := range q.Windows {
		if w.Spent() {
			return true
		}
	}
	return false
}

// Constraining is the window closest to its limit — the one that decides
// whether this subscription can take the next launch.
func (q Quota) Constraining() (QuotaWindow, bool) {
	var worst QuotaWindow
	found := false
	for _, w := range q.Windows {
		if !found || w.Utilization > worst.Utilization {
			worst, found = w, true
		}
	}
	return worst, found
}

// Remaining is the share of the constraining window still available, 0 where
// it is spent. It is what a bar draws, and it is the reading's own number
// rather than an estimate of how many launches are left.
func (q Quota) Remaining() float64 {
	worst, ok := q.Constraining()
	if !ok {
		return 0
	}
	switch {
	case worst.Utilization < 0:
		return 1
	case worst.Utilization > 1:
		return 0
	default:
		return 1 - worst.Utilization
	}
}

// SpentUntil is when the last of the spent windows refills, or zero where none
// is spent or none stated a reset.
//
// The latest and not the earliest: a subscription with a session window back
// in ten minutes and a weekly one back on Monday has nothing until Monday, and
// resting it for ten minutes would spend a launch rediscovering that.
func (q Quota) SpentUntil() time.Time {
	var until time.Time
	for _, w := range q.Windows {
		if w.Spent() && w.ResetsAt.After(until) {
			until = w.ResetsAt
		}
	}
	return until
}

// String renders the reading for a run record and a log line: every window,
// worst first, as the share spent. It is the whole of what a reader needs to
// see a rotation move — a launch that says `session 100%` beside the next one
// that says `session 12%` under another name is the rotation happening, said
// in the one place a person looks.
//
// The zero Quota renders empty rather than as zeros, because no reading and a
// fresh subscription must not read the same.
func (q Quota) String() string {
	if !q.Known() {
		return ""
	}
	windows := append([]QuotaWindow{}, q.Windows...)
	sort.SliceStable(windows, func(i, j int) bool { return windows[i].Utilization > windows[j].Utilization })
	parts := make([]string, 0, len(windows))
	for _, w := range windows {
		parts = append(parts, fmt.Sprintf("%s %.0f%%", w.Label(), w.Utilization*100))
	}
	return strings.Join(parts, ", ")
}

// Label names a window the way a person would say it: the kind, and the model
// where the window is one model's.
func (w QuotaWindow) Label() string {
	if w.Model == "" {
		return string(w.Kind)
	}
	return string(w.Kind) + "/" + w.Model
}
