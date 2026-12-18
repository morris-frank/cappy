package domain

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is when a saved task should be launched again: one per task,
// keyed by the task's id, and written only by `cappy-worker backlog schedule`.
// Storing one launches nothing: `cappy-worker watch` fires it once Due says so,
// and a cron expression is read in the host's local time (argued at Next).
//
// No schema under schemas/ yet, deliberately: no schedule file was on disk
// to copy as a fixture on 2026-10-04, and three fields one adapter both
// writes and reads are not worth a schema guessed from code. The first real
// schedule, copied as a fixture, brings one.
type Schedule struct {
	Task    string // the saved task's id
	When    When
	Created time.Time
}

// When is a parsed schedule: either a cron expression or an interval, never
// both. Spec is what the operator typed, single-spaced, and is what is stored
// — a schedule reads back as it was written, and is parsed again on the way in.
type When struct {
	Spec string
	// Interval is the period of an interval schedule, and zero for a cron one.
	Interval time.Duration
}

// IsCron says whether the schedule is a cron expression.
func (w When) IsCron() bool { return w.Interval == 0 }

// ErrNotASchedule refuses a when that is neither a five-field cron expression
// nor an interval.
var ErrNotASchedule = errors.New("agentrun: a schedule is a five-field cron expression or an interval such as 6h")

// ErrAlreadyScheduled refuses a second schedule for one task. A task on two
// clocks is two schedules nobody reads as one, and changing a schedule is
// removing it and adding another — two acts, so a replaced schedule is never
// an accident.
var ErrAlreadyScheduled = errors.New("agentrun: the task already has a schedule")

// MinInterval is the shortest interval accepted: a minute is also a cron
// expression's resolution, and anything shorter would launch an agent faster
// than a launch ends.
const MinInterval = time.Minute

// ParseWhen reads when as one of exactly two forms, told apart by how many
// fields it has:
//
//   - One field is an interval, in Go's duration syntax — `30m`, `6h`,
//     `24h` — at least MinInterval. Not cron's `@every`, because a prefix
//     that means nothing else is one more thing to type and to get wrong.
//   - Five fields are a cron expression: minute, hour, day of month, month,
//     day of week (0–7, both 0 and 7 Sunday). Each field is `*`, a number, a
//     range `a-b`, either with a step `/n`, or a comma list of those.
//
// Deliberately absent, each because the crons disagree on it and a guessed
// dialect is a schedule firing when nobody expected: a seconds or a year
// field, month and weekday names, `@daily` and the other macros, and
// `L`, `W`, `#` and `?`. Every one of them is expressible in the five
// numeric fields, which is why refusing them costs nothing but typing.
func ParseWhen(when string) (When, error) {
	fields := strings.Fields(when)
	switch len(fields) {
	case 1:
		d, err := time.ParseDuration(fields[0])
		if err != nil {
			return When{}, fmt.Errorf("%w: %q", ErrNotASchedule, when)
		}
		if d < MinInterval {
			return When{}, fmt.Errorf("%w: %q is shorter than %s", ErrNotASchedule, when, MinInterval)
		}
		return When{Spec: fields[0], Interval: d}, nil
	case 5:
		for i, field := range fields {
			if err := cronFields[i].check(field); err != nil {
				return When{}, fmt.Errorf("%w: %q: %w", ErrNotASchedule, when, err)
			}
		}
		return When{Spec: strings.Join(fields, " ")}, nil
	default:
		return When{}, fmt.Errorf("%w: %q has %d fields", ErrNotASchedule, when, len(fields))
	}
}

// cronField is one position of a cron expression and its inclusive bounds.
type cronField struct {
	name     string
	min, max int
}

var cronFields = [5]cronField{
	{"minute", 0, 59},
	{"hour", 0, 23},
	{"day of month", 1, 31},
	{"month", 1, 12},
	{"day of week", 0, 7},
}

func (f cronField) check(field string) error {
	_, err := f.expand(field)
	return err
}

// expand is the set of values field matches, indexed by value.
func (f cronField) expand(field string) ([]bool, error) {
	set := make([]bool, f.max+1)
	for _, part := range strings.Split(field, ",") {
		span, step, stepped := strings.Cut(part, "/")
		by := 1
		if stepped {
			n, err := strconv.Atoi(step)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("%s step %q is not a positive number", f.name, step)
			}
			by = n
		}
		from, to := f.min, f.max
		if span != "*" {
			lo, hi, ranged := strings.Cut(span, "-")
			var err error
			if from, err = f.number(lo); err != nil {
				return nil, err
			}
			to = from
			if ranged {
				if to, err = f.number(hi); err != nil {
					return nil, err
				}
			} else if stepped {
				// `5/15` is cron's "from 5, every 15": a number with a step
				// runs to the field's end.
				to = f.max
			}
			if from > to {
				return nil, fmt.Errorf("%s range %q runs backwards", f.name, span)
			}
		}
		for v := from; v <= to; v += by {
			set[v] = true
		}
	}
	return set, nil
}

