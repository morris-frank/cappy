package msgraph

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"github.com/morris-frank/cappy/internal/automation/domain"
)

// calendarPageSize is how many events one request asks for; a hint, the read
// following nextLinks whatever comes back.
const calendarPageSize = 100

// recordingEventSelect is the projection the calendar read asks for: the
// gate's fields, the attendee list and the end reconciliation waits past, and
// no meeting body.
const recordingEventSelect = "id,subject,start,end,isCancelled,isAllDay,isOnlineMeeting,onlineMeeting,organizer,attendees"

// graphDateTime is Graph's dateTimeTimeZone: a wall time and the zone it is to
// be read in, never an offset.
type graphDateTime struct {
	DateTime string `json:"dateTime"`
	TimeZone string `json:"timeZone"`
}

// graphRecipient is an organizer or attendee: only the address is read.
type graphRecipient struct {
	EmailAddress struct {
		Address string `json:"address"`
	} `json:"emailAddress"`
}

// recordingEvent holds values, not pointers: a null or absent field decodes to
// the zero the mapping would otherwise have to guard for.
type recordingEvent struct {
	ID              string `json:"id"`
	Subject         string `json:"subject"`
	IsCancelled     bool   `json:"isCancelled"`
	IsAllDay        bool   `json:"isAllDay"`
	IsOnlineMeeting bool   `json:"isOnlineMeeting"`
	OnlineMeeting   struct {
		JoinURL string `json:"joinUrl"`
	} `json:"onlineMeeting"`
	Organizer graphRecipient   `json:"organizer"`
	Attendees []graphRecipient `json:"attendees"`
	Start     graphDateTime    `json:"start"`
	End       graphDateTime    `json:"end"`
}

// CalendarWindow reads the user's own expanded calendar over the window.
//
// calendarView and never a delta: eligibility is re-derived from current state
// on every run, so an attendee list Graph declined to report as changed cannot
// leave recording on.
func (m Mailbox) CalendarWindow(ctx context.Context, window domain.Window) ([]domain.CalendarEvent, error) {
	if window.IsZero() {
		return nil, fmt.Errorf("msgraph: a calendar cannot be read without a window")
	}
	query := url.Values{}
	query.Set("startDateTime", window.Start().UTC().Format(time.RFC3339))
	query.Set("endDateTime", window.End().UTC().Format(time.RFC3339))
	query.Set("$select", recordingEventSelect)
	query.Set("$top", fmt.Sprint(calendarPageSize))

	items, err := m.transport.GetPaged(ctx, m.me()+"/calendarView?"+query.Encode())
	if err != nil {
		return nil, fmt.Errorf("msgraph: read the calendar: %w", err)
	}
	events := make([]domain.CalendarEvent, 0, len(items))
	for _, item := range items {
		var event recordingEvent
		if err := json.Unmarshal(item, &event); err != nil {
			return nil, fmt.Errorf("msgraph: decode a calendar event: %w", err)
		}
		mapped := domain.CalendarEvent{
			ID:              event.ID,
			Subject:         event.Subject,
			Cancelled:       event.IsCancelled,
			AllDay:          event.IsAllDay,
			IsOnlineMeeting: event.IsOnlineMeeting,
			JoinURL:         event.OnlineMeeting.JoinURL,
			Organizer:       event.Organizer.EmailAddress.Address,
			StartDateTime:   event.Start.DateTime,
			StartTimeZone:   event.Start.TimeZone,
			EndDateTime:     event.End.DateTime,
			EndTimeZone:     event.End.TimeZone,
		}
		for _, attendee := range event.Attendees {
			// Every attendee, whatever their type and answer: the gate decides.
			mapped.Attendees = append(mapped.Attendees, attendee.EmailAddress.Address)
		}
		events = append(events, mapped)
	}
	return events, nil
}
