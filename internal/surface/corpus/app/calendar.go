package app

import (
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// calendar is one month, or one week, of the meetings List answered, drawn
// by each one's date, as its record states it. An entry with no date is
// quarantined: listed beside the grid and never placed, not even on the day
// it was captured.
//
// A month is drawn as an agenda unless its presentation asks for the grid:
// its dated days newest first, each a date token beside its meetings. The
// presentation is its own parameter, `calendar=grid`, and not a third unit,
// so a week carries it without drawing it and gives it back to the month it
// switches to; the agenda is the default and so is never spelled in a link.
type calendar struct {
	// Label names what the grid spans, Unit whether a month or a week, and
	// Prev and Next step one Unit under the same filter and presentation.
	Label, Unit string
	Prev, Next  string
	// Switch is the other view, named by SwitchTo: a month's first whole
	// week, or the month a week's Thursday falls in.
	Switch, SwitchTo string
	// Grid is whether a month is drawn as its grid rather than its agenda,
	// and Present the same month the other way, named by PresentAs.
	Grid               bool
	Present, PresentAs string
	// Today is the Unit holding today, under the same filter.
	Today string
	Weeks [][]calendarDay
	// base is the page every link above stays on: the index's "./", or
	// "meetings" for the calendar drawn as a page of its own.
	base string
	// Quarantined are the meetings with no date, each linked to its page.
	Quarantined []event
}
type calendarDay struct {
	Date string
	Day  int
	// Weekday and Month are the date token's words, "Wed" and "Oct".
	Weekday, Month string
	InMonth        bool
	// Today marks the day the page was drawn on, in UTC.
	Today  bool
	Events []event
}

// event is a meeting as a calendar chip: its time, where its record holds
// one, its title without the date the day already says, Kind, how its date
// was established — "measured", "derived", or "pending" while a held
// recording waits for its transcript — the chip's style and its key's, and
// People, how many its attendee list names by handle, and Named how many its
// transcript's filer named, never counted as attendees. Origin is the source
// label its transcript's filer recorded, drawn as a label, and Sources what
// it was assembled from, drawn as their icons in the chip's corner and never
// as claims. What cappy holds of it is its page's to say, not its chip's.
//
// Href is where it opens, beside the listing it is drawn in, and Open whether
// it is the meeting open there (link).
type event struct {
	Locator, Time, Title, Kind, Origin string
	People, Named                      int
	Sources                            []string
	Excluded                           *Exclusion
	Approximate                        bool
	Href                               string
	Open                               bool
}

// link points each meeting at its opening beside the listing v draws.
func (c *calendar) link(v pageView) {
	mark := func(e *event) {
		e.Href, e.Open = v.OpenHref(e.Locator), e.Locator == v.Open
	}
	for _, week := range c.Weeks {
		for _, day := range week {
			for i := range day.Events {
				mark(&day.Events[i])
			}
		}
	}
	for i := range c.Quarantined {
		mark(&c.Quarantined[i])
	}
}

func eventOf(entry Entry) event {
	kind := string(entry.DateClaim)
	if entry.NeedsTranscript {
		kind = "pending"
	}
	return event{Locator: entry.Locator, Time: entry.Time, Title: entry.RowTitle(), Kind: kind, Origin: entry.Origin, People: len(entry.Participants), Named: entry.Named, Sources: entry.Sources, Excluded: entry.Excluded, Approximate: entry.Approximate}
}

// dated is whether entry carries a date a calendar can place it on.
func dated(entry Entry) bool {
	_, err := time.Parse(time.DateOnly, entry.Date)
	return err == nil
}

// presentation is how a month is drawn: "" its agenda, the default, or
// "grid". A week is drawn one way and only carries it.
type presentation string

const (
	agenda presentation = ""
	grid   presentation = "grid"
)

// presentationOf reads the calendar parameter, and false where it names
// neither; "agenda" is accepted as the default it already is.
func presentationOf(value string) (presentation, bool) {
	switch value {
	case "", "agenda":
		return agenda, true
	case "grid":
		return grid, true
	}
	return agenda, false
}

// newCalendar draws month, Monday first, linking its neighbours on base under
// f and as.
func newCalendar(base string, entries []Entry, month time.Time, f filter, as presentation) *calendar {
	byDay, quarantined := placed(entries)
	firstMonday := month.AddDate(0, 0, (8-int(month.Weekday()))%7)
	at := month.Format("2006-01")
	cal := &calendar{
		Label: month.Format("January 2006"), Unit: "month",
		Prev:   calendarHref(base, "month", month.AddDate(0, -1, 0).Format("2006-01"), f, as),
		Next:   calendarHref(base, "month", month.AddDate(0, 1, 0).Format("2006-01"), f, as),
		Switch: calendarHref(base, "week", firstMonday.Format(time.DateOnly), f, as), SwitchTo: "week",
		Grid:    as == grid,
		Present: calendarHref(base, "month", at, f, grid), PresentAs: "grid",
		Quarantined: quarantined, base: base,
	}
	if cal.Grid {
		cal.Present, cal.PresentAs = calendarHref(base, "month", at, f, agenda), "agenda"
	}
	day := month.AddDate(0, 0, -(int(month.Weekday())+6)%7)
	for day.Before(month.AddDate(0, 1, 0)) {
		cal.Weeks = append(cal.Weeks, weekOf(byDay, day, month.Month()))
		day = day.AddDate(0, 0, 7)
	}
	return cal
}

// newWeekCalendar draws the week holding day, its work days and its weekend
// as workWeek keeps it, carrying as to its neighbours and its month, each on
// base.
func newWeekCalendar(base string, entries []Entry, day time.Time, f filter, as presentation) *calendar {
	byDay, quarantined := placed(entries)
	monday := day.AddDate(0, 0, -(int(day.Weekday())+6)%7)
	thursday := monday.AddDate(0, 0, 3)
	return &calendar{
		Label: weekLabel(monday, time.Now()), Unit: "week",
		Prev:   calendarHref(base, "week", monday.AddDate(0, 0, -7).Format(time.DateOnly), f, as),
		Next:   calendarHref(base, "week", monday.AddDate(0, 0, 7).Format(time.DateOnly), f, as),
		Switch: calendarHref(base, "month", thursday.Format("2006-01"), f, as), SwitchTo: "month",
		Grid:        as == grid,
		Weeks:       [][]calendarDay{workWeek(weekOf(byDay, monday, 0))},
		Quarantined: quarantined, base: base,
	}
}

// weekLabel is the week from monday as every date is drawn (web.PrettyDate):
// "Nov 23 – 29" within a month, "Sep 28 – Oct 4" across one, the year after
// either where it is not now's.
func weekLabel(monday, now time.Time) string {
	sunday := monday.AddDate(0, 0, 6)
	if monday.Month() != sunday.Month() {
		return web.PrettyDate(monday, false, now) + " – " + web.PrettyDate(sunday, false, now)
	}
	label := monday.Format("Jan 2") + " – " + sunday.Format("2")
	if monday.Year() != now.Year() {
		label += monday.Format(", 2006")
	}
	return label
}

// placed buckets each dated entry's chip by its day, and quarantines the rest.
func placed(entries []Entry) (byDay map[string][]event, quarantined []event) {
	byDay = map[string][]event{}
	for _, entry := range entries {
		if !dated(entry) {
			quarantined = append(quarantined, eventOf(entry))
			continue
		}
		byDay[entry.Date] = append(byDay[entry.Date], eventOf(entry))
	}
	// A day reads earliest first; a meeting with no time is unknown, not
	// midnight, so it follows the timed ones.
	for _, events := range byDay {
		slices.SortStableFunc(events, func(a, b event) int {
			switch {
			case a.Time == b.Time:
				return 0
			case a.Time == "":
				return 1
			case b.Time == "":
				return -1
			}
			return strings.Compare(a.Time, b.Time)
		})
	}
	return byDay, quarantined
}

// weekOf is the seven days from monday; a day outside month is drawn out of
// it, and with month zero every day is in.
func weekOf(byDay map[string][]event, monday time.Time, month time.Month) []calendarDay {
	var week []calendarDay
	for i := range 7 {
		day := monday.AddDate(0, 0, i)
		date := day.Format(time.DateOnly)
		week = append(week, calendarDay{Date: date, Day: day.Day(), Weekday: day.Format("Mon"), Month: day.Format("Jan"), InMonth: month == 0 || day.Month() == month, Events: byDay[date]})
	}
	return week
}

// workWeek is week, Monday to Sunday, cut to Monday to Friday: Saturday is
// kept where a meeting falls on Saturday or Sunday, and Sunday where one falls
// on Sunday, so the weekend is never a column of nothing.
func workWeek(week []calendarDay) []calendarDay {
	switch {
	case len(week[6].Events) > 0:
		return week
	case len(week[5].Events) > 0:
		return week[:6]
	}
	return week[:5]
}

// Agenda is the month's own days that hold a meeting, newest first, so the
// latest is read first, each day's meetings as placed, its earliest first:
// the grid's days, so today is marked alike, without the empty ones or its
// neighbours'.
func (c *calendar) Agenda() []calendarDay {
	var days []calendarDay
	for _, week := range c.Weeks {
		for _, day := range week {
			if day.InMonth && len(day.Events) > 0 {
				days = append(days, day)
			}
		}
	}
	slices.Reverse(days)
	return days
}

// at marks today's day, where the grid holds it, and links the Unit holding
// it under f, drawn as the calendar is.
func (c *calendar) at(today time.Time, f filter) {
	as := agenda
	if c.Grid {
		as = grid
	}
	if c.Unit == "week" {
		c.Today = calendarHref(c.base, "week", today.Format(time.DateOnly), f, as)
	} else {
		c.Today = calendarHref(c.base, "month", today.Format("2006-01"), f, as)
	}
	for _, week := range c.Weeks {
		for i := range week {
			week[i].Today = week[i].Date == today.Format(time.DateOnly)
		}
	}
}

// newestMonth is the month of the newest dated entry, and false where none
// carries a date.
func newestMonth(entries []Entry) (time.Time, bool) {
	var newest time.Time
	for _, entry := range entries {
		if date, err := time.Parse(time.DateOnly, entry.Date); err == nil && date.After(newest) {
			newest = date
		}
	}
	return time.Date(newest.Year(), newest.Month(), 1, 0, 0, 0, 0, time.UTC), !newest.IsZero()
}

// The reader's volume decides how the Meetings page opens when it is asked
// nothing. A week is seven columns, worth reading as columns only when most
// of them hold something: at three meetings a week or more, a month's agenda
// is a long list and a week is the unit a person works in; below that a week
// is mostly empty columns, and a month's agenda, which skips its empty days,
// is the denser read. Four weeks damp a holiday and still follow a change of
// role, so the volume is the dated meetings of the volumeDays days ending
// today, and dense is denseMeetings of them. A threshold is one number: this
// is the only place it is set.
const (
	volumeDays    = 28
	denseMeetings = 3 * volumeDays / 7
)

// opening is where the Meetings page opens: Unit "week" at the day it holds,
// or "month" at the first of it.
type opening struct {
	Unit string
	At   time.Time
}

// openingOf chooses the opening from the meetings the reader may read, never
// from a filter they have set: a narrower question does not change how
// busy they are. A dense reader opens on the week holding today. Any other
// opens on a month's agenda: the newest month holding a meeting not after
// today, so a reader whose last meeting was in October is not shown an empty
// November, and today's month where none is dated, which the agenda says is
// unknown and not zero. A meeting dated after today is a plan and neither
// counts toward the volume nor moves the month.
func openingOf(meetings []Entry, today time.Time) opening {
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	since := today.AddDate(0, 0, 1-volumeDays)
	var recent int
	var newest time.Time
	for _, entry := range meetings {
		date, err := time.Parse(time.DateOnly, entry.Date)
		if err != nil || date.After(today) {
			continue
		}
		if !date.Before(since) {
			recent++
		}
		if date.After(newest) {
			newest = date
		}
	}
	if recent >= denseMeetings {
		return opening{Unit: "week", At: today}
	}
	if newest.IsZero() {
		newest = today
	}
	return opening{Unit: "month", At: time.Date(newest.Year(), newest.Month(), 1, 0, 0, 0, 0, time.UTC)}
}

// calendarHref is base, the index's "./" or "meetings", at a month or week,
// drawn as, relative, as the page's media links are, so it holds under a
// prefix.
func calendarHref(base, unit, at string, f filter, as presentation) string {
	q := url.Values{unit: {at}}
	if as != agenda {
		q.Set("calendar", string(as))
	}
	if f.Participant != "" {
		q.Set("participant", f.Participant)
	} else if f.everyone {
		q.Set("participant", inputAny)
	}
	if f.Source != "" {
		q.Set("source", f.Source)
	}
	if line := f.Line(); line != "" {
		q.Set("query", line)
	}
	return base + "?" + q.Encode()
}
