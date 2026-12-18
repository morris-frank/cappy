package domain

import (
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
)

// MayRead answers whether reader — an address as the tenant spells it, a
// Teams user principal name — may read this meeting: whether any participant
// the source put on its roster carries that handle, or a Slack identity a
// roster row names for it.
//
// Access is derived from the attendee list and from nothing else, by decision:
// somebody invited twenty minutes in reads the whole meeting, and somebody who
// spoke but was never on the roster reads none of it. A display name grants
// nothing, because it is a label and never an identity; a meeting whose
// roster carries no handle is read by nobody through a team surface, and
// stays the operator's on the workstation holding it. The comparison is
// case-insensitive, as the tenant's own addresses are.
//
// A Slack participant's handle is a user id or a transcript's @handle, never
// an address, so it grants only through slack: config.toml's [[roster]] rows
// as they stand when the meeting is read. Read time and not filing time was
// the loop's call when the mapping arrived, for two reasons: a capture stays
// as Slack said it, and a roster row added later re-grants every huddle
// already filed, where an address stamped at filing would need each refiled. An identity no row names grants
// nothing, and nothing here asks Slack.
func (m Meeting) MayRead(reader string, slack slackid.Directory) bool {
	reader = strings.ToLower(strings.TrimSpace(reader))
	return reader != "" && slices.Contains(m.Readers(slack), reader)
}

// Readers is every reader MayRead grants, each handle trimmed and lowercased,
// a Slack identity slack names as its address, for a store that must answer
// the same rule without the meeting.
func (m Meeting) Readers(slack slackid.Directory) []string {
	var readers []string
	for _, participant := range m.Participants {
		if handle := strings.ToLower(strings.TrimSpace(participant.Handle)); handle != "" {
			if address, ok := slack.Address(handle); ok {
				handle = address
			}
			if !slices.Contains(readers, handle) {
				readers = append(readers, handle)
			}
		}
	}
	return readers
}
