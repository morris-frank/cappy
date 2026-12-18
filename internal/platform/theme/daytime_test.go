package theme_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// Each boundary is a calendar day in the reader's zone, never a 24-hour span:
// a minute before midnight is yesterday, six days back is still a weekday, and
// the seventh is a date.
func TestADayIsNamedRelativeToTheReadersCalendar(t *testing.T) {
	t.Parallel()
	amsterdam, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		t.Skip("no zone database:", err)
	}
	// A Wednesday, just after midnight, so "a minute ago" is yesterday.
	now := time.Date(2026, 9, 23, 0, 1, 0, 0, amsterdam)

	cases := []struct {
		name string
		at   time.Time
		want string
	}{
		{"this very minute", now, "today"},
		{"later today", time.Date(2026, 9, 23, 23, 59, 0, 0, amsterdam), "today"},
		{"a minute ago", time.Date(2026, 9, 22, 23, 59, 0, 0, amsterdam), "yesterday"},
		{"the start of yesterday", time.Date(2026, 9, 22, 0, 0, 0, 0, amsterdam), "yesterday"},
		{"two days back", time.Date(2026, 9, 21, 12, 0, 0, 0, amsterdam), "Monday"},
		{"six days back", time.Date(2026, 9, 17, 12, 0, 0, 0, amsterdam), "Thursday"},
		{"seven days back", time.Date(2026, 9, 16, 12, 0, 0, 0, amsterdam), "2026-09-16"},
		{"tomorrow, from a skewed clock", time.Date(2026, 9, 24, 9, 0, 0, 0, amsterdam), "2026-09-24"},
		// 22:30 UTC on the 22nd is 00:30 on the 23rd here: the reader's day.
		{"an instant stated in another zone", time.Date(2026, 9, 22, 22, 30, 0, 0, time.UTC), "today"},
	}
	for _, c := range cases {
		if got := theme.Day(c.at, now); got != c.want {
			t.Errorf("%s: Day = %q, want %q", c.name, got, c.want)
		}
	}
}

// A daylight-saving change makes one calendar day 23 or 25 hours long, and
// neither may push a day across the boundary.
func TestADaylightSavingChangeMovesNoDay(t *testing.T) {
	t.Parallel()
	amsterdam, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		t.Skip("no zone database:", err)
	}
	// The clocks went back at 03:00 on 2026-10-25.
	now := time.Date(2026, 10, 26, 0, 30, 0, 0, amsterdam)
	if got := theme.Day(time.Date(2026, 10, 25, 0, 10, 0, 0, amsterdam), now); got != "yesterday" {
		t.Errorf("across the change Day = %q, want yesterday", got)
	}
}

// The clock is read in the zone the day was, so one stamp cannot say one day
// and another's time.
func TestTheClockIsReadInTheZoneTheDayIs(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 9, 23, 12, 0, 0, 0, time.FixedZone("CEST", 2*60*60))
	at := time.Date(2026, 9, 22, 22, 30, 0, 0, time.UTC)

	if got := theme.DayTime(at, now); got != "today 00:30" {
		t.Errorf("DayTime = %q, want %q", got, "today 00:30")
	}
}

// An instant nobody measured is drawn as nothing rather than as year one.
func TestAZeroInstantHasNoDayAndNoTime(t *testing.T) {
	t.Parallel()
	now := time.Now()
	for name, got := range map[string]string{
		"Day":     theme.Day(time.Time{}, now),
		"Clock":   theme.Clock(time.Time{}, now),
		"DayTime": theme.DayTime(time.Time{}, now),
	} {
		if got != "" {
			t.Errorf("%s of a zero instant = %q, want nothing", name, got)
		}
	}
}

// DayWidth and ClockWidth are what a column is sized by, so no answer over a
// whole year may be wider than they say — measured in cells, as a terminal
// draws it.
func TestNoDayOrClockIsWiderThanItsColumn(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 9, 23, 12, 0, 0, 0, time.UTC)
	for offset := -400; offset <= 2; offset++ {
		at := now.AddDate(0, 0, offset).Add(time.Duration(offset) * 7 * time.Minute)
		if got := theme.Cells(theme.Day(at, now)); got > theme.DayWidth {
			t.Errorf("Day(%s) is %d cells, more than DayWidth %d", at, got, theme.DayWidth)
		}
		if got := theme.Cells(theme.Clock(at, now)); got != theme.ClockWidth {
			t.Errorf("Clock(%s) is %d cells, want ClockWidth %d", at, got, theme.ClockWidth)
		}
	}
}
