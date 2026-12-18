package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/automation/app"
	"github.com/morris-frank/cappy/internal/automation/domain"
)

// tenant is every registered user's Graph at once: who each is, their
// calendar, and the online meetings behind it. A user with no identity has a
// dead token.
type tenant struct {
	registrants []app.Registrant
	identities  map[string][]string // user id -> UPN first, then aliases
	calendars   map[string][]domain.CalendarEvent
	meetings    map[string]*domain.OnlineMeeting // join URL
	refuse      map[string]bool                  // meeting id whose write Graph refuses
	writes      []string
}

func (t *tenant) Registered(context.Context) ([]app.Registrant, error) { return t.registrants, nil }
func (t *tenant) For(userID string) app.Mailbox                        { return mailbox{t, userID} }

type mailbox struct {
	t  *tenant
	id string
}

var errSignedOut = errors.New("signed out")

func (m mailbox) Me(context.Context) (domain.Organizer, error) {
	identities, ok := m.t.identities[m.id]
	if !ok {
		return domain.Organizer{}, errSignedOut
	}
	var proxies []string
	for _, alias := range identities[1:] {
		proxies = append(proxies, "smtp:"+alias)
	}
	return domain.NewOrganizer(m.id, identities[0], identities[0], proxies)
}

func (m mailbox) CalendarWindow(context.Context, domain.Window) ([]domain.CalendarEvent, error) {
	if _, ok := m.t.identities[m.id]; !ok {
		return nil, errSignedOut
	}
	return m.t.calendars[m.id], nil
}

func (m mailbox) ByJoinURL(_ context.Context, joinURL string) (domain.OnlineMeeting, bool, error) {
	meeting, ok := m.t.meetings[joinURL]
	if !ok {
		return domain.OnlineMeeting{}, false, nil
	}
	return *meeting, true, nil
}

func (m mailbox) SetRecordAutomatically(_ context.Context, meetingID string, on bool) error {
	if m.t.refuse[meetingID] {
		return errors.New("403")
	}
	for _, meeting := range m.t.meetings {
		if meeting.ID == meetingID {
			meeting.RecordAutomatically = on
		}
	}
	m.t.writes = append(m.t.writes, meetingID)
	return nil
}

func online(joinURL, organizer string, attendees ...string) domain.CalendarEvent {
	return domain.CalendarEvent{Subject: joinURL, IsOnlineMeeting: true, JoinURL: joinURL, Organizer: organizer, Attendees: attendees}
}

func newTenant() *tenant {
	return &tenant{
		registrants: []app.Registrant{{ID: "ada", UPN: "ada@acme.example"}, {ID: "bob", UPN: "bob@acme.example"}, {ID: "cy", UPN: "cy@acme.example"}},
		// cy's token is dead.
		identities: map[string][]string{"ada": {"ada@acme.example", "a.lovelace@acme.example"}, "bob": {"bob@acme.example"}},
		calendars: map[string][]domain.CalendarEvent{
			"ada": {
				online("internal", "ada@acme.example", "bob@acme.example"),
				// Bob invites Ada's alias, which only her own /me could name.
				online("alias", "a.lovelace@acme.example", "cy@acme.example"),
				online("unregistered", "ada@acme.example", "dee@acme.example"),
				// Two occurrences of one series, the second with a customer.
				online("series", "ada@acme.example", "bob@acme.example"),
				online("series", "ada@acme.example", "eve@customer.example"),
				online("bobs", "bob@acme.example", "ada@acme.example"),
				online("gone", "ada@acme.example"),
			},
			"bob": {online("bob-to-ada", "bob@acme.example", "a.lovelace@acme.example")},
			"cy":  {online("cys", "cy@acme.example")},
		},
		meetings: map[string]*domain.OnlineMeeting{
			"internal":     {ID: "m-internal"},
			"alias":        {ID: "m-alias", RecordAutomatically: true},
			"unregistered": {ID: "m-unregistered", RecordAutomatically: true},
			"series":       {ID: "m-series", RecordAutomatically: true},
			"bobs":         {ID: "m-bobs"},
			"bob-to-ada":   {ID: "m-bob-to-ada"},
			"cys":          {ID: "m-cys", RecordAutomatically: true},
		},
		refuse: map[string]bool{},
	}
}

