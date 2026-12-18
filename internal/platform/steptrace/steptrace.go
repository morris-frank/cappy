// Package steptrace says where an HTTP request's time went, permanently and
// with the standard library alone: each request is a runtime/trace task and
// each named stage of it a region, so `go tool trace` draws them; the stages
// finished before the first byte go out as a Server-Timing header, so a
// browser's or curl's reader sees them; every request is one structured slog
// line carrying every stage's duration and every cache outcome counted under
// it; and a runtime/trace FlightRecorder runs the whole time, its window
// written out when a read takes longer than its budget, so a slow read is
// captured in the act rather than reproduced afterwards.
//
// A stage is named by the code that runs it, wherever it is, through the
// request's context: Step and Count are no-ops for a context no Handler made,
// so a use case instrumented here costs a command-line caller nothing.
//
// Rejected: OpenTelemetry, a dependency tree and a collector to run for what
// runtime/trace, net/http and log/slog already do here, for two binaries whose
// readers are one operator. Rejected: a third-party Server-Timing library, the
// Go ones being archived or forks of archived ones, for a header that is one
// line of formatting.
package steptrace

import (
	"context"
	"maps"
	"runtime/trace"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Trace is one request's stages and counts, as far as they have run.
type Trace struct {
	start time.Time

	mu     sync.Mutex
	steps  []stage
	counts map[string]int
}

// stage is one name's total time, in the order each name first ran: a name run
// twice, or in two goroutines at once, is summed, never listed twice.
type stage struct {
	name string
	dur  time.Duration
}

type traceKey struct{}

// with is ctx carrying t.
func with(ctx context.Context, t *Trace) context.Context {
	return context.WithValue(ctx, traceKey{}, t)
}

func from(ctx context.Context) *Trace {
	t, _ := ctx.Value(traceKey{}).(*Trace)
	return t
}

// Step starts the stage name, a region of the request's trace task, and
// answers the function that ends it, called on the goroutine that started it
// (runtime/trace's rule for a region):
//
//	defer steptrace.Step(ctx, "discover")()
//
// A stage ending after the request was answered is a region still, and only
// missing from what was already sent.
func Step(ctx context.Context, name string) func() {
	region := trace.StartRegion(ctx, name)
	t := from(ctx)
	if t == nil {
		return region.End
	}
	began := time.Now()
	return func() {
		region.End()
		t.add(name, time.Since(began))
	}
}

// Count adds one to name for the request ctx is, as a cache says whether it
// answered from what it held: "repos.hit", "quota.stale", "board.shared".
func Count(ctx context.Context, name string) {
	t := from(ctx)
	if t == nil {
		return
	}
	trace.Log(ctx, "count", name)
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.counts == nil {
		t.counts = map[string]int{}
	}
	t.counts[name]++
}

func (t *Trace) add(name string, dur time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range t.steps {
		if t.steps[i].name == name {
			t.steps[i].dur += dur
			return
		}
	}
	t.steps = append(t.steps, stage{name: name, dur: dur})
}

// snapshot is the stages and counts as they stand.
func (t *Trace) snapshot() ([]stage, map[string]int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.steps), maps.Clone(t.counts)
}

// serverTiming is the Server-Timing header's value for steps, then the time
// since the request began as total. A name is a token there (RFC 9110), so
// anything else in one is written as '_'.
func serverTiming(steps []stage, total time.Duration) string {
	var b strings.Builder
	for _, s := range append(steps, stage{name: "total", dur: total}) {
		if b.Len() > 0 {
			b.WriteString(", ")
		}
		b.WriteString(token(s.name))
		b.WriteString(";dur=")
		b.WriteString(millis(s.dur))
	}
	return b.String()
}

func token(name string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x80 && (r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || strings.ContainsRune("!#$%&'*+-.^_`|~", r)) {
			return r
		}
		return '_'
	}, name)
}

// millis is d in milliseconds to a tenth, Server-Timing's unit.
func millis(d time.Duration) string {
	return strconv.FormatFloat(float64(d)/float64(time.Millisecond), 'f', 1, 64)
}
