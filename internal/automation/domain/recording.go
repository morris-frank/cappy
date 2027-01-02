// Package domain is the auto-record pass's rules: who a registered user is,
// which of the meetings they organise may record automatically, and which
// calendar entries are one meeting seen twice.
//
// Restored from archive/recording-policy and narrowed: the tenant-wide sweep
// read every mailbox as the app, and this reads only registered users, each as
// themselves. Its gate is the register, not an allow-list.
package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// The reasons a meeting may not record automatically, in the order they are
// tested. The invitee reasons are prefixes, because they name the addresses
// that excluded the meeting.
const (
	ReasonCancelled          = "cancelled"
	ReasonAllDay             = "all-day event"
	ReasonNotOnline          = "not an online meeting"
	ReasonNoJoinURL          = "no join URL"
	ReasonNoOrganizer        = "no organizer address"
	ReasonForeignOrganizer   = "organized by someone else"
	ReasonExternalOrganize   = "external organizer"
	ReasonExternalInvitee    = "external invitee"
	ReasonUnregisteredInvite = "unregistered invitee"
)

// inviteesNamed bounds how many excluding addresses a reason names: a meeting
// invited to a conference's whole list would otherwise put two hundred
// addresses in one log field.
const inviteesNamed = 3

// Gate is the auto-record gate: which domains are this tenant's, and every
// address a registered user answers to.
type Gate struct {
	domains    []string
	registered []string
}

// NewGate validates the two sets.
//
// An address in the domain list matches nothing — no address ends with
// `@someone@example.org` — and a domain in the register would admit everyone
// on it; both are refused rather than silently narrowing or widening the gate.
func NewGate(domains, registered []string) (Gate, error) {
	gate := Gate{domains: normalizeSet(domains), registered: normalizeSet(registered)}
	if len(gate.domains) == 0 {
		return Gate{}, fmt.Errorf("automation: the recording gate must name at least one internal domain")
	}
	for _, domain := range gate.domains {
		if strings.Contains(domain, "@") {
			return Gate{}, fmt.Errorf("automation: the internal-domain list takes domains, not addresses: %s", domain)
		}
	}
	for _, address := range gate.registered {
		if !strings.Contains(address, "@") {
			return Gate{}, fmt.Errorf("automation: the register takes addresses, not domains: %s", address)
		}
	}
	return gate, nil
}

// Domains are the internal domains, lowercased, deduplicated and sorted.
func (g Gate) Domains() []string { return append([]string(nil), g.domains...) }

// IsZero reports whether this gate was never built. A zero gate admits
// nothing, which is the right answer for a value nobody validated.
func (g Gate) IsZero() bool { return len(g.domains) == 0 }

// IsInternalDomain reports whether address sits on one of the internal domains.
//
// The match is on the whole domain after the last `@` and never on a suffix: a
// subdomain and a lookalike are both external, which is what keeps
// `kit@sub.acme.de`, `kit@acme.dev` and `kit@acme.de.evil.com`
// outside a gate that admits `acme.de`.
func (g Gate) IsInternalDomain(address string) bool {
	at := strings.LastIndex(address, "@")
	if at < 0 {
		return false
	}
	domain := strings.ToLower(address[at+1:])
	for _, candidate := range g.domains {
		if candidate == domain {
			return true
		}
	}
	return false
}

// IsRegistered reports whether address is one a registered user answers to.
func (g Gate) IsRegistered(address string) bool {
	lowered := strings.ToLower(strings.TrimSpace(address))
	for _, candidate := range g.registered {
		if candidate == lowered {
			return true
		}
	}
	return false
}

// Organizer is one registered user as their own /me answered: the object id,
// the UPN, and every address that means them.
//
// The identity set is the whole of it and not a subset. calendarView reports
// the organizer by whichever SMTP address the meeting was *booked* under, so
// matching on fewer than all of them makes an alias-booked meeting read as
// someone else's, and an alias-addressed invite read as unregistered.
type Organizer struct {
	id         string
	upn        string
	identities []string
}