func run(t *testing.T, tn *tenant, apply bool) app.Pass {
	t.Helper()
	window, err := domain.NewWindow(time.Now(), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	pass, err := app.NewAutoRecorder(tn, tn, []string{"acme.example"}, window, nil, apply).Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return pass
}

func decisions(user app.UserPass) map[string]app.Decision {
	got := map[string]app.Decision{}
	for _, d := range user.Decisions {
		got[d.Subject] = d.Decision
	}
	return got
}

func TestRunRecordsOnlyWhatEveryInviteeRegisteredFor(t *testing.T) {
	tn := newTenant()
	pass := run(t, tn, true)

	want := map[string]app.Decision{
		"internal":     app.DecisionEnabled,
		"alias":        app.DecisionAlreadyOn,
		"unregistered": app.DecisionDisabled,
		"series":       app.DecisionDisabled,
		"gone":         app.DecisionUnresolved,
	}
	got := decisions(pass.Users[0])
	if len(got) != len(want) {
		t.Errorf("ada's decisions = %v, want %v and none for bob's meeting", got, want)
	}
	for subject, decision := range want {
		if got[subject] != decision {
			t.Errorf("ada's %s = %q, want %q", subject, got[subject], decision)
		}
	}
	// Bob's invite to Ada's alias is registered, because her /me named it.
	if got := decisions(pass.Users[1]); got["bob-to-ada"] != app.DecisionEnabled {
		t.Errorf("bob's decisions = %v, want bob-to-ada enabled", got)
	}
}

func TestADeadTokenSkipsItsUserAndWritesNothingOfTheirs(t *testing.T) {
	tn := newTenant()
	pass := run(t, tn, true)
	cy := pass.Users[2]
	if !errors.Is(cy.Skipped, errSignedOut) || len(cy.Decisions) != 0 {
		t.Errorf("cy = %+v, want skipped over the dead token with no decision", cy)
	}
	if !tn.meetings["cys"].RecordAutomatically {
		t.Error("a dead token's meeting was written")
	}
	if users, _ := pass.Incomplete(); users != 1 {
		t.Errorf("Incomplete users = %d, want 1", users)
	}
}

func TestADryRunDecidesAndWritesNothing(t *testing.T) {
	tn := newTenant()
	got := decisions(run(t, tn, false).Users[0])
	if got["internal"] != app.DecisionWouldEnable || got["series"] != app.DecisionWouldDisable || len(tn.writes) != 0 {
		t.Errorf("dry run = %v with writes %v, want would-* and none", got, tn.writes)
	}
}

func TestARefusedWriteIsAFailedMeeting(t *testing.T) {
	tn := newTenant()
	tn.refuse["m-internal"] = true
	pass := run(t, tn, true)
	if got := decisions(pass.Users[0]); got["internal"] != app.DecisionFailed {
		t.Errorf("internal = %q, want failed", got["internal"])
	}
	if _, meetings := pass.Incomplete(); meetings != 1 {
		t.Errorf("Incomplete meetings = %d, want 1", meetings)
	}
}

func TestAnUnreadableRegisterFailsTheRun(t *testing.T) {
	window, _ := domain.NewWindow(time.Now(), time.Now().Add(time.Hour))
	_, err := app.NewAutoRecorder(brokenRegister{}, newTenant(), []string{"acme.example"}, window, nil, true).Run(t.Context())
	if !errors.Is(err, app.ErrNoRegister) {
		t.Errorf("Run = %v, want ErrNoRegister", err)
	}
}

type brokenRegister struct{}

func (brokenRegister) Registered(context.Context) ([]app.Registrant, error) {
	return nil, errors.New("bucket refused")
}
