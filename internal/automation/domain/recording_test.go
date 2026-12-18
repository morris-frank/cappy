package domain_test

import (
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/automation/domain"
)

const joinURL = "https://teams.microsoft.com/l/meetup-join/one"

func ada(t *testing.T) domain.Organizer {
	t.Helper()
	organizer, err := domain.NewOrganizer("ada-id", "ada@acme.example", "ada@acme.example",
		[]string{"SMTP:ada@acme.example", "smtp:a.lovelace@acme.example", "SIP:ada@acme.example", "X500:/o=x"})
	if err != nil {
		t.Fatal(err)
	}
	return organizer
}

func gate(t *testing.T, registered ...string) domain.Gate {
	t.Helper()
	g, err := domain.NewGate([]string{"Acme.example"}, append([]string{"ada@acme.example", "a.lovelace@acme.example"}, registered...))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func event(attendees ...string) domain.CalendarEvent {
	return domain.CalendarEvent{IsOnlineMeeting: true, JoinURL: joinURL, Organizer: "ada@acme.example", Attendees: attendees}
}

func TestSkipReasonAdmitsOnlyAMeetingEveryInviteeOfWhichRegistered(t *testing.T) {
	g := gate(t, "bob@acme.example")
	for _, tc := range []struct {
		name  string
		event domain.CalendarEvent
		want  string
	}{
		{"every invitee registered", event("BOB@acme.example ", "ada@acme.example"), ""},
		{"booked under an alias", func() domain.CalendarEvent {
			e := event("bob@acme.example")
			e.Organizer = "a.lovelace@acme.example"
			return e
		}(), ""},
		{"an internal invitee who never registered", event("bob@acme.example", "cy@acme.example"), domain.ReasonUnregisteredInvite + ": cy@acme.example"},
		// A list is never a registered user, so a meeting invited to one fails closed.
		{"a distribution list", event("everyone@acme.example"), domain.ReasonUnregisteredInvite + ": everyone@acme.example"},
		{"external outranks unregistered", event("cy@acme.example", "eve@customer.example"), domain.ReasonExternalInvitee + ": eve@customer.example"},
		{"a lookalike domain", event("bob@acme.example.evil.example"), domain.ReasonExternalInvitee + ": bob@acme.example.evil.example"},
		{"somebody else's", func() domain.CalendarEvent { e := event(); e.Organizer = "bob@acme.example"; return e }(), domain.ReasonForeignOrganizer},
		{"cancelled", func() domain.CalendarEvent { e := event(); e.Cancelled = true; return e }(), domain.ReasonCancelled},
		{"all day", func() domain.CalendarEvent { e := event(); e.AllDay = true; return e }(), domain.ReasonAllDay},
		{"not online", func() domain.CalendarEvent { e := event(); e.IsOnlineMeeting = false; return e }(), domain.ReasonNotOnline},
		{"no join URL", func() domain.CalendarEvent { e := event(); e.JoinURL = " "; return e }(), domain.ReasonNoJoinURL},
		{"no organizer", func() domain.CalendarEvent { e := event(); e.Organizer = ""; return e }(), domain.ReasonNoOrganizer},
	} {
		if got := domain.SkipReason(tc.event, ada(t), g); got != tc.want {
			t.Errorf("%s: SkipReason = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestSkipReasonNamesAtMostThreeInvitees(t *testing.T) {
	got := domain.SkipReason(event("a@x.example", "b@x.example", "c@x.example", "d@x.example"), ada(t), gate(t))
	if got != domain.ReasonExternalInvitee+": a@x.example, b@x.example, c@x.example" {
		t.Errorf("SkipReason = %q, want three named", got)
	}
}

func TestNewGateRefusesTheWrongKindInEitherSet(t *testing.T) {
	for _, tc := range []struct{ domains, registered []string }{
		{nil, []string{"ada@acme.example"}},
		{[]string{"ada@acme.example"}, nil},
		{[]string{"acme.example"}, []string{"acme.example"}},
	} {
		if _, err := domain.NewGate(tc.domains, tc.registered); err == nil {
			t.Errorf("NewGate(%v, %v) = nil error, want a refusal", tc.domains, tc.registered)
		}
	}
	if !(domain.Gate{}).IsZero() {
		t.Error("the zero gate is not zero")
	}
}

func TestOrganizerOwnsOnlyItsSMTPIdentities(t *testing.T) {
	o := ada(t)
	if got := strings.Join(o.Identities(), " "); got != "a.lovelace@acme.example ada@acme.example" {
		t.Errorf("Identities = %q, want the UPN and smtp aliases alone", got)
	}
	if !o.Owns(" A.Lovelace@acme.example") || o.Owns("/o=x") {
		t.Error("Owns reads an alias or a non-smtp proxy wrong")
	}
	if _, err := domain.NewOrganizer("id", " ", "", nil); err == nil {
		t.Error("an organizer with no UPN was accepted")
	}
}

func TestDedupeByJoinURLKeepsTheFirstAndDropsNone(t *testing.T) {
	first := event()
	first.ID = "first"
	second := event()
	second.ID = "second"
	none := event()
	none.JoinURL = ""
	got := domain.DedupeByJoinURL([]domain.CalendarEvent{first, none, second})
	if len(got) != 1 || got[0].ID != "first" {
		t.Errorf("DedupeByJoinURL = %+v, want the first occurrence alone", got)
	}
}

func TestEventStart(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	for _, tc := range []struct{ raw, zone, want string }{
		{"2026-10-27T09:00:00.0000000", "UTC", "2026-10-27 10:00"},
		{"2026-10-27T09:00:00", "W. Europe Standard Time", "2026-10-27 10:00"},
		{"not a stamp at all, really", "UTC", "not a stamp at a"},
		{"", "UTC", ""},
	} {
		if got := domain.EventStart(domain.CalendarEvent{StartDateTime: tc.raw, StartTimeZone: tc.zone}, berlin); got != tc.want {
			t.Errorf("EventStart(%q, %q) = %q, want %q", tc.raw, tc.zone, got, tc.want)
		}
	}
}

func TestNewWindow(t *testing.T) {
	now := time.Now()
	if _, err := domain.NewWindow(now, now); err == nil {
		t.Error("an empty window was accepted")
	}
	if w, err := domain.NewWindow(now, now.Add(time.Hour)); err != nil || w.IsZero() {
		t.Errorf("NewWindow = %v, %v, want a window", w, err)
	}
}
