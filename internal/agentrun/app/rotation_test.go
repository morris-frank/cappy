package app_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

var rotationNow = time.Date(2026, 9, 26, 7, 40, 0, 0, time.UTC)

func usageAt(account, status string, fetched time.Time) app.AccountUsage {
	return app.AccountUsage{Account: account, Status: status, Quota: domain.Quota{ReadAt: fetched, Windows: []domain.QuotaWindow{
		{Name: "five_hour", Kind: domain.QuotaSession, Utilization: 0.11},
	}}}
}

func TestMeasureMatchesByAccount(t *testing.T) {
	entries := domain.Entries([]domain.Profile{{Dir: "/p/m", Account: "Milo@acme.example"}, {Dir: "/p/x", Account: "x@acme.example"}})
	got := app.Measure(entries, []app.AccountUsage{usageAt("milo@acme.example", "ok", rotationNow.Add(-2*time.Minute))}, nil, nil, rotationNow)
	if !got[0].Measured() {
		t.Fatalf("milo = %+v, want measured", got[0])
	}
	if got[1].Measured() || got[1].Unmeasured != "no profile measured this account" {
		t.Fatalf("x = %+v, want unmeasured with a reason", got[1])
	}
}

// A login the source could not measure says why in its status, and a reading
// that stopped moving goes stale. Either alone is not a reading.
func TestAnExpiredTokenIsNotAReading(t *testing.T) {
	entries := domain.Entries([]domain.Profile{{Dir: "/p/a", Account: "a@x"}, {Dir: "/p/b", Account: "b@x"}})
	got := app.Measure(entries, []app.AccountUsage{
		usageAt("a@x", "the login is dead (invalid_grant): log in again", rotationNow.Add(-time.Minute)),
		usageAt("b@x", "ok", rotationNow.Add(-9*time.Hour)),
	}, nil, nil, rotationNow)
	for _, e := range got {
		if e.Measured() {
			t.Fatalf("%s = %+v, want no reading", e.Name, e.Quota)
		}
	}
	if got[0].Unmeasured != "the login is dead (invalid_grant): log in again" || got[1].Unmeasured != "too old: fetched 9h ago" {
		t.Fatalf("reasons = %q, %q", got[0].Unmeasured, got[1].Unmeasured)
	}
	if _, out := got[1].Unavailability(rotationNow); out {
		t.Fatal("an unmeasured entry is not a spent one")
	}
}

// A desk's reading two hours old still stands while its weekly window has not
// reset: an entry measured, stale, carrying where it came from. Past that
// reset it is still the desk's reading, its window known empty since.
func TestAStaleReadingHoldsPastItsWindowsResets(t *testing.T) {
	entries := domain.Entries([]domain.Profile{{Dir: "/p/m", Account: "m@x"}})
	u := usageAt("m@x", "ok", rotationNow.Add(-2*time.Hour))
	u.Quota.Source = domain.SourceDesk
	u.Quota.Windows = append(u.Quota.Windows, domain.QuotaWindow{Name: "seven_day", Kind: domain.QuotaWeekly, Utilization: 0.3, ResetsAt: rotationNow.Add(time.Hour)})
	got := app.Measure(entries, []app.AccountUsage{u}, nil, nil, rotationNow)
	if !got[0].Measured() || got[0].Quota.Fresh(rotationNow) || got[0].Quota.Source != domain.SourceDesk {
		t.Fatalf("m = %+v, want a stale desk reading", got[0])
	}
	got = app.Measure(entries, []app.AccountUsage{u}, nil, nil, rotationNow.Add(2*time.Hour))
	if !got[0].Measured() || got[0].Quota.Source != domain.SourceDesk || got[0].Quota.Remaining() != 1 {
		t.Fatalf("m past every reset = %+v, want the desk's stale reading, every window empty", got[0])
	}
}

func TestNoUsageSourceIsNotConsulted(t *testing.T) {
	entries := domain.Entries([]domain.Profile{{Dir: "/p/a", Account: "a@x"}})
	absent := fmt.Errorf("%w: none wired", app.ErrNotConsulted)
	got := app.Measure(entries, nil, absent, nil, rotationNow)
	if got[0].Measured() || got[0].Quota.Remaining() != 0 || got[0].Unmeasured != "not consulted: none wired" {
		t.Fatalf("entry = %+v, want unmeasured as not consulted, never read as zero", got[0])
	}
	if usable, _ := domain.Order(got, rotationNow); len(usable) != 1 {
		t.Fatal("not consulted keeps an entry in the rotation")
	}
}

func TestMeasureLaysRefusalsByName(t *testing.T) {
	entries := domain.Entries([]domain.Profile{{Dir: "/p/f", Account: "fraser@acme.example"}})
	marks := []domain.Unavailable{
		{Name: "fraser", Reason: domain.ReasonNoSeat, Until: rotationNow.Add(time.Hour)},
		{Name: "gone", Reason: domain.ReasonNoSeat, Until: rotationNow.Add(time.Hour)},
	}
	got := app.Measure(entries, nil, app.ErrNotConsulted, marks, rotationNow)
	if u, out := got[0].Unavailability(rotationNow); !out || u.Reason != domain.ReasonNoSeat {
		t.Fatalf("fraser = %+v, want no seat", got[0])
	}
}

func TestReadRotationWithNoSourceIsNotConsulted(t *testing.T) {
	env := map[string]string{app.EnvClaudeCredentials: "/p/m"}
	got := app.ReadRotation(context.Background(), func(k string) string { return env[k] },
		accountsOf{"/p/m": "m@x"}, nil, nil, nil, nil, domain.Pins{Last: []string{"m"}}, rotationNow)
	if len(got) != 1 || got[0].Unmeasured != "not consulted" || got[0].Pin != domain.PinLast {
		t.Fatalf("rotation = %+v", got)
	}
}
