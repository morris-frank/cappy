package domain

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Unavailable is a subscription whose credential was refused rather than
// exhausted: the organization took its seat away, the account hit a spend
// cap its owner set, or the profile's login is gone. It is not a window running out — switching accounts is
// the only thing that fixes it — so it is told apart from Exhausted, and it
// rests the slot for as long as the refusal said, or UnavailableRest.
//
// It is the one value for a refused, spent or excluded slot: the rotation,
// the store's marks on disk and `quota` all carry it, so its tags are the
// marks' format, and no adapter keeps a copy of its shape to give it one.
// Only agentrun and its composition root read it, so it stays in this domain
// and not the shared kernel.
type Unavailable struct {
	// Name is the subscription, as Credential.Name calls it.
	Name string `json:"name"`
	// Reason is ReasonNoSeat, ReasonSpendLimit or ReasonNoLogin, as Word says it.
	Reason string `json:"reason"`
	// Until is when the slot comes back into the rotation.
	Until time.Time `json:"until"`
}

const (
	ReasonNoSeat     = "no seat"
	ReasonSpendLimit = "spend limit"
	ReasonNoLogin    = "no login"
)

// Word is the reason as every surface says it: the stored reasons stay as
// marks already on disk spell them, and the words are one closed set.
func (u Unavailable) Word() string {
	switch u.Reason {
	case ReasonNoSeat:
		return "seatless"
	case ReasonSpendLimit:
		return "spend-capped"
	case ReasonNoLogin:
		return "logged out"
	}
	return u.Reason
}

// UnavailableRest is how long a refused subscription sits out when the
// refusal stated no reset. A seat is given back by a person, not a clock, so
// any number is a guess; half an hour is short enough that an admin's fix is
// picked up within a wave or two, and long enough that a refused launch is
// not rediscovered on every one.
const UnavailableRest = 30 * time.Minute

// unavailablePhrases map what Claude Code prints on a refused credential to
// the reason `quota` shows, lowercased. The first two and the last are
// testdata's agentrun-unavailable fixtures; the rest are how the same
// refusals are worded elsewhere. A login is given back by a person running
// /login, so it rests like a seat; "not logged in" alone is too likely in an
// agent's own words to park an account on.
var unavailablePhrases = []struct{ phrase, reason string }{
	{"disabled claude subscription access", ReasonNoSeat},
	{"subscription access disabled", ReasonNoSeat},
	{"no seat", ReasonNoSeat},
	{"spend limit", ReasonSpendLimit},
	{"individual limit", ReasonSpendLimit},
	{"please run /login", ReasonNoLogin},
}

// resetPattern is "resets 3am", "resets at 4:30pm", with an optional IANA
// zone in parentheses after it.
var resetPattern = regexp.MustCompile(`(?i)resets?\s+(?:at\s+)?(\d{1,2})(?::(\d{2}))?\s*(am|pm)(?:\s*\(([^)]+)\))?`)

// Unavailability reports whether text names a refused credential, and until
// when: the stated reset's next occurrence after now, or now plus
// UnavailableRest where none was stated or it could not be read.
func Unavailability(text string, now time.Time) (Unavailable, bool) {
	lower := strings.ToLower(text)
	for _, p := range unavailablePhrases {
		if strings.Contains(lower, p.phrase) {
			until, ok := parseReset(text, now)
			if !ok {
				until = now.Add(UnavailableRest)
			}
			return Unavailable{Reason: p.reason, Until: until}, true
		}
	}
	return Unavailable{}, false
}

func parseReset(text string, now time.Time) (time.Time, bool) {
	m := resetPattern.FindStringSubmatch(text)
	if m == nil {
		return time.Time{}, false
	}
	hour, _ := strconv.Atoi(m[1])
	minute := 0
	if m[2] != "" {
		minute, _ = strconv.Atoi(m[2])
	}
	if hour < 1 || hour > 12 || minute > 59 {
		return time.Time{}, false
	}
	hour %= 12
	if strings.EqualFold(m[3], "pm") {
		hour += 12
	}
	loc := now.Location()
	if zone, err := time.LoadLocation(m[4]); m[4] != "" && err == nil {
		loc = zone
	}
	local := now.In(loc)
	at := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, loc)
	if !at.After(now) {
		at = at.AddDate(0, 0, 1)
	}
	return at, true
}
