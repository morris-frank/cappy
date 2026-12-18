package app

import "slices"

// The Burn and Quota cards' readings: this machine's burn, and the worker's
// rotation as the dev's own seats, each with its 5h and 7d meters, codex
// homes after. An entry that is no room is said in quota's rotationLines' word, and an unmeasured
// one draws no meter at all, never a zero one. None presses anything.

// Claude is the worker's board row as the Burn and Quota cards read it.
type Claude struct {
	// Unread is the board row not read yet, or refused since: drawn
	// unknown, never the last reading.
	Unread bool
	// Caller is who the worker identified, whose own entry is marked.
	Caller  string
	Entries []Entry
	Burn    Burn
}

// Entry is one rotation entry; its windows mean nothing unless Measured.
// Owner is whose seat it is, empty where the worker does not know.
type Entry struct {
	Name, Owner string
	Codex       bool
	Measured    bool
	// State is rotationLines' word where the entry is no room, else empty.
	State              string
	FiveHour, SevenDay Window
}

// Window is one of an entry's windows; Remaining means nothing unless Known.
type Window struct {
	Known     bool
	Remaining float64
}

// Burn is this machine's spending ratio and the readings of it this desk
// took, oldest first. Known false is absent, never zero.
type Burn struct {
	Known bool
	Ratio float64
	Seen  []float64
}

// Seat is one rotation entry as the Quota card draws it: Name, marked Mine,
// and its 5h and 7d Meters while measured, else none and Note saying why.
type Seat struct {
	Name   string  `json:"name"`
	Mine   bool    `json:"mine,omitempty"`
	Codex  bool    `json:"codex,omitempty"`
	Note   string  `json:"note,omitempty"`
	Meters []Meter `json:"meters,omitempty"`
}

// Meter is one window's bar beside its label. Known false draws the label
// and no bar, because an empty one would say nothing is left.
type Meter struct {
	Label     string  `json:"label"`
	Known     bool    `json:"known"`
	Remaining float64 `json:"remaining"`
}

// seats is the caller's part of the rotation, Claude Code's entries before
// Codex's; none while unread. An entry is the caller's when the worker names
// them its owner (agentrun's Holders): another dev's is theirs, and one whose
// owner the worker does not know is nobody's, never everybody's — the worker
// says that one to its operator instead. With the caller unknown, none is.
func (c Claude) seats() []Seat {
	if c.Unread {
		return nil
	}
	entries := slices.Clone(c.Entries)
	slices.SortStableFunc(entries, func(a, b Entry) int {
		switch {
		case a.Codex == b.Codex:
			return 0
		case b.Codex:
			return -1
		}
		return 1
	})
	var out []Seat
	for _, e := range entries {
		if c.Caller == "" || e.Owner != c.Caller {
			continue
		}
		s := Seat{Name: e.Name, Mine: true, Codex: e.Codex, Note: e.State}
		if !e.Measured && s.Note == "" {
			s.Note = "unmeasured"
		}
		if e.Measured {
			s.Meters = []Meter{
				{Label: "5h", Known: e.FiveHour.Known, Remaining: e.FiveHour.Remaining},
				{Label: "7d", Known: e.SevenDay.Known, Remaining: e.SevenDay.Remaining},
			}
		}
		out = append(out, s)
	}
	return out
}
