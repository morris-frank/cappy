package app

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// Content is the vault root's meeting notes from today and from earlier this
// week. Today's are listed, each pressed to open its note, else its corpus
// page; the week's are one tight line counting them, pressed to open the
// corpus page (Search), where the rest lives. Unread is why the notes could
// not be listed, drawn in their place; the zero value draws none.
type Content struct {
	Today, Week []Meeting
	Unread      string
	Search      func(context.Context)
}

// Meeting is one rendered meeting note: the local day it happened on, its
// row's When and Title, the attendees and what is held beneath them, and its presses, each nil where
// there is nothing to open.
type Meeting struct {
	Day         time.Time
	When, Title string
	Attendees   []string
	// Held is what this machine holds of it, in order: note, then
	// transcript or transcript pending.
	Held                   []string
	Note, Transcript, Page func(context.Context)
}

// MeetingsView is the page's meetings: Today's rows and the Week's line.
type MeetingsView struct {
	Shown  bool          `json:"shown"`
	Unread string        `json:"unread,omitempty"`
	Today  []MeetingView `json:"today"`
	Week   Link          `json:"week"`
}

// MeetingView is one of today's meetings, Transcript its second press.
type MeetingView struct {
	When       string `json:"when,omitempty"`
	Title      string `json:"title"`
	Meta       string `json:"meta,omitempty"`
	Action     string `json:"action,omitempty"`
	Transcript string `json:"transcript,omitempty"`
}

// shownAttendees is how many attendees a row names before counting.
const shownAttendees = 3

func (c Content) view(a Actions) MeetingsView {
	v := MeetingsView{Today: []MeetingView{}}
	if c.Today == nil && c.Week == nil && c.Unread == "" {
		return v
	}
	v.Shown, v.Unread = true, c.Unread
	search := a.press("corpus.search", c.Search)
	if c.Unread != "" {
		v.Week = Link{Label: "This week", Note: "on the corpus page", Action: search}
		return v
	}
	for _, m := range c.Today {
		id := "meeting/" + m.When + " " + m.Title
		open := m.Note
		if open == nil {
			open = m.Page
		}
		v.Today = append(v.Today, MeetingView{When: m.When, Title: m.Title, Meta: m.meta(), Action: a.press(id+"/open", open), Transcript: a.press(id+"/transcript", m.Transcript)})
	}
	v.Week = Link{Label: "This week · " + strconv.Itoa(len(c.Week)) + " earlier", Note: "corpus page", Action: search}
	return v
}

func (m Meeting) meta() string {
	names := m.Attendees
	if len(names) > shownAttendees {
		names = append(names[:shownAttendees:shownAttendees], "+"+strconv.Itoa(len(m.Attendees)-shownAttendees))
	}
	parts := []string{}
	if len(names) > 0 {
		parts = append(parts, strings.Join(names, ", "))
	}
	if len(m.Held) > 0 {
		parts = append(parts, strings.Join(m.Held, ", "))
	}
	return strings.Join(parts, " · ")
}
