package theme

import "time"

// DayWidth and ClockWidth are the most cells Day and Clock answer with, so a
// column holding either is sized once rather than measured per row: a date
// is the widest day there is, wider than "yesterday" and every weekday.
const (
	DayWidth   = len("2006-01-02")
	ClockWidth = len("15:04")
)

// Day names the calendar day t falls on as a reader at now says it: "today",
// "yesterday", the weekday for the rest of the last week, and the date for
// everything else — including a t after now, which a skewed clock produces
// and which no relative word describes honestly.
//
// Both are read in now's zone, because "today" is the reader's day and not the
// source's. The difference is counted in calendar days rather than hours, so
// 23:59 yesterday is yesterday and not "today" for being a minute ago, and a
// daylight-saving change cannot move a day across the boundary.
//
// A zero t is no day at all and answers "", so a caller cannot draw an absent
// instant as 0001-01-01.
func Day(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	t = t.In(now.Location())
	switch days := calendarDays(now) - calendarDays(t); {
	case days == 0:
		return "today"
	case days == 1:
		return "yesterday"
	case days > 1 && days < 7:
		return t.Weekday().String()
	default:
		return t.Format("2006-01-02")
	}
}

// Clock is t's time of day, to the minute, in now's zone — the zone Day read
// the day in, so the two halves of one stamp cannot disagree. A zero t
// answers "": an instant nobody measured has no time to draw.
func Clock(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(now.Location()).Format("15:04")
}

// DayTime is Day and Clock on one line, for a place with no day heading above
// it to carry the day.
func DayTime(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	return Day(t, now) + " " + Clock(t, now)
}

// calendarDays is t's date as a day count, taken from its wall-clock fields
// so the zone's offset and any DST shift have already been applied.
func calendarDays(t time.Time) int {
	y, m, d := t.Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}
