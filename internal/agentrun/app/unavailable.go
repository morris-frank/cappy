package app

import (
	"context"
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// UnavailableStore keeps which subscriptions had their credential refused,
// and until when, beyond the process that saw it: a wave, a pass and `cappy-worker
// account show` are three processes, and each would otherwise rediscover a missing
// seat by spending a launch on it. Implemented by adapter.Unavailable.
type UnavailableStore interface {
	Mark(ctx context.Context, u domain.Unavailable) error
	List(ctx context.Context) ([]domain.Unavailable, error)
}

// refusalWindow bounds how soon after starting a session may end on a
// refused credential and still be handed to the next slot. See onDone.
const refusalWindow = 30 * time.Second

// refused reports why slot is out, where its credential was refused — seen by
// this process, or marked in the store by another. An unreadable store is no
// refusal: parking a subscription on a read that failed is less evidence than
// launching and being refused again.
func (s Service) refused(ctx context.Context, slot domain.Slot) (domain.Unavailable, bool) {
	now := s.now()
	if u, ok := s.Credentials.Refused(slot, now); ok {
		return u, true
	}
	if s.Unavailable == nil || slot.Credential.Name == "" {
		return domain.Unavailable{}, false
	}
	marks, err := s.Unavailable.List(ctx)
	if err != nil {
		return domain.Unavailable{}, false
	}
	for _, u := range marks {
		if u.Name == slot.Credential.Name && now.Before(u.Until) {
			s.Credentials.Refuse(slot, u)
			return u, true
		}
	}
	return domain.Unavailable{}, false
}

// refuse parks slot and marks it for every other process. A mark that could
// not be written costs the others one refused launch each, never this one.
func (s Service) refuse(ctx context.Context, slot domain.Slot, u domain.Unavailable) {
	s.Credentials.Refuse(slot, u)
	if s.Unavailable != nil && slot.Credential.Name != "" {
		u.Name = slot.Credential.Name
		_ = s.Unavailable.Mark(context.WithoutCancel(ctx), u)
	}
}

// slotLabel is how a note names a slot: its subscription, or the agent under
// the ambient login.
func slotLabel(slot domain.Slot) string {
	if slot.Credential.Name == "" {
		return slot.Agent + " (ambient login)"
	}
	return slot.Agent + "@" + slot.Credential.Name
}

func sameSlot(a, b domain.Slot) bool {
	return a.Agent == b.Agent && a.Credential.Name == b.Credential.Name
}

// fellThrough is what a run record and a Notice say when a launch did not run
// where it would have: which subscription refused, why, and where it went.
func fellThrough(session string, from domain.Slot, u domain.Unavailable, to domain.Slot) string {
	why := fmt.Sprintf("%s has %s until %s", slotLabel(from), u.Reason, u.Until.Format("15:04"))
	if session != "" {
		return fmt.Sprintf("session %s not resumed: %s; a fresh session under %s", session, why, slotLabel(to))
	}
	return fmt.Sprintf("%s; fell through to %s", why, slotLabel(to))
}
