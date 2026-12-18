package domain

import (
	"sort"
	"time"
)

// How fast this machine has been spending, read from the transcripts the agent
// CLI writes for itself rather than from a vendor endpoint. It is the third
// kind of claim on the quota board and the weakest of the three: a Quota is
// what the vendor says is left, a rotation member is what an operator
// configured, and a Burn is neither — it is cappy counting tokens that have
// already been spent and comparing them against this machine's own history.
//
// It exists because the other two cannot pace a loop. A reading says how much
// of a window is gone and nothing about whether the last hour was unusual for
// this desk; the pacing decision the work loop makes needs exactly that, and
// nobody knows this account's real ceiling in units. So the load-bearing
// number here is a RATIO against a trailing median, which calibrates itself.

// BurnWindow is how far back a Burn looks. Seven days is the shortest span
// that holds a weekend and a working week, which is what makes the median it
// produces a statement about this desk rather than about which day it is.
const BurnWindow = 7 * 24 * time.Hour

// BurnStretch is the span a burn figure and the median are both measured over.
// It matches the vendor's own short window, so "the last five hours" on this
// block and a session window on the block above are about the same amount of
// time.
const BurnStretch = 5 * time.Hour

// Usage is one assistant message's token cost, as the transcript recorded it.
//
// There is no field for cache reads and that absence is the decision: they are
// the cheap part and they are most of the volume, so counting them would drown
// the signal the expensive parts carry. A type that carried them and dropped
// them at the sum would leave the next reader wondering which sum was right.
type Usage struct {
	At time.Time
	// InputTokens is fresh input — what was not served from the cache.
	InputTokens int64
	// OutputTokens is what the model wrote, weighted BurnOutputWeight times an
	// input token because that is roughly what it is priced at everywhere
	// cappy runs. It is a weighting and not a price: these units are
	// comparable to each other and to nothing else.
	OutputTokens int64
	// CacheCreationTokens is what was written into the cache, which is paid
	// for once at roughly the input rate.
	CacheCreationTokens int64
}

// BurnOutputWeight is what an output token counts for against an input one.
const BurnOutputWeight = 4

// Units is this message's weighted cost.
func (u Usage) Units() int64 {
	return u.OutputTokens*BurnOutputWeight + u.CacheCreationTokens + u.InputTokens
}

// Burn is what the last hour, the last five hours and the last week say.
type Burn struct {
	// Samples is how many usage records the window held. Zero is the whole
	// reading: see Known.
	Samples int
	// LastHour and LastFiveHours are units spent in the hour buckets those
	// spans cover.
	LastHour      int64
	LastFiveHours int64
	// MedianFiveHours is the median ACTIVE five-hour stretch of the window.
	// Idle stretches are excluded deliberately — a median dragged to zero by a
	// sleeping laptop would make every working hour look like a spike.
	MedianFiveHours int64
	// Ratio is LastFiveHours over MedianFiveHours, and zero where there is no
	// median to compare against. It is the number a pacing decision is
	// actually made from, because it is the only one calibrated against
	// anything.
	Ratio float64
	// Hourly is the units spent in each of the window's last BurnWindow hours,
	// oldest first, the last the hour At falls in; nil where nothing was read,
	// so an unread week is never a week of zeros.
	Hourly []int64
	// At is the moment the burn was read at.
	At time.Time
}

// Known reports whether anything was read. A window with no records is not a
// quiet week reported as zero: an unconfigured profile directory and a genuine
// idle week produce identical counts, and a caller told "zero" would pace as
// though the machine were free. Callers say "no reading" instead.
func (b Burn) Known() bool { return b.Samples > 0 }

// BurnOf reports the burn the given usage implies at now.
//
// Records are bucketed by the hour they fall in, which is the resolution the
// stretches below are walked at: an exact rolling sum would make the median a
// statement about where the walk happened to start.
func BurnOf(usage []Usage, now time.Time) Burn {
	buckets := make(map[int64]int64, len(usage)/8+1)
	burn := Burn{}
	oldest := now.Add(-BurnWindow)
	for _, u := range usage {
		if u.At.Before(oldest) || u.At.After(now) {
			continue
		}
		burn.Samples++
		buckets[hourOf(u.At)] += u.Units()
	}
	if burn.Samples == 0 {
		return burn
	}

	spent := func(span time.Duration) int64 {
		first := hourOf(now.Add(-span))
		var total int64
		for hour, units := range buckets {
			if hour >= first {
				total += units
			}
		}
		return total
	}
	burn.At = now
	burn.Hourly = make([]int64, BurnWindow/time.Hour)
	for i := range burn.Hourly {
		burn.Hourly[i] = buckets[hourOf(now)-int64(len(burn.Hourly)-1-i)]
	}
	burn.LastHour = spent(time.Hour)
	burn.LastFiveHours = spent(BurnStretch)

	stretch := int64(BurnStretch / time.Hour)
	var active []int64
	for end := hourOf(oldest) + stretch; end <= hourOf(now); end++ {
		var total int64
		for hour := end - stretch; hour < end; hour++ {
			total += buckets[hour]
		}
		if total > 0 {
			active = append(active, total)
		}
	}
	burn.MedianFiveHours = median(active)
	if burn.MedianFiveHours > 0 {
		burn.Ratio = float64(burn.LastFiveHours) / float64(burn.MedianFiveHours)
	}
	return burn
}

func hourOf(at time.Time) int64 {
	unix := at.Unix()
	if unix < 0 {
		// Go truncates towards zero and a bucket is a floor; before 1970 the
		// two differ. Nothing produces such a record, and answering wrongly is
		// cheaper to prevent here than to recognise on a board.
		return (unix - 3599) / 3600
	}
	return unix / 3600
}

// median of an even-sized sample is the mean of the two middle values, rounded
// away from zero — these are token counts and a half unit is not a fact.
func median(values []int64) int64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]int64(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle] + 1) / 2
}
