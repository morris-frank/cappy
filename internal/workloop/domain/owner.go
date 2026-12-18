package domain

import (
	"strings"

	"github.com/morris-frank/cappy/internal/platform/kernel/savedtask"
)

// LaneOwner is the address a lane working t is billed to — the owner slot's
// name in agentrun's rotation (OwnerSlots) — and empty where t is nobody's or
// its member is no address. A member that is an address is that address, as
// an API or Slack save and a terminal's operator record one; a bare chat id
// an old Telegram save recorded resolves to nobody. Nothing is guessed from a
// name, a surface or the words: an unowned lane spends the rotation, as every
// lane did before lanes were billed to anyone.
func LaneOwner(t savedtask.Task) string {
	if member := strings.TrimSpace(t.Owner()); address(member) {
		return member
	}
	return ""
}

// address is agentrun's rule for an owner (ErrNotAnOwner): one email address.
func address(s string) bool {
	local, host, ok := strings.Cut(s, "@")
	return ok && local != "" && host != "" && !strings.ContainsAny(host, "@") && !strings.ContainsAny(s, " \t")
}
