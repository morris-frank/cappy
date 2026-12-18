// Package app is the auto-record pass: for each registered user, as
// themselves, turn recordAutomatically on for a meeting they organise whose
// every invitee registered too, and off for every other meeting they organise.
//
// AdmitCapture asks the same gate which meetings a per-user capture may read.
//
// The pass is the one write path in the automation context, restored from
// archive/recording-policy's sweep and narrowed to delegated reads: no
// directory listing, no other user's calendar, no app-only call.
package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/automation/domain"
)

// Registrant is one consent on the register: whose delegated token the pass
// may spend, and the UPN they consented as.
type Registrant struct {
	ID  string
	UPN string
}

// Register lists everyone who registered.
type Register interface {
	Registered(ctx context.Context) ([]Registrant, error)
}

// Mailbox is one registered user's own Graph, every call `/me`, spending only
// their delegated token.
//
// ByJoinURL answers resolved false where the join URL matched anything other
// than exactly one meeting: zero and several alike leave no single meeting to
// patch. SetRecordAutomatically writes that one field and nothing else.
type Mailbox interface {
	Me(ctx context.Context) (domain.Organizer, error)
	CalendarWindow(ctx context.Context, window domain.Window) ([]domain.CalendarEvent, error)
	ByJoinURL(ctx context.Context, joinURL string) (meeting domain.OnlineMeeting, resolved bool, err error)
	SetRecordAutomatically(ctx context.Context, meetingID string, on bool) error
}

// Mailboxes builds userID's Mailbox over their own token.
type Mailboxes interface {
	For(userID string) Mailbox
}

// Decision is what the pass decided about one meeting.
type Decision string

const (
	DecisionAlreadyOn    Decision = "already-on"
	DecisionAlreadyOff   Decision = "already-off"
	DecisionWouldEnable  Decision = "would-enable"
	DecisionWouldDisable Decision = "would-disable"
	DecisionEnabled      Decision = "enabled"
	DecisionDisabled     Decision = "disabled"
	// DecisionUnresolved is a join URL that named no single meeting: nothing
	// went wrong, and there is nothing to act on.
	DecisionUnresolved Decision = "unresolved"
	// DecisionFailed is a meeting Graph refused to resolve or write, whose
	// state cappy therefore does not know.
	DecisionFailed Decision = "failed"
)

// MeetingDecision is one row of the pass's record.
type MeetingDecision struct {
	Subject   string
	Start     string
	StartRaw  string
	MeetingID string
	Decision  Decision
	// Reason is why the meeting may not record, empty where it may.
	Reason string
	// Err is what Graph answered a failed decision with.
	Err error
}

// UserPass is what one registered user's turn came to.
type UserPass struct {
	ID  string
	UPN string
	// Skipped is why nothing of this user's was read or written: a dead
	// token, or a calendar Graph refused. Nil for a user whose turn ran.
	Skipped   error
	Seen      int
	Decisions []MeetingDecision
}

// Pass is one run's answer.
type Pass struct {
	Window  domain.Window
	Domains []string
	// Applied says whether this run was allowed to write: the same decisions
	// mean two different things depending on it.
	Applied bool
	Users   []UserPass
}

// Incomplete counts the users skipped and the meetings that failed.
func (p Pass) Incomplete() (users, meetings int) {
	for _, user := range p.Users {
		if user.Skipped != nil {
			users++
		}
		for _, decision := range user.Decisions {
			if decision.Decision == DecisionFailed {
				meetings++
			}
		}
	}
	return users, meetings
}

// AutoRecorder runs the pass.
type AutoRecorder struct {
	register  Register
	mailboxes Mailboxes
	domains   []string
	window    domain.Window
	display   *time.Location
	apply     bool
}

// NewAutoRecorder builds the pass. apply false resolves every meeting and
// writes none, so a dry run's decisions are the ones an applying run makes.
func NewAutoRecorder(register Register, mailboxes Mailboxes, domains []string, window domain.Window, display *time.Location, apply bool) *AutoRecorder {
	if display == nil {
		display = time.UTC
	}
	return &AutoRecorder{register: register, mailboxes: mailboxes, domains: domains, window: window, display: display, apply: apply}
}

// ErrNoRegister is the register unreadable: no list of users to answer for.
var ErrNoRegister = errors.New("automation: the consent register could not be read")

