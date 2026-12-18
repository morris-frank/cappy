package app

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Loop is the work loop as the active worker's board row says it: the
// chain's phase, while it supervises how many lanes run of the cap and why
// the first empty slot is empty, when the next pass is, and LAUNCH's lanes.
// Unread is why the row could not be read, drawn "Loop unknown" and never as
// no lanes; the zero value draws nothing. The page draws the phase as one
// line, the digest's finished half under it, then the lanes as a compact
// list, each pressed to open its session.
type Loop struct {
	Read   bool
	Unread string
	// Phase is the chain's word: planning, working, supervising,
	// integrating, sleeping or idle; any other is unknown.
	Phase string
	// Running and Cap are the supervisor's; a zero Cap is unread.
	Running, Cap int
	// Idle is workloop's closed set (slots.go): integrating, planning,
	// held, tripped or plan; empty is unknown and says nothing.
	Idle   string
	Detail string
	// Next is when the next pass is, zero where nothing says.
	Next  time.Time
	Lanes []Lane
	// LanesUnread is why LAUNCH could not be read, drawn in place of lanes
	// nobody listed.
	LanesUnread string
	// Summary is the digest's finished half, a model's words drawn as its
	// inference, Composed when; empty with no SummaryUnread is none composed.
	Summary, Composed, SummaryUnread string
	// Pace is the Hold and Boost switches (pace.go).
	Pace Pace
}

// Lane is one LAUNCH item, its state in a word, how long ago it started,
// empty where nothing says, and Open, nil where no session of its is known,
// bringing that session forward as the board's e does: opening writes nothing
// and starts nothing.
type Lane struct {
	Title, State, Age string
	Open              func(context.Context)
}

// LoopView is the page's loop: Title the phase, Detail beneath it, the
// switches, the digest's Summary said as an inference in SummaryNote, and the
// lanes or why they are unknown.
type LoopView struct {
	Shown       bool       `json:"shown"`
	Title       string     `json:"title"`
	Detail      string     `json:"detail,omitempty"`
	Pace        []Button   `json:"pace,omitempty"`
	PaceUnread  string     `json:"paceUnread,omitempty"`
	Summary     string     `json:"summary,omitempty"`
	SummaryNote string     `json:"summaryNote,omitempty"`
	Lanes       []LaneView `json:"lanes"`
	LanesUnread string     `json:"lanesUnread,omitempty"`
}

// LaneView is one lane's row; an empty Action opens nothing.
type LaneView struct {
	Title  string `json:"title"`
	State  string `json:"state"`
	Age    string `json:"age,omitempty"`
	Action string `json:"action,omitempty"`
}

func (l Loop) view(a Actions) LoopView {
	v := LoopView{Lanes: []LaneView{}}
	switch {
	case !l.Read && l.Unread == "":
		return v
	case !l.Read:
		v.Shown, v.Title, v.Detail = true, "Loop unknown", l.Unread
		return v
	}
	v.Shown = true
	var sub []string
	switch l.Phase {
	case "supervising":
		v.Title = fmt.Sprintf("Running · %d lanes", l.Running)
		if l.Cap > 0 {
			v.Title = fmt.Sprintf("Running · %d of %d lanes", l.Running, l.Cap)
		}
		if why := idleWords(l.Idle, l.Detail); why != "" && (l.Cap == 0 || l.Running < l.Cap) {
			sub = append(sub, why)
		}
	case "working":
		v.Title = "Deciding whether there is work"
	case "planning", "integrating", "sleeping", "idle":
		v.Title = strings.ToUpper(l.Phase[:1]) + l.Phase[1:]
	default:
		v.Title = "Loop unknown"
	}
	if !l.Next.IsZero() {
		sub = append(sub, "next pass "+l.Next.Local().Format("15:04"))
	}
	v.Detail = strings.Join(sub, " · ")
	v.Pace, v.PaceUnread = l.Pace.view(a)
	switch {
	case l.SummaryUnread != "":
		v.Summary, v.SummaryNote = "Summary unknown", l.SummaryUnread
	case strings.TrimSpace(l.Summary) != "":
		v.Summary, v.SummaryNote = strings.Join(strings.Fields(l.Summary), " "), strings.TrimSpace("inferred · composed "+l.Composed)
	}
	v.LanesUnread = l.LanesUnread
	if l.LanesUnread == "" {
		for _, lane := range l.Lanes {
			v.Lanes = append(v.Lanes, LaneView{Title: lane.Title, State: lane.State, Age: lane.Age, Action: a.press("lane.open/"+lane.Title, lane.Open)})
		}
	}
	return v
}

// idleWords is the first empty slot's reason; one outside the closed set is
// unknown and says nothing.
func idleWords(idle, detail string) string {
	var why string
	switch idle {
	case "integrating":
		return "a slot waits on integration"
	case "planning":
		return "a slot waits on planning"
	case "held":
		why = "held"
	case "tripped":
		why = "refills stopped"
	case "plan":
		return "the plan has nothing more to start"
	default:
		return ""
	}
	if detail != "" {
		why += ": " + detail
	}
	return why
}
