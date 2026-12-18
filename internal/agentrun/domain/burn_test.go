package domain_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

var burnNow = time.Date(2026, 9, 18, 12, 30, 0, 0, time.UTC)

func usageAt(ago time.Duration, input, output, cacheCreation int64) domain.Usage {
	return domain.Usage{
		At:                  burnNow.Add(-ago),
		InputTokens:         input,
		OutputTokens:        output,
		CacheCreationTokens: cacheCreation,
	}
}

// A cache read is most of the volume and the cheap part of it, so the weighting
// is the whole point of the unit. There is no field for a cache read at all,
// which is what this asserts from the other side: the sum is exactly the three
// that are there.
func TestUnitsWeighOutputAndCountNoCacheRead(t *testing.T) {
	if got := usageAt(0, 10, 5, 2).Units(); got != 10+5*domain.BurnOutputWeight+2 {
		t.Errorf("units = %d, want the weighted sum of the three fields", got)
	}
}

func TestBurnOfSumsTheHoursEachSpanCovers(t *testing.T) {
	burn := domain.BurnOf([]domain.Usage{
		usageAt(10*time.Minute, 100, 0, 0),
		usageAt(2*time.Hour, 50, 0, 0),
		usageAt(4*time.Hour+45*time.Minute, 25, 0, 0),
		usageAt(30*time.Hour, 1000, 0, 0),
	}, burnNow)

	if burn.Samples != 4 {
		t.Fatalf("samples = %d, want every record in the window", burn.Samples)
	}
	if burn.LastHour != 100 {
		t.Errorf("last hour = %d, want 100", burn.LastHour)
	}
	if burn.LastFiveHours != 175 {
		t.Errorf("last five hours = %d, want the three records inside it", burn.LastFiveHours)
	}
}

// The week is one bucket per hour, oldest first and ending in the hour the
// reading was taken, so a plot of it lines up with the clock.
func TestBurnOfKeepsTheWeekHourByHour(t *testing.T) {
	burn := domain.BurnOf([]domain.Usage{
		usageAt(10*time.Minute, 100, 0, 0),
		usageAt(30*time.Hour, 1000, 0, 0),
	}, burnNow)

	if len(burn.Hourly) != 168 {
		t.Fatalf("hourly = %d buckets, want one per hour of the week", len(burn.Hourly))
	}
	if last, ago := burn.Hourly[167], burn.Hourly[167-30]; last != 100 || ago != 1000 {
		t.Errorf("this hour = %d and thirty hours ago = %d, want 100 and 1000", last, ago)
	}
	if !burn.At.Equal(burnNow) {
		t.Errorf("at = %v, want the reading's moment", burn.At)
	}
	if none := domain.BurnOf(nil, burnNow); none.Hourly != nil {
		t.Errorf("an unread week = %v, want no buckets rather than zeros", none.Hourly)
	}
}

// A record older than the window is not a small contribution, it is not a
// contribution: the median is a claim about the last seven days.
func TestBurnOfIgnoresRecordsOutsideTheWindow(t *testing.T) {
	burn := domain.BurnOf([]domain.Usage{
		usageAt(domain.BurnWindow+time.Hour, 1000, 0, 0),
	}, burnNow)

	if burn.Known() {
		t.Errorf("burn = %+v, want no reading at all", burn)
	}
}

// The median is over ACTIVE stretches. A week that was worked for one evening
// and idle otherwise has a median of that evening's stretches, not of zero —
// a zero median would make every subsequent hour read as an unbounded spike.
func TestTheMedianSkipsIdleStretchesAndTheRatioIsAgainstIt(t *testing.T) {
	var usage []domain.Usage
	// Three days ago: two hours at 100 units each, so every stretch covering
	// them is 100 or 200.
	usage = append(usage,
		usageAt(72*time.Hour, 100, 0, 0),
		usageAt(71*time.Hour, 100, 0, 0),
		// The last five hours: 400 units, twice the busiest past stretch.
		usageAt(2*time.Hour, 400, 0, 0),
	)
	burn := domain.BurnOf(usage, burnNow)

	if burn.MedianFiveHours <= 0 {
		t.Fatalf("median = %d, want the active stretches only", burn.MedianFiveHours)
	}
	if burn.LastFiveHours != 400 {
		t.Fatalf("last five hours = %d", burn.LastFiveHours)
	}
	want := float64(400) / float64(burn.MedianFiveHours)
	if burn.Ratio != want {
		t.Errorf("ratio = %v, want %v — the last stretch over the median one", burn.Ratio, want)
	}
}

// Nothing to compare against is not a ratio of zero meaning "idle"; it is the
// absence of the comparison, and the board says so rather than drawing 0.00.
func TestNoMedianIsNoRatio(t *testing.T) {
	burn := domain.BurnOf([]domain.Usage{usageAt(10*time.Minute, 100, 0, 0)}, burnNow)
	if burn.MedianFiveHours == 0 && burn.Ratio != 0 {
		t.Errorf("ratio = %v with no median, want zero", burn.Ratio)
	}
	if !burn.Known() {
		t.Error("a single record is still a reading")
	}
}