// Run reads the register, asks each user who they are, builds the gate from
// every registered address, and then decides each user's meetings.
//
// Fail closed: a user whose token is dead or whose calendar is refused is
// skipped whole, before any write of theirs, and a registered user whose
// aliases could not be read is known by the UPN they consented as alone, so an
// invite to an alias reads as unregistered. Serial, so a throttle on one user
// is not mistaken for one caused by another.
func (r *AutoRecorder) Run(ctx context.Context) (Pass, error) {
	if r.window.IsZero() {
		return Pass{}, fmt.Errorf("no calendar window was given, so there is nothing to read")
	}
	registrants, err := r.register.Registered(ctx)
	if err != nil {
		return Pass{}, fmt.Errorf("%w: %w", ErrNoRegister, err)
	}

	pass := Pass{Window: r.window, Applied: r.apply}
	var (
		organizers []domain.Organizer
		mailboxes  []Mailbox
		gate       domain.Gate
	)
	pass.Users, organizers, mailboxes, gate, err = identify(ctx, registrants, r.mailboxes, r.domains)
	if err != nil {
		return Pass{}, err
	}
	pass.Domains = gate.Domains()

	for i := range registrants {
		if err := ctx.Err(); err != nil {
			return pass, err
		}
		if pass.Users[i].Skipped == nil {
			r.decide(ctx, mailboxes[i], organizers[i], gate, &pass.Users[i])
		}
	}
	return pass, nil
}

// identify asks each registrant who they are and builds the gate from every
// registered address, a user whose /me failed skipped and known by the UPN
// they consented as alone.
func identify(ctx context.Context, registrants []Registrant, from Mailboxes, domains []string) ([]UserPass, []domain.Organizer, []Mailbox, domain.Gate, error) {
	users := make([]UserPass, 0, len(registrants))
	organizers := make([]domain.Organizer, len(registrants))
	mailboxes := make([]Mailbox, len(registrants))
	var addresses []string
	for i, registrant := range registrants {
		users = append(users, UserPass{ID: registrant.ID, UPN: registrant.UPN})
		addresses = append(addresses, registrant.UPN)
		mailboxes[i] = from.For(registrant.ID)
		me, err := mailboxes[i].Me(ctx)
		if err != nil {
			users[i].Skipped = fmt.Errorf("read who %s is: %w", registrant.UPN, err)
			continue
		}
		organizers[i] = me
		addresses = append(addresses, me.Identities()...)
	}
	gate, err := domain.NewGate(domains, addresses)
	return users, organizers, mailboxes, gate, err
}

// decide reads one user's window and brings each meeting they organise to
// what the gate says.
//
// Every occurrence of a series shares one online meeting, so the series
// records only where every occurrence may: one occurrence with an outside
// invitee turns the whole meeting off.
func (r *AutoRecorder) decide(ctx context.Context, mailbox Mailbox, organizer domain.Organizer, gate domain.Gate, user *UserPass) {
	events, err := mailbox.CalendarWindow(ctx, r.window)
	if err != nil {
		user.Skipped = fmt.Errorf("read the calendar of %s: %w", user.UPN, err)
		return
	}
	user.Seen = len(events)

	owned, reasons := ownedReasons(events, organizer, gate)

	for _, event := range domain.DedupeByJoinURL(owned) {
		reason := reasons[event.JoinURL]
		row := MeetingDecision{
			Subject:  event.Subject,
			Start:    domain.EventStart(event, r.display),
			StartRaw: event.StartDateTime,
			Reason:   reason,
		}
		user.Decisions = append(user.Decisions, r.bring(ctx, mailbox, event.JoinURL, reason == "", row))
	}
}

// ownedReasons keeps the events organizer organises and, per join URL, why
// it may not record: the first reason any occurrence gives, empty only where
// none gives one.
func ownedReasons(events []domain.CalendarEvent, organizer domain.Organizer, gate domain.Gate) ([]domain.CalendarEvent, map[string]string) {
	reasons := map[string]string{}
	var owned []domain.CalendarEvent
	for _, event := range events {
		reason := domain.SkipReason(event, organizer, gate)
		switch reason {
		case domain.ReasonNoJoinURL, domain.ReasonNoOrganizer, domain.ReasonForeignOrganizer:
			// Nothing of this user's to patch.
			continue
		}
		owned = append(owned, event)
		if reasons[event.JoinURL] == "" {
			reasons[event.JoinURL] = reason
		}
	}
	return owned, reasons
}

// bring resolves one meeting and sets recordAutomatically to want where it is
// not already.
func (r *AutoRecorder) bring(ctx context.Context, mailbox Mailbox, joinURL string, want bool, row MeetingDecision) MeetingDecision {
	meeting, resolved, err := mailbox.ByJoinURL(ctx, joinURL)
	switch {
	case err != nil:
		row.Decision, row.Err = DecisionFailed, err
		return row
	case !resolved:
		row.Decision = DecisionUnresolved
		return row
	}
	row.MeetingID = meeting.ID

	switch {
	case meeting.RecordAutomatically == want:
		row.Decision = toward(want, DecisionAlreadyOn, DecisionAlreadyOff)
	case !r.apply:
		row.Decision = toward(want, DecisionWouldEnable, DecisionWouldDisable)
	default:
		if err := mailbox.SetRecordAutomatically(ctx, meeting.ID, want); err != nil {
			row.Decision, row.Err = DecisionFailed, err
			return row
		}
		row.Decision = toward(want, DecisionEnabled, DecisionDisabled)
	}
	return row
}

// toward names a decision by the direction it brings recording: on where want
// is true, off where it is not.
func toward(want bool, on, off Decision) Decision {
	if want {
		return on
	}
	return off
}
