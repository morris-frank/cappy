package msgraph_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/automation/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/automation/domain"
)

const base = "https://graph.example/v1.0"

// fixtureTransport answers from testdata/teams/recording and records every
// URL asked and every PATCH sent.
type fixtureTransport struct {
	t       *testing.T
	asked   []string
	patched map[string]any
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "teams", "recording", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (f *fixtureTransport) BaseURL() string { return base + "/" }

func (f *fixtureTransport) answer(rawURL string) []byte {
	f.asked = append(f.asked, rawURL)
	parsed, _ := url.Parse(rawURL)
	switch parsed.Path {
	case "/v1.0/me":
		return fixture(f.t, "me.json")
	case "/v1.0/me/calendarView":
		return fixture(f.t, "calendar.json")
	case "/v1.0/me/onlineMeetings":
		return fixture(f.t, "online-meetings.json")
	}
	f.t.Fatalf("asked %s", rawURL)
	return nil
}

func (f *fixtureTransport) GetJSON(_ context.Context, rawURL string, out any) error {
	return json.Unmarshal(f.answer(rawURL), out)
}

func (f *fixtureTransport) GetPaged(_ context.Context, rawURL string) ([]json.RawMessage, error) {
	var page struct{ Value []json.RawMessage }
	err := json.Unmarshal(f.answer(rawURL), &page)
	return page.Value, err
}

func (f *fixtureTransport) PatchJSON(_ context.Context, rawURL string, body any) error {
	f.asked = append(f.asked, rawURL)
	f.patched[rawURL] = body
	return nil
}

func mailbox(t *testing.T) (*fixtureTransport, msgraph.Mailboxes) {
	transport := &fixtureTransport{t: t, patched: map[string]any{}}
	var built []string
	t.Cleanup(func() {
		if len(built) != 1 || built[0] != "user-fraser" {
			t.Errorf("transports built for %v, want user-fraser's alone", built)
		}
	})
	return transport, msgraph.NewMailboxes(func(userID string) msgraph.Transport {
		built = append(built, userID)
		return transport
	})
}

func TestEveryCallIsTheUsersOwnMe(t *testing.T) {
	transport, mailboxes := mailbox(t)
	m := mailboxes.For("user-fraser")

	me, err := m.Me(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(me.Identities(), " "); got != "fraser@acme.test m.fraser@acme.test" {
		t.Errorf("identities = %q, want the UPN and the smtp alias, the non-string entry dropped", got)
	}

	window, _ := domain.NewWindow(time.Date(2026, 10, 27, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC))
	events, err := m.CalendarWindow(t.Context(), window)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Organizer != "m.fraser@acme.test" ||
		strings.Join(events[0].Attendees, " ") != "vos@acme.test agronomist@partner.example" ||
		events[0].StartDateTime != "2026-10-27T09:00:00.0000000" || !events[1].AllDay {
		t.Errorf("events = %+v, want the fixture's two, every attendee kept", events)
	}

	meeting, resolved, err := m.ByJoinURL(t.Context(), events[0].JoinURL+"'")
	if err != nil || !resolved || meeting.ID != "online-meeting-trial-review" || !meeting.RecordAutomatically {
		t.Errorf("ByJoinURL = %+v, %v, %v, want the one meeting", meeting, resolved, err)
	}
	if err := m.SetRecordAutomatically(t.Context(), meeting.ID, false); err != nil {
		t.Fatal(err)
	}

	for _, asked := range transport.asked {
		if !strings.HasPrefix(asked, base+"/me") {
			t.Errorf("asked %s, want only /me", asked)
		}
	}
	if !strings.Contains(transport.asked[2], url.QueryEscape("JoinWebUrl eq '"+events[0].JoinURL+"'''")) {
		t.Errorf("filter %s did not double the quote", transport.asked[2])
	}
	body, _ := json.Marshal(transport.patched[base+"/me/onlineMeetings/online-meeting-trial-review"])
	if string(body) != `{"recordAutomatically":false}` {
		t.Errorf("PATCH body = %s, want one property", body)
	}
}

func TestADeadTokenFailsMe(t *testing.T) {
	signedOut := errors.New("signed out")
	mailboxes := msgraph.NewMailboxes(func(string) msgraph.Transport { return deadTransport{signedOut} })
	if _, err := mailboxes.For("anyone").Me(t.Context()); !errors.Is(err, signedOut) {
		t.Errorf("Me = %v, want the transport's refusal", err)
	}
}

type deadTransport struct{ err error }

func (deadTransport) BaseURL() string                              { return base }
func (d deadTransport) GetJSON(context.Context, string, any) error { return d.err }
func (d deadTransport) GetPaged(context.Context, string) ([]json.RawMessage, error) {
	return nil, d.err
}
func (d deadTransport) PatchJSON(context.Context, string, any) error { return d.err }
