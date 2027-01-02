package app

import (
	"context"
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/automation/domain"
)

// HeldMeetings is the corpus's assembled meetings as reconciliation reads them.
type HeldMeetings interface {
	Held(ctx context.Context) ([]domain.HeldMeeting, error)
}

// UserReconciliation is one registered user's meetings checked for a
// transcript. Unread is why their calendar was not read, which is not "no
// gaps": nothing is known of them.
type UserReconciliation struct {
	ID     string
	UPN    string
	Unread error
	domain.Reconciliation
}

// Reconcile asks the auto-record gate which meetings each registered user
// organised over window that should have recorded, and checks each one past
// its end and grace against the corpus (domain.Reconcile). It reads the same
// calendars AdmitCapture does and nothing more; the corpus is read only where
// some meeting is due.
func Reconcile(ctx context.Context, register Register, mailboxes Mailboxes, domains []string, window domain.Window, held HeldMeetings, now time.Time, grace time.Duration, zone *time.Location) ([]UserReconciliation, error) {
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

	out := make([]UserReconciliation, len(users))
	expected := make([][]domain.ExpectedMeeting, len(users))
	due := false
	for i, user := range users {
		out[i] = UserReconciliation{ID: user.ID, UPN: user.UPN, Unread: user.Skipped}
		if user.Skipped != nil {
			continue
		}
		events, err := boxes[i].CalendarWindow(ctx, window)
		if err != nil {
			out[i].Unread = fmt.Errorf("read the calendar of %s: %w", user.UPN, err)
			continue
		}
		expected[i] = expectedMeetings(events, user.UPN, organizers[i], gate)
		for _, meeting := range expected[i] {
			due = due || !now.Before(meeting.End.Add(grace))
		}
	}

	var corpus []domain.HeldMeeting
	if due {
		if corpus, err = held.Held(ctx); err != nil {
			return nil, fmt.Errorf("read the corpus's meetings: %w", err)
		}
	}
	for i := range out {
		if out[i].Unread == nil {
			out[i].Reconciliation = domain.Reconcile(expected[i], corpus, now, grace, zone)
		}
	}
	return out, nil
}

// expectedMeetings is every occurrence organizer organises that the gate
// admits, the whole series judged as the pass judges it (ownedReasons), one
// per join URL and start.
func expectedMeetings(events []domain.CalendarEvent, upn string, organizer domain.Organizer, gate domain.Gate) []domain.ExpectedMeeting {
	owned, reasons := ownedReasons(events, organizer, gate)
	seen := map[string]bool{}
	var out []domain.ExpectedMeeting
	for _, event := range owned {
		key := event.JoinURL + "\x00" + event.StartDateTime
		if reasons[event.JoinURL] != "" || seen[key] {
			continue
		}
		seen[key] = true
		start, okStart := domain.EventTime(event.StartDateTime, event.StartTimeZone)
		end, okEnd := domain.EventTime(event.EndDateTime, event.EndTimeZone)
		if !okStart || !okEnd {
			continue
		}
		out = append(out, domain.ExpectedMeeting{UPN: upn, Subject: event.Subject, JoinURL: event.JoinURL, Organizer: organizer.UPN(), Start: start, End: end})
	}
	return out
}
