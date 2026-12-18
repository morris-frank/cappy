package web

import (
	"strings"
	"time"
)

// Moment is a day or an instant as every page prints it (the "date"
// partial): Pretty the words a reader scans, "Nov 15" this year, "Nov 15,
// 2025" otherwise, ", 14:03" after either where a clock is known; Full the
// whole of it for a title, never shortened; Machine a <time>'s datetime, ""
// for a value that does not read as a date, which is drawn as written.
type Moment struct{ Machine, Full, Pretty string }

// PrettyDate is at as Moment's Pretty says, the year left out in now's.
func PrettyDate(at time.Time, clock bool, now time.Time) string {
	layout := "Jan 2"
	if at.Year() != now.Year() {
		layout += ", 2006"
	}
	if clock {
		layout += ", 15:04"
	}
	return at.Format(layout)
}

// moment is the "moment" template function: a time.Time, an RFC 3339
// instant (each in UTC, to the minute), or a "2006-01-02" day with an
// optional "15:04" clock beside it in a zone the value does not name, "~15:04"
// where the clock is approximate.
func moment(value any, clock ...string) Moment {
	now := time.Now()
	switch v := value.(type) {
	case time.Time:
		if v.IsZero() {
			return Moment{}
		}
		return instant(v, now)
	case string:
		if at, err := time.Parse(time.RFC3339, v); err == nil {
			return instant(at, now)
		}
		day, err := time.Parse(time.DateOnly, v)
		if err != nil {
			return Moment{Pretty: v}
		}
		if len(clock) > 0 && clock[0] != "" {
			bare := strings.TrimPrefix(clock[0], "~")
			if at, err := time.Parse("2006-01-02 15:04", v+" "+bare); err == nil {
				hm := strings.TrimSuffix(clock[0], bare) + at.Format("15:04")
				return Moment{Machine: at.Format("2006-01-02T15:04"), Full: v + " " + hm, Pretty: PrettyDate(at, false, now) + ", " + hm}
			}
		}
		return Moment{Machine: v, Full: v, Pretty: PrettyDate(day, false, now)}
	}
	return Moment{}
}

func instant(at time.Time, now time.Time) Moment {
	at = at.UTC()
	return Moment{Machine: at.Format(time.RFC3339), Full: at.Format("2006-01-02 15:04 UTC"), Pretty: PrettyDate(at, true, now)}
}

// idTail is the "idTail" template function, what the "id" chip draws of an
// id (its copy is whole): a path's last segment whole, "zotero/items/ABCD1234"
// as "ABCD1234" and a Slack message's as its timestamp, where a cut tail
// ("7.158059") reads as nothing; any other id's last eight characters, a
// hash's. A segment longer than a chip is its last twenty, after "…".
func idTail(id string) string {
	if at := strings.LastIndexByte(strings.TrimRight(id, "/"), '/'); at >= 0 {
		segment := []rune(strings.TrimRight(id, "/")[at+1:])
		if len(segment) > 24 {
			return "…" + string(segment[len(segment)-20:])
		}
		return string(segment)
	}
	if r := []rune(id); len(r) > 8 {
		return string(r[len(r)-8:])
	}
	return id
}
