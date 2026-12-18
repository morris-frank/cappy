package domain_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

func TestNoReadingIsNotAFreshSubscription(t *testing.T) {
	// The distinction the whole type exists for: a subscription cappy holds no
	// token for has no reading, and a reading of zero means nothing spent.
	var none domain.Quota
	if none.Known() {
		t.Error("the zero Quota reports itself as a reading")
	}
	if none.String() != "" {
		t.Errorf("the zero Quota renders %q, want empty", none.String())
	}

	fresh := domain.Quota{Windows: []domain.QuotaWindow{{Name: "five_hour", Kind: domain.QuotaSession}}}
	if !fresh.Known() || fresh.String() == "" {
		t.Errorf("a reading of nothing spent renders %q and Known=%v", fresh.String(), fresh.Known())
	}
}

func TestAWeeklyWindowSpendsTheSubscriptionJustAsASessionOneDoes(t *testing.T) {
	quota := domain.Quota{Windows: []domain.QuotaWindow{
		{Name: "five_hour", Kind: domain.QuotaSession, Utilization: 0.1},
		{Name: "seven_day_opus", Kind: domain.QuotaWeekly, Model: "opus", Utilization: 1},
	}}
	if !quota.Spent() {
		t.Error("a spent weekly window left the subscription reading as usable")
	}
	worst, ok := quota.Constraining()
	if !ok || worst.Model != "opus" {
		t.Errorf("constraining window = %+v, %v; want the opus weekly one", worst, ok)
	}
	if got := quota.Remaining(); got != 0 {
		t.Errorf("Remaining() = %v, want 0", got)
	}
}

func TestTheRestLastsUntilTheLastSpentWindowRefills(t *testing.T) {
	// Resting until the session window returns would spend a launch
	// rediscovering the weekly one.
	soon := time.Date(2026, 9, 18, 10, 0, 0, 0, time.UTC)
	monday := time.Date(2026, 9, 21, 0, 0, 0, 0, time.UTC)
	quota := domain.Quota{Windows: []domain.QuotaWindow{
		{Kind: domain.QuotaSession, Utilization: 1, ResetsAt: soon},
		{Kind: domain.QuotaWeekly, Utilization: 1, ResetsAt: monday},
	}}
	if got := quota.SpentUntil(); !got.Equal(monday) {
		t.Errorf("SpentUntil() = %s, want %s", got, monday)
	}

	// A window that is not spent never decides the rest, however far away its
	// own reset is.
	partial := domain.Quota{Windows: []domain.QuotaWindow{
		{Kind: domain.QuotaSession, Utilization: 1, ResetsAt: soon},
		{Kind: domain.QuotaWeekly, Utilization: 0.4, ResetsAt: monday},
	}}
	if got := partial.SpentUntil(); !got.Equal(soon) {
		t.Errorf("SpentUntil() = %s, want %s", got, soon)
	}
}

func TestAnUnrecognisedWindowStillCountsAsALimit(t *testing.T) {
	quota := domain.Quota{Windows: []domain.QuotaWindow{
		{Name: "thirty_day_beta", Kind: domain.QuotaOther, Utilization: 1},
	}}
	if !quota.Spent() {
		t.Error("a window cappy cannot name was dropped rather than honoured")
	}
}

func TestTheReadingRendersWorstFirst(t *testing.T) {
	quota := domain.Quota{Windows: []domain.QuotaWindow{
		{Kind: domain.QuotaSession, Utilization: 0.12},
		{Kind: domain.QuotaWeekly, Model: "opus", Utilization: 0.9},
	}}
	if got, want := quota.String(), "weekly/opus 90%, session 12%"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

// A reading taken elsewhere, three hours ago: the 5-hour window reset an hour
// ago and so is known empty as of then, while the weekly one still holds
// until its own reset — each window by its own clock, not by the reading's age.
func TestEachWindowHoldsUntilItsOwnReset(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	q := domain.Quota{ReadAt: now.Add(-3 * time.Hour), Source: domain.SourceDesk, Windows: []domain.QuotaWindow{
		{Name: "five_hour", Kind: domain.QuotaSession, Utilization: 1, ResetsAt: now.Add(-time.Hour)},
		{Name: "seven_day", Kind: domain.QuotaWeekly, Utilization: 0.4, ResetsAt: now.Add(48 * time.Hour)},
		{Name: "unstated", Kind: domain.QuotaOther, Utilization: 0.9},
	}}
	got, ok := q.AsOf(now)
	if !ok || got.Fresh(now) {
		t.Fatalf("AsOf = %+v, %v; want a stale reading still holding", got, ok)
	}
	if len(got.Windows) != 2 || got.Windows[0].Utilization != 0 || got.Windows[1].Utilization != 0.4 {
		t.Fatalf("windows = %+v; want 5h empty since its reset, 7d as read, the resetless one dropped", got.Windows)
	}
	if got.Spent() {
		t.Fatal("a window past its reset is not spent")
	}
	later := now.Add(49 * time.Hour)
	got, ok = q.AsOf(later)
	if !ok || got.Fresh(later) || got.Source != domain.SourceDesk || !got.ReadAt.Equal(q.ReadAt) {
		t.Fatalf("AsOf past every reset = %+v, %v; want known, still stale, still the desk's reading", got, ok)
	}
	if len(got.Windows) != 2 || got.Remaining() != 1 {
		t.Fatalf("windows = %+v; want every window empty as of its reset", got.Windows)
	}
	if _, ok := (domain.Quota{ReadAt: q.ReadAt, Windows: q.Windows[2:]}).AsOf(now); ok {
		t.Fatal("a stale reading whose only window states no reset says nothing about now")
	}
}

func TestOnlyARecentOwnReadingIsFresh(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	own := domain.Quota{ReadAt: now.Add(-time.Minute), Windows: []domain.QuotaWindow{{Kind: domain.QuotaSession}}}
	desk := own
	desk.Source = domain.SourceDesk
	if !own.Fresh(now) || desk.Fresh(now) || own.Fresh(now.Add(domain.MaxReadingAge)) {
		t.Fatal("fresh is this process's own reading under MaxReadingAge, nothing else")
	}
	if _, ok := own.AsOf(now); !ok {
		t.Fatal("a fresh reading holds whatever its windows stated")
	}
}