// NewOrganizer builds one user from what /me said about them. proxies are
// Graph's proxyAddresses, of which only the `smtp` scheme survives.
func NewOrganizer(id, upn, mail string, proxies []string) (Organizer, error) {
	organizer := Organizer{
		id:  strings.TrimSpace(id),
		upn: strings.ToLower(strings.TrimSpace(upn)),
	}
	if organizer.upn == "" {
		return Organizer{}, fmt.Errorf("automation: a registered user needs a user principal name")
	}
	organizer.identities = normalizeSet(append([]string{organizer.upn, mail}, smtpAliases(proxies)...))
	return organizer, nil
}

// ID is the Entra object id the user is registered under.
func (o Organizer) ID() string { return o.id }

// UPN is the name a report calls this user.
func (o Organizer) UPN() string { return o.upn }

// Identities is every address that means this user, sorted.
func (o Organizer) Identities() []string { return append([]string(nil), o.identities...) }

// Owns reports whether address is one this user answers to. It is the
// ownership test and nothing more: an owned address is still put through the
// gate separately.
func (o Organizer) Owns(address string) bool {
	lowered := strings.ToLower(strings.TrimSpace(address))
	for _, identity := range o.identities {
		if identity == lowered {
			return true
		}
	}
	return false
}

// smtpAliases returns the addresses carried in proxyAddresses: `SMTP:` (the
// primary) and `smtp:` (the secondaries) with a non-empty remainder, and none
// of the `X500:`, `SIP:` or `spo:` entries beside them.
func smtpAliases(proxies []string) []string {
	addresses := make([]string, 0, len(proxies))
	for _, proxy := range proxies {
		scheme, address, found := strings.Cut(proxy, ":")
		if !found || !strings.EqualFold(strings.TrimSpace(scheme), "smtp") {
			continue
		}
		if trimmed := strings.TrimSpace(address); trimmed != "" {
			addresses = append(addresses, trimmed)
		}
	}
	return addresses
}

// normalizeSet lowercases, trims, drops blanks, deduplicates and sorts, so a
// stable tenant reports the same sets on every run.
func normalizeSet(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		lowered := strings.ToLower(strings.TrimSpace(value))
		if lowered == "" || seen[lowered] {
			continue
		}
		seen[lowered] = true
		out = append(out, lowered)
	}
	sort.Strings(out)
	return out
}

// CalendarEvent is one calendarView event, reduced to what the gate reads.
//
// Attendees is a list of addresses and carries no RSVP status and no attendee
// type, and that absence is the invariant rather than an omission: a tentative
// or optional external invitee excludes a meeting exactly as an accepted one
// does.
type CalendarEvent struct {
	ID              string
	Subject         string
	StartDateTime   string
	StartTimeZone   string
	EndDateTime     string
	EndTimeZone     string
	Cancelled       bool
	AllDay          bool
	IsOnlineMeeting bool
	JoinURL         string
	Organizer       string
	Attendees       []string
}

// SkipReason returns why event may not record automatically, or "" when it may.
//
// It may only where organizer organises it as one of their own addresses, on
// an internal domain, as a real scheduled Teams meeting, and every invitee is
// on an internal domain and a registered user. It is re-evaluated on every
// run and never cached, which is what turns recording back off for a meeting
// that has since gained an invitee who did not register.
//
// A group or distribution list is an invitee like any other, and is never a
// registered user: the delegated scopes read no directory, so its members
// cannot be listed, and a meeting invited to one does not record. That is the
// expansion failing closed rather than the gate reading a list as its members.
func SkipReason(event CalendarEvent, organizer Organizer, gate Gate) string {
	switch {
	case event.Cancelled:
		return ReasonCancelled
	case event.AllDay:
		// Teams attaches a join URL to every event by default, including
		// all-day absence blocks, and `isAllDay` is what tells them apart.
		return ReasonAllDay
	case !event.IsOnlineMeeting:
		return ReasonNotOnline
	case strings.TrimSpace(event.JoinURL) == "":
		return ReasonNoJoinURL
	}

	address := strings.ToLower(strings.TrimSpace(event.Organizer))
	switch {
	case address == "":
		return ReasonNoOrganizer
	case !organizer.Owns(address):
		// calendarView also returns meetings this user was merely invited to,
		// and only the organizer's own online meeting can be patched.
		return ReasonForeignOrganizer
	case !gate.IsInternalDomain(address):
		return ReasonExternalOrganize
	}

	var external, unregistered []string
	for _, attendee := range normalizeSet(event.Attendees) {
		switch {
		case !gate.IsInternalDomain(attendee):
			external = append(external, attendee)
		case !gate.IsRegistered(attendee):
			unregistered = append(unregistered, attendee)
		}
	}
	switch {
	case len(external) > 0:
		return named(ReasonExternalInvitee, external)
	case len(unregistered) > 0:
		return named(ReasonUnregisteredInvite, unregistered)
	}
	return ""
}

