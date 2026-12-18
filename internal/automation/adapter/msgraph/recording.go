// Package msgraph answers the auto-record pass's ports over Microsoft Graph,
// every call addressed to `/me` and spent with that user's own delegated token.
//
// There is no `/users/{id}` here, and no directory read: the tenant-wide
// app-only sweep this was restored from was removed on 2026-10-20
// (archive/recording-policy), and nothing in this package can reach a mailbox
// whose owner did not register.
package msgraph

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/morris-frank/cappy/internal/automation/app"
	"github.com/morris-frank/cappy/internal/automation/domain"
)

// Transport is one user's Graph client, declared beside its consumer: the
// composition root hands in intake's msgraph.Client over that user's token.
// PatchJSON is the only method that writes.
type Transport interface {
	BaseURL() string
	GetJSON(ctx context.Context, rawURL string, out any) error
	GetPaged(ctx context.Context, rawURL string) ([]json.RawMessage, error)
	PatchJSON(ctx context.Context, rawURL string, body any) error
}

// Mailboxes answers `app.Mailboxes`: one Transport per registered user.
type Mailboxes struct {
	transport func(userID string) Transport
}

// NewMailboxes builds Mailboxes over transport, which builds a user's client.
func NewMailboxes(transport func(userID string) Transport) Mailboxes {
	return Mailboxes{transport: transport}
}

// For implements app.Mailboxes.
func (m Mailboxes) For(userID string) app.Mailbox {
	return Mailbox{transport: m.transport(userID)}
}

// Mailbox answers `app.Mailbox` for one user.
type Mailbox struct {
	transport Transport
}

func (m Mailbox) me() string { return strings.TrimSuffix(m.transport.BaseURL(), "/") + "/me" }

// meSelect asks for every address the user answers to: a meeting booked, or an
// invite sent, under an alias names the alias.
const meSelect = "id,userPrincipalName,mail,proxyAddresses"

type meResponse struct {
	ID             string            `json:"id"`
	UPN            string            `json:"userPrincipalName"`
	Mail           string            `json:"mail"`
	ProxyAddresses proxyAddressesRaw `json:"proxyAddresses"`
}

// proxyAddressesRaw decodes proxyAddresses in every shape Graph sends it —
// absent, null, a bare string, a list with a non-string entry — keeping the
// strings, so one malformed record costs its aliases and not the read.
type proxyAddressesRaw []string

func (p *proxyAddressesRaw) UnmarshalJSON(data []byte) error {
	*p = nil
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*p = proxyAddressesRaw{single}
		return nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil
	}
	for _, entry := range entries {
		var address string
		if err := json.Unmarshal(entry, &address); err == nil {
			*p = append(*p, address)
		}
	}
	return nil
}

// Me reads who the token's user is. It is the pass's first call per user, so
// a dead token fails here, before anything of theirs is read or written.
func (m Mailbox) Me(ctx context.Context) (domain.Organizer, error) {
	var me meResponse
	if err := m.transport.GetJSON(ctx, m.me()+"?$select="+url.QueryEscape(meSelect), &me); err != nil {
		return domain.Organizer{}, fmt.Errorf("msgraph: read /me: %w", err)
	}
	return domain.NewOrganizer(me.ID, me.UPN, me.Mail, me.ProxyAddresses)
}

type onlineMeetingsResponse struct {
	Value []struct {
		ID                  string `json:"id"`
		RecordAutomatically bool   `json:"recordAutomatically"`
	} `json:"value"`
}

// ByJoinURL resolves the online meeting a calendar event's join URL names: the
// join URL is the only thing an event and its online meeting share. Anything
// but exactly one match is not resolved, never an error.
func (m Mailbox) ByJoinURL(ctx context.Context, joinURL string) (domain.OnlineMeeting, bool, error) {
	// A single quote in an OData literal is escaped by doubling it, so a join
	// URL cannot become a fragment of the filter.
	query := url.Values{}
	query.Set("$filter", "JoinWebUrl eq '"+strings.ReplaceAll(joinURL, "'", "''")+"'")

	var decoded onlineMeetingsResponse
	if err := m.transport.GetJSON(ctx, m.me()+"/onlineMeetings?"+query.Encode(), &decoded); err != nil {
		return domain.OnlineMeeting{}, false, fmt.Errorf("msgraph: resolve online meeting: %w", err)
	}
	if len(decoded.Value) != 1 || decoded.Value[0].ID == "" {
		return domain.OnlineMeeting{}, false, nil
	}
	only := decoded.Value[0]
	return domain.OnlineMeeting{ID: only.ID, RecordAutomatically: only.RecordAutomatically}, true, nil
}

// SetRecordAutomatically is the one write: a PATCH whose body is exactly one
// property. Graph's PATCH merges, so nothing else about the meeting changes.
func (m Mailbox) SetRecordAutomatically(ctx context.Context, meetingID string, on bool) error {
	if strings.TrimSpace(meetingID) == "" {
		return fmt.Errorf("msgraph: a meeting cannot be patched without its id")
	}
	body := map[string]bool{"recordAutomatically": on}
	if err := m.transport.PatchJSON(ctx, m.me()+"/onlineMeetings/"+url.PathEscape(meetingID), body); err != nil {
		return fmt.Errorf("msgraph: set recordAutomatically on meeting %s: %w", meetingID, err)
	}
	return nil
}
