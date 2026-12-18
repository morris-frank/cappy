package app

import (
	"context"
	"fmt"

	"github.com/morris-frank/cappy/internal/automation/domain"
)

// Admission is one registered user's turn at the capture gate.
type Admission struct {
	ID  string
	UPN string
	// Skipped is why nothing of this user's may be captured: a dead token, or
	// a calendar Graph refused. Nil for a user whose turn ran.
	Skipped error
	// JoinURLs are the meetings this user organises that pass the gate, in
	// calendar order, one per online meeting.
	JoinURLs []string
}

// AdmitCapture is the auto-record gate asked about capture: for each
// registered user, as themselves, the meetings they organise over window whose
// every occurrence would record automatically. It reads and writes nothing
// else, and a transcript or recording is captured only where it admits one.
//
// Fail closed as Run is: a user whose token is dead or whose calendar is
// refused is skipped whole and admits nothing.
func AdmitCapture(ctx context.Context, register Register, mailboxes Mailboxes, domains []string, window domain.Window) ([]Admission, error) {
	if window.IsZero() {
		return nil, fmt.Errorf("no calendar window was given, so there is nothing to read")
	}
	registrants, err := register.Registered(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoRegister, err)
	}
	users, organizers, boxes, gate, err := identify(ctx, registrants, mailboxes, domains)
	if err != nil {
		return nil, err
	}

	admissions := make([]Admission, 0, len(users))
	for i, user := range users {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		admission := Admission{ID: user.ID, UPN: user.UPN, Skipped: user.Skipped}
		if admission.Skipped == nil {
			admission.JoinURLs, admission.Skipped = admitted(ctx, boxes[i], user.UPN, organizers[i], gate, window)
		}
		admissions = append(admissions, admission)
	}
	return admissions, nil
}

// admitted is the join URLs of the meetings organizer, signed in as upn, owns
// over window that pass gate, or why their calendar could not be read.
func admitted(ctx context.Context, box Mailbox, upn string, organizer domain.Organizer, gate domain.Gate, window domain.Window) ([]string, error) {
	events, err := box.CalendarWindow(ctx, window)
	if err != nil {
		return nil, fmt.Errorf("read the calendar of %s: %w", upn, err)
	}
	owned, reasons := ownedReasons(events, organizer, gate)
	var joinURLs []string
	for _, event := range domain.DedupeByJoinURL(owned) {
		if reasons[event.JoinURL] == "" {
			joinURLs = append(joinURLs, event.JoinURL)
		}
	}
	return joinURLs, nil
}