func named(reason string, addresses []string) string {
	if len(addresses) > inviteesNamed {
		addresses = addresses[:inviteesNamed]
	}
	return reason + ": " + strings.Join(addresses, ", ")
}

// DedupeByJoinURL collapses events onto one entry per join URL, keeping the
// first occurrence seen.
//
// Every occurrence of a recurring series shares a single onlineMeeting, so
// without this the same meeting is resolved and patched once per instance. An
// event with no join URL is dropped rather than kept under an empty key: there
// is nothing to resolve it by.
func DedupeByJoinURL(events []CalendarEvent) []CalendarEvent {
	seen := make(map[string]bool, len(events))
	unique := make([]CalendarEvent, 0, len(events))
	for _, event := range events {
		joinURL := strings.TrimSpace(event.JoinURL)
		if joinURL == "" || seen[joinURL] {
			continue
		}
		seen[joinURL] = true
		unique = append(unique, event)
	}
	return unique
}

// eventStartLayouts are the shapes Graph writes a dateTimeTimeZone stamp in.
// The seven-digit fraction is the one it actually sends and is not RFC 3339.
var eventStartLayouts = []string{"2006-01-02T15:04:05.9999999", "2006-01-02T15:04:05", time.RFC3339}

// EventStart renders the event's start as `YYYY-MM-DD HH:MM` in display: empty
// for no stamp, its own first sixteen characters for one that will not parse,
// and a zone the runtime cannot load read as UTC, which calendarView answers in.
func EventStart(event CalendarEvent, display *time.Location) string {
	raw := strings.TrimSpace(event.StartDateTime)
	if raw == "" {
		return ""
	}
	if display == nil {
		display = time.UTC
	}
	if parsed, ok := EventTime(raw, event.StartTimeZone); ok {
		return parsed.In(display).Format("2006-01-02 15:04")
	}
	if len(raw) > 16 {
		return raw[:16]
	}
	return raw
}

// EventTime reads one dateTimeTimeZone stamp, a zone the runtime cannot load
// read as UTC; false where the stamp will not parse.
func EventTime(dateTime, zone string) (time.Time, bool) {
	source := time.UTC
	if zone = strings.TrimSpace(zone); zone != "" && !strings.EqualFold(zone, "UTC") {
		if loaded, err := time.LoadLocation(zone); err == nil {
			source = loaded
		}
	}
	for _, layout := range eventStartLayouts {
		if parsed, err := time.ParseInLocation(layout, strings.TrimSpace(dateTime), source); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

// OnlineMeeting is the Teams meeting behind a calendar event, reduced to what
// the pass reads and writes.
//
// Two fields, and there is no third on purpose: `recordAutomatically` is the
// only setting cappy changes, so anything else modelled here would be a field
// some future PATCH could carry.
type OnlineMeeting struct {
	ID                  string
	RecordAutomatically bool
}

// Window is the span of calendar one run reads.
type Window struct {
	start, end time.Time
}

// NewWindow validates a calendar window.
func NewWindow(start, end time.Time) (Window, error) {
	if start.IsZero() || end.IsZero() {
		return Window{}, fmt.Errorf("automation: a calendar window needs a start and an end")
	}
	if !start.Before(end) {
		return Window{}, fmt.Errorf("automation: a calendar window must start before it ends, and %s does not precede %s",
			start.Format(time.RFC3339), end.Format(time.RFC3339))
	}
	return Window{start: start.UTC(), end: end.UTC()}, nil
}

// Start and End bound the window, in UTC.
func (w Window) Start() time.Time { return w.start }
func (w Window) End() time.Time   { return w.end }

// IsZero reports whether the window was never built.
func (w Window) IsZero() bool { return w.start.IsZero() || w.end.IsZero() }
