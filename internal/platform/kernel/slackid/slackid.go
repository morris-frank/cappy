// Package slackid is who a Slack identity is in the tenant: the one value the
// meeting and intake contexts share to let a Slack participant grant a read,
// since a Slack user id or handle is never an address, and the attendee rule
// compares addresses. It is the kernel's because both contexts' MayRead must
// answer it alike, and neither domain may import the other's.
//
// It is built from config.toml's [[roster]] rows at the moment a record is
// read, never stamped into one: a capture stays as Slack said it, and a roster
// edit re-grants what is already filed. Nothing here asks Slack anything; a
// directory is only what the rows state.
package slackid

import (
	"fmt"
	"slices"
	"strings"
)

// Row is one roster row's Slack identities: its address, and the Slack user id
// and handle it says are that person's. Either may be empty, and a row with
// neither is not in the directory.
type Row struct {
	Address string
	UserID  string
	Handle  string
}

// Directory maps a Slack identity, a user id or a handle, to the address a
// roster row names. Its zero value names nobody, so grants nothing.
type Directory struct {
	addresses map[string]string
}

// New refuses a row that would grant the wrong person: an identity two rows
// name for two addresses, one naming no address, or one that is an address
// itself, which no Slack identity is. A user id and a handle share one
// namespace, because a participant's handle does not say which it is.
func New(rows []Row) (Directory, error) {
	addresses := map[string]string{}
	for _, row := range rows {
		address := strings.ToLower(strings.TrimSpace(row.Address))
		for _, identity := range []string{row.UserID, row.Handle} {
			key := normal(identity)
			switch {
			case key == "":
				continue
			case strings.Contains(key, "@"):
				return Directory{}, fmt.Errorf("slack identity %q is an address, and no Slack identity is", identity)
			case address == "":
				return Directory{}, fmt.Errorf("slack identity %q names no address", identity)
			}
			if held, ok := addresses[key]; ok && held != address {
				return Directory{}, fmt.Errorf("slack identity %q is named for both %s and %s", key, held, address)
			}
			addresses[key] = address
		}
	}
	if len(addresses) == 0 {
		return Directory{}, nil
	}
	return Directory{addresses: addresses}, nil
}

// Address is the address a row names identity for, lowercased, and whether
// any row does. A leading @ is the handle as a transcript writes it, and case
// is not Slack's distinction.
func (d Directory) Address(identity string) (string, bool) {
	key := normal(identity)
	if key == "" || strings.Contains(key, "@") {
		return "", false
	}
	address, ok := d.addresses[key]
	return address, ok
}

func normal(identity string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(identity), "@"))
}

// Identities is every Slack identity a row names for address, normalised as
// Address reads one, sorted: the reverse of Address, for a store that must
// find the records a reader's Slack identities appear on without reading each.
func (d Directory) Identities(address string) []string {
	address = strings.ToLower(strings.TrimSpace(address))
	var identities []string
	for identity, held := range d.addresses {
		if held == address && address != "" {
			identities = append(identities, identity)
		}
	}
	slices.Sort(identities)
	return identities
}
