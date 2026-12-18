package app

import (
	"context"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// Quotas reads what a codex home's own rollouts last stated about its limits,
// the zero Quota where they state none. Implemented by adapter.CodexRollouts,
// which reads no token and makes no request: the reading is as old as the
// home's last turn, so it is judged by its windows' resets and not by
// domain.MaxReadingAge.
type Quotas interface {
	Read(ctx context.Context, home string) (domain.Quota, error)
}

// CodexReading is q where it still says something, or why it does not. A
// window past its resets_at has refilled since the turn that stated it, so it
// is dropped rather than read as 0% — nobody knows what it holds now — and a
// reading with no window left is no reading.
func CodexReading(q domain.Quota, err error, now time.Time) (domain.Quota, string) {
	switch {
	case err != nil:
		return domain.Quota{}, "its rollouts could not be read"
	case !q.Known():
		return domain.Quota{}, "its rollouts state no rate_limits"
	}
	var held []domain.QuotaWindow
	for _, w := range q.Windows {
		if w.ResetsAt.IsZero() || now.Before(w.ResetsAt) {
			held = append(held, w)
		}
	}
	if len(held) == 0 {
		return domain.Quota{}, "expired: stated " + domain.Ago(now.Sub(q.ReadAt)) + " ago"
	}
	q.Windows = held
	return q, ""
}

// codexHome is the CODEX_HOME a slot runs under, "" for any other slot.
func codexHome(slot domain.Slot) string {
	for _, kv := range slot.Credential.Env {
		if home, ok := strings.CutPrefix(kv, "CODEX_HOME="); ok {
			return home
		}
	}
	return ""
}

// quotaKey is where a slot's reading is held: its account where it states
// one, which is how the usage source's readings are matched, else the agent and the
// subscription's name — a codex home states no account.
func quotaKey(slot domain.Slot) string {
	if a := slot.Credential.Account; a != "" {
		return strings.ToLower(a)
	}
	return slot.Agent + ":" + slot.Credential.Name
}
