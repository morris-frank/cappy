package app

import "context"

// Pace is the loop's two switches: workloop's Pacing as the board row
// carries it, Hold for an hour on while a written hold stands and Boost on
// while boosted, both off the loop on its clock. A boost outranks a hold, so
// both may be on. Each flip asks inline first and then sets the window
// through Set, the worker's loop-set-pace row, as the board's u does after y:
// Hold on holds for an hour and off lifts the hold, Boost on boosts and off
// ends the boost. Nothing here launches a batch or starts an agent. Unread is
// why the pacing could not be read, said in place of the switches; the zero
// value draws none.
type Pace struct {
	Read    bool
	Unread  string
	Held    bool
	Boosted bool
	// HoldReason is why the standing hold was written, empty with none.
	HoldReason string
	Set        func(ctx context.Context, change PaceChange)
}

// PaceChange is one write loop-set-pace makes.
type PaceChange int

const (
	PaceUnboost PaceChange = iota
	PaceLift
	// PaceHoldHour is an operator's hold for sixty minutes, with no reason.
	PaceHoldHour
	PaceBoost
)

// view is the two switches, or why they are unknown.
func (p Pace) view(a Actions) ([]Button, string) {
	switch {
	case !p.Read && p.Unread == "":
		return nil, ""
	case !p.Read:
		return nil, p.Unread
	}
	hold := Button{Label: "Hold 1h", Icon: "player-pause", Toggle: true, On: p.Held, Note: p.HoldReason}
	boost := Button{Label: "Boost", Icon: "bolt", Toggle: true, On: p.Boosted}
	if p.Set != nil {
		set := func(id string, c PaceChange) string {
			return a.press(id, func(ctx context.Context) { p.Set(ctx, c) })
		}
		hold.Action = set("pace.hold", PaceHoldHour)
		hold.Confirm = &Confirmation{Question: "Hold the loop for an hour?", Detail: "No lane is refilled for an hour; running lanes go on. A live boost outranks it until it ends.", Answer: "Hold"}
		if p.Held {
			hold.Action = set("pace.lift", PaceLift)
			hold.Confirm = &Confirmation{Question: "Lift the hold?", Detail: holdDetail(p.HoldReason), Answer: "Lift"}
		}
		boost.Action = set("pace.boost", PaceBoost)
		boost.Confirm = &Confirmation{Question: "Boost the loop?", Detail: "Refills run at the boost's number until it ends, under the quota floor. Nothing is launched by this press.", Answer: "Boost"}
		if p.Boosted {
			boost.Action = set("pace.unboost", PaceUnboost)
			boost.Confirm = &Confirmation{Question: "End the boost?", Detail: "Refills run at the loop's own pace again. Nothing is launched or stopped.", Answer: "End boost"}
		}
	}
	return []Button{hold, boost}, ""
}

// holdDetail says the hold being lifted, its reason where one was written.
func holdDetail(reason string) string {
	if reason == "" {
		return "The written hold ends and the loop refills again."
	}
	return "The hold (" + reason + ") ends and the loop refills again."
}
