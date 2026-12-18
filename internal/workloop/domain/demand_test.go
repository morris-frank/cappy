package domain_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// Demand is low only when every fact was read and says so, whatever the hour:
// an idle afternoon is the same state as an idle night.
func TestLowDemandNeedsEveryFactRead(t *testing.T) {
	night := time.Date(2026, 10, 7, 23, 30, 0, 0, time.Local)
	quiet := func() domain.DemandFacts {
		return domain.DemandFacts{
			TasksRead:   true,
			Created:     []time.Time{night.Add(-5 * time.Hour)},
			Refill:      &domain.Refilled{At: night.Add(-time.Minute), Left: map[domain.Left]int{domain.LeftCapacity: 2, domain.LeftRunning: 1}},
			Gate:        &domain.Gate{Reason: "the clock's"},
			CeilingRead: true,
			RunningRead: true,
			Running:     1,
			Cap:         3,
		}
	}
	cases := []struct {
		name string
		edit func(*domain.DemandFacts)
		now  time.Time
		low  bool
	}{
		{"every fact quiet at night", func(*domain.DemandFacts) {}, night, true},
		{"every fact quiet in the afternoon", func(*domain.DemandFacts) {}, time.Date(2026, 10, 8, 15, 38, 0, 0, time.Local), true},
		{"a task created within two hours", func(f *domain.DemandFacts) { f.Created = append(f.Created, night.Add(-time.Hour)) }, night, false},
		{"tasks unread", func(f *domain.DemandFacts) { f.TasksRead = false }, night, false},
		{"an item left for a reason other than capacity", func(f *domain.DemandFacts) { f.Refill.Left[domain.LeftHeld] = 1 }, night, false},
		{"a refactor item left for demand", func(f *domain.DemandFacts) { f.Refill.Left[domain.LeftLowDemand] = 1 }, night, true},
		{"no refill read", func(f *domain.DemandFacts) { f.Refill = nil }, night, false},
		{"a closed gate", func(f *domain.DemandFacts) { f.Gate = &domain.Gate{Held: time.Hour, Reason: "away"} }, night, false},
		{"no gate read", func(f *domain.DemandFacts) { f.Gate = nil }, night, false},
		{"a tripped ceiling", func(f *domain.DemandFacts) { f.Tripped = "a started 3 times" }, night, false},
		{"the ceiling unread", func(f *domain.DemandFacts) { f.CeilingRead = false }, night, false},
		{"running at the cap", func(f *domain.DemandFacts) { f.Running = 3 }, night, false},
		{"running unread", func(f *domain.DemandFacts) { f.RunningRead = false }, night, false},
		{"no cap read", func(f *domain.DemandFacts) { f.Cap = 0 }, night, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := quiet()
			c.edit(&f)
			got := domain.LowDemandAt(f, c.now)
			if got.Low != c.low {
				t.Errorf("LowDemandAt = %+v, want low %v", got, c.low)
			}
		})
	}
}

// The zero value is not low, as Idle's is unknown.
func TestNothingReadIsNotLowDemand(t *testing.T) {
	if got := domain.LowDemandAt(domain.DemandFacts{}, time.Date(2026, 10, 8, 1, 0, 0, 0, time.Local)); got.Low {
		t.Errorf("LowDemandAt(zero) = %+v, want not low", got)
	}
}
