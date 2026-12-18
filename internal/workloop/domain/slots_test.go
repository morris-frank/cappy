package domain_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// One reason leads, and the order is the rule.
func TestOneReasonLeadsWhySlotsAreEmpty(t *testing.T) {
	held := domain.Gate{Held: 30 * time.Minute, Reason: "operator away"}
	exits := []domain.Exit{{At: noon.Add(-2 * time.Minute)}, {At: noon.Add(-5 * time.Minute)}}
	cases := []struct {
		name  string
		facts domain.SlotFacts
		idle  domain.Idle
		until time.Time
	}{
		{"a tripped ceiling outranks an exit", domain.SlotFacts{Running: 1, Exits: exits, Waiting: 2, Tripped: "a started 3 times"}, domain.IdleTripped, time.Time{}},
		{"a hold outranks an exit, until it ends", domain.SlotFacts{Running: 1, Exits: exits, Waiting: 2, Gate: held}, domain.IdleHeld, noon.Add(30 * time.Minute)},
		{"an item held by an exit, until the oldest's debounce", domain.SlotFacts{Running: 1, Exits: exits, Waiting: 2}, domain.IdleIntegrating, noon.Add(-5*time.Minute + domain.Debounce)},
		{"an item held by an exit with nothing running integrates now", domain.SlotFacts{Exits: exits, Waiting: 1}, domain.IdleIntegrating, time.Time{}},
		{"an item held by an exit in integration, until it ends", domain.SlotFacts{Running: 1, Exits: exits, Waiting: 1, Integrating: true}, domain.IdleIntegrating, time.Time{}},
		{"an exit holding no item is not the reason", domain.SlotFacts{Running: 1, Exits: exits, LastRefill: noon}, domain.IdlePlan, noon.Add(domain.RefillRetry)},
		{"otherwise the plan, until the retry", domain.SlotFacts{Running: 1, LastRefill: noon}, domain.IdlePlan, noon.Add(domain.RefillRetry)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := domain.SlotsAt(c.facts, noon)
			if got.Idle != c.idle || !got.Until.Equal(c.until) || got.Running != c.facts.Running || got.Exits != len(c.facts.Exits) || got.Waiting != c.facts.Waiting {
				t.Errorf("SlotsAt = %+v, want %s until %v", got, c.idle, c.until)
			}
		})
	}
}
