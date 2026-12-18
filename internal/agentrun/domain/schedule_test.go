package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

func TestAScheduleIsACronExpressionOrAnInterval(t *testing.T) {
	for _, tt := range []struct {
		give     string
		spec     string
		interval time.Duration
	}{
		{"6h", "6h", 6 * time.Hour},
		{"90m", "90m", 90 * time.Minute},
		{"1m", "1m", time.Minute},
		{"0 9 * * 1-5", "0 9 * * 1-5", 0},
		{"  */15   *  * * *  ", "*/15 * * * *", 0},
		{"0,30 8-18/2 1 1-12/3 0,7", "0,30 8-18/2 1 1-12/3 0,7", 0},
	} {
		got, err := domain.ParseWhen(tt.give)
		if err != nil {
			t.Errorf("domain.ParseWhen(%q): %v", tt.give, err)
			continue
		}
		if got.Spec != tt.spec || got.Interval != tt.interval || got.IsCron() != (tt.interval == 0) {
			t.Errorf("domain.ParseWhen(%q) = %+v, want spec %q interval %s", tt.give, got, tt.spec, tt.interval)
		}
	}
}

func TestEverythingElseIsNotASchedule(t *testing.T) {
	for _, give := range []string{
		"", "tomorrow", "30s", "-1h", "0h",
		"* * * *", "0 0 * * * *", // four and six fields
		"60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "* * * * 8",
		"5-1 * * * *", "*/0 * * * *", "*/x * * * *", "1- * * * *",
		"0 9 * * MON", "0 0 1 JAN *", "@daily", "0 0 L * *", "0 0 ? * *",
	} {
		if _, err := domain.ParseWhen(give); !errors.Is(err, domain.ErrNotASchedule) {
			t.Errorf("domain.ParseWhen(%q) err = %v, want ErrNotASchedule", give, err)
		}
	}
}

func mustSchedule(t *testing.T, when string, created time.Time) domain.Schedule {
	t.Helper()
	w, err := domain.ParseWhen(when)
	if err != nil {
		t.Fatalf("domain.ParseWhen(%q): %v", when, err)
	}
	return domain.Schedule{Task: "task", When: w, Created: created}
}

func TestTheNextFireOfACronExpressionIsItsFirstMatchingMinute(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("no zone database: %v", err)
	}
	at := func(s string) time.Time {
		tm, err := time.ParseInLocation("2006-01-02 15:04", s, berlin)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	for _, tt := range []struct {
		when, after, want string
	}{
		// 2026-09-24 is a Thursday.
		{"*/15 * * * *", "2026-09-24 10:07", "2026-09-24 10:15"},
		{"*/15 * * * *", "2026-09-24 10:15", "2026-09-24 10:30"},
		{"0 9 * * 1-5", "2026-09-24 09:00", "2026-09-25 09:00"},
		{"0 9 * * 1-5", "2026-09-25 10:00", "2026-09-28 09:00"},
		{"30 8-18/2 * * *", "2026-09-24 18:31", "2026-09-25 08:30"},
		{"0 0 1 1 *", "2026-09-24 00:00", "2027-01-01 00:00"},
		{"0 0 * * 7", "2026-09-24 00:00", "2026-09-27 00:00"},
		// Both day fields restricted: either one fires, as Vixie cron reads it.
		{"0 0 1 * 1", "2026-09-24 00:00", "2026-09-28 00:00"},
		{"0 0 29 2 *", "2026-09-24 00:00", "2028-02-29 00:00"},
		// Clocks skip 02:00–03:00 on 2027-03-28: the skipped time waits a day.
		{"30 2 * * *", "2027-03-27 03:00", "2027-03-29 02:30"},
	} {
		got := mustSchedule(t, tt.when, time.Time{}).Next(at(tt.after))
		if !got.Equal(at(tt.want)) {
			t.Errorf("Next(%q after %s) = %s, want %s", tt.when, tt.after, got, tt.want)
		}
	}

	// Clocks repeat 02:00–03:00 on 2026-10-25: the repeated hour fires once.
	s := mustSchedule(t, "30 2 * * *", time.Time{})
	first := s.Next(at("2026-10-25 01:00"))
	if second := s.Next(first); second.Sub(first) < 23*time.Hour {
		t.Errorf("a repeated hour fired twice: %s then %s", first, second)
	}
}

