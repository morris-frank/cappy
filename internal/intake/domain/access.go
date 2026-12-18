package domain

import (
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
)

// MayRead answers whether reader — an address as the tenant spells it — is
// one of the people the source said this capture was between: a meeting's
// organizer or attendee, a message's sender or recipient.
//
// The attendee rule, read off the capture rather than the assembly: a handle
// grants, a display name never does, and case does not matter. A Slack handle
// is a user id and so matches no address by itself; it grants only as the
// address a roster row in slack names, read now and never stamped, as
// meeting/domain's MayRead says why. A source every teammate may read is one
// config.toml's [search] public names, which is the other door and not this
// one.
func (i Intake) MayRead(reader string, slack slackid.Directory) bool {
	reader = strings.ToLower(strings.TrimSpace(reader))
	return reader != "" && slices.Contains(i.Readers(slack), reader)
}

// Readers is every reader MayRead grants, each handle trimmed and lowercased,
// a Slack identity slack names as its address, for a store that must answer
// the same rule without the capture.
func (i Intake) Readers(slack slackid.Directory) []string {
	var readers []string
	for _, participant := range i.Association.Participants {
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