func (f cronField) number(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < f.min || n > f.max {
		return 0, fmt.Errorf("%s %q is not a number from %d to %d", f.name, s, f.min, f.max)
	}
	return n, nil
}

// Next is the first time strictly after after that s fires, or the zero time
// for a cron expression no date ever matches (`0 0 31 2 *`).
//
// An interval is anchored at Created, so `6h` fires at Created plus a whole
// number of six hours however late the watch looks.
//
// **A cron expression is read in after's location**, and the watch hands it
// the host's local time — what cron and launchd both do, and what an operator
// typing `0 9 * * 1-5` means by nine. A time the clocks skip for daylight
// saving does not fire that day, and an hour the clocks repeat fires once —
// the one place this parts from Vixie cron, which runs a skipped job late; a
// wall-clock time that never happened is not one anybody scheduled.
func (s Schedule) Next(after time.Time) time.Time {
	if !s.When.IsCron() {
		if after.Before(s.Created) {
			return s.Created.Add(s.When.Interval)
		}
		periods := after.Sub(s.Created)/s.When.Interval + 1
		return s.Created.Add(periods * s.When.Interval)
	}
	fields := strings.Fields(s.When.Spec)
	var sets [5][]bool
	for i, field := range fields {
		set, err := cronFields[i].expand(field)
		if err != nil {
			return time.Time{} // ParseWhen refused it; nothing reads one back unparsed
		}
		sets[i] = set
	}
	minute, hour, dom, month, dow := sets[0], sets[1], sets[2], sets[3], sets[4]
	dow[0] = dow[0] || dow[7]
	// Vixie cron's rule: where both day fields are restricted, a day matching
	// either fires; where one is `*`, the other decides alone.
	either := !strings.HasPrefix(fields[2], "*") && !strings.HasPrefix(fields[4], "*")
	dayMatches := func(t time.Time) bool {
		d, w := dom[t.Day()], dow[int(t.Weekday())]
		if either {
			return d || w
		}
		return d && w
	}

	loc := after.Location()
	a := after.In(loc)
	t := time.Date(a.Year(), a.Month(), a.Day(), a.Hour(), a.Minute()+1, 0, 0, loc)
	// Five years holds every date a numeric expression can match, 29 February
	// on a Monday included; past it, nothing ever will.
	for limit := a.AddDate(5, 0, 0); t.Before(limit); {
		y, m, d := t.Date()
		switch {
		case !month[m]:
			t = time.Date(y, m+1, 1, 0, 0, 0, 0, loc)
		case !dayMatches(t):
			t = time.Date(y, m, d+1, 0, 0, 0, 0, loc)
		case !hour[t.Hour()]:
			t = nextWall(t, time.Date(y, m, d, t.Hour()+1, 0, 0, 0, loc))
		case !minute[t.Minute()]:
			t = nextWall(t, time.Date(y, m, d, t.Hour(), t.Minute()+1, 0, 0, loc))
		default:
			return t
		}
	}
	return time.Time{}
}

// nextWall is next, or a minute on from t where a repeated daylight-saving
// hour would take the wall clock backwards.
func nextWall(t, next time.Time) time.Time {
	if next.After(t) {
		return next
	}
	return t.Add(time.Minute)
}

// Due says whether s fires at now, given the last time the watch acted on it
// — zero where it never has. A schedule is due when a fire time falls after
// the later of that and Created, and at or before now.
//
// **However many fire times fell in the gap, Due answers one yes**: the
// watch marks the schedule as acted on at now, and the next fire time is then
// after now. A watch that was down for a day fires an hourly task once on
// waking and not twenty-four times, because twenty-four agents started at
// once over the same prompt is a storm and not a catch-up.
//
// A cron expression is read in now's location: Created and a mark are stored
// in UTC, and reading one from there would be nine o'clock in Greenwich.
func (s Schedule) Due(last, now time.Time) bool {
	from := s.Created
	if last.After(from) {
		from = last
	}
	next := s.Next(from.In(now.Location()))
	return !next.IsZero() && !next.After(now)
}