func TestACronExpressionIsReadInTheLocationItIsHanded(t *testing.T) {
	tokyo := time.FixedZone("JST", 9*3600)
	after := time.Date(2026, 9, 24, 0, 0, 0, 0, time.UTC) // 09:00 in Tokyo
	s := mustSchedule(t, "0 10 * * *", time.Time{})
	if got, want := s.Next(after.In(tokyo)), time.Date(2026, 9, 24, 10, 0, 0, 0, tokyo); !got.Equal(want) {
		t.Errorf("Next in Tokyo = %s, want %s", got, want)
	}
	if got, want := s.Next(after), time.Date(2026, 9, 24, 10, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("Next in UTC = %s, want %s", got, want)
	}
}

func TestADateNoCalendarHoldsNeverFires(t *testing.T) {
	s := mustSchedule(t, "0 0 31 2 *", time.Time{})
	if got := s.Next(time.Date(2026, 9, 24, 0, 0, 0, 0, time.UTC)); !got.IsZero() {
		t.Errorf("Next = %s, want never", got)
	}
	if s.Due(time.Time{}, time.Date(2040, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Error("a schedule that never fires is due")
	}
}

func TestAnIntervalIsAnchoredAtItsCreation(t *testing.T) {
	created := time.Date(2026, 9, 24, 10, 7, 0, 0, time.UTC)
	s := mustSchedule(t, "6h", created)
	for _, tt := range []struct{ after, want time.Time }{
		{created.Add(-time.Hour), created.Add(6 * time.Hour)},
		{created, created.Add(6 * time.Hour)},
		{created.Add(6 * time.Hour), created.Add(12 * time.Hour)},
		{created.Add(40 * time.Hour), created.Add(42 * time.Hour)},
	} {
		if got := s.Next(tt.after); !got.Equal(tt.want) {
			t.Errorf("Next(%s) = %s, want %s", tt.after, got, tt.want)
		}
	}
}

func TestAScheduleIsDueOnceHoweverManyWindowsItMissed(t *testing.T) {
	created := time.Date(2026, 9, 24, 10, 0, 0, 0, time.UTC)
	for _, when := range []string{"1h", "0 * * * *"} {
		s := mustSchedule(t, when, created)
		if s.Due(time.Time{}, created.Add(59*time.Minute)) {
			t.Errorf("%s: due before its first fire time", when)
		}
		if !s.Due(time.Time{}, created.Add(time.Hour)) {
			t.Errorf("%s: not due at its first fire time", when)
		}
		// Down for a day: one fire on waking, then nothing until the next window.
		woke := created.Add(24*time.Hour + 30*time.Minute)
		if !s.Due(created, woke) {
			t.Errorf("%s: not due after a day of missed windows", when)
		}
		if s.Due(woke, woke.Add(time.Minute)) || s.Due(woke, woke.Add(29*time.Minute)) {
			t.Errorf("%s: due again inside the window it already fired in", when)
		}
	}
}

func TestAScheduleStoredInUTCIsDueOnTheWallClockItIsAskedIn(t *testing.T) {
	tokyo := time.FixedZone("JST", 9*3600)
	created := time.Date(2026, 9, 23, 12, 0, 0, 0, time.UTC)
	s := mustSchedule(t, "0 10 * * *", created)
	if !s.Due(time.Time{}, time.Date(2026, 9, 24, 10, 0, 0, 0, tokyo)) {
		t.Error("not due at ten in Tokyo")
	}
	if s.Due(time.Time{}, time.Date(2026, 9, 24, 9, 59, 0, 0, tokyo)) {
		t.Error("due before ten in Tokyo, which is after ten in UTC")
	}
}
