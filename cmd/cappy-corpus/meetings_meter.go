package main

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"time"

	intakeapp "github.com/morris-frank/cappy/internal/intake/app"
)

// The phases a refresh moves through. Named here rather than at each call site
// because two things read them now — the progress indicator a person watches,
// and the meter below — and a label that drifted between the two would put one
// run's time under two names.
//
// The fetch phases are deliberately bare nouns: the indicator's own label
// carries the artifact count, and a bucket key that changed with the size of
// the tenant would be a different bucket on every run.
//
// Fetching is two phases and not one, because it is two waves. Splitting them
// is what makes the ordering legible from outside: an operator reading
// `"fetching transcripts" elapsed=41s` followed by
// `"fetching recordings" elapsed=9m12s` can see that every note this run could
// make was makeable 41 seconds in, and that the rest of it went on bytes
// nothing was waiting for. One bucket said only that fetching took ten minutes.
const (
	phaseTenant           = "reading the tenant"
	phaseDrives           = "reading drives"
	phaseFetchTranscripts = "fetching transcripts"
	phaseFetchRecordings  = "fetching recordings"
	phaseAssemble         = "assembling meetings and publishing notes"
)

func phaseOf(wave intakeapp.Wave) string {
	if wave != intakeapp.WaveTranscripts {
		return phaseFetchRecordings
	}
	return phaseFetchTranscripts
}

// sweepMeter answers one question about a teams sweep: where does the time go.
//
// It measures and reports, and decides nothing — no retry, no ordering and no
// concurrency depends on a number in here. Five counters, because a slow sweep
// is spending itself on one of four things — Graph metadata round trips,
// waiting out a rate limit, pulling transcripts, pulling recordings — and
// because none of the four answers the question the ordering was changed to
// improve, which is when the useful half was finished.
//
// A bucket is keyed by phase and source together, and neither alone would do.
// The collection phases are one source each, so a per-source total cannot say
// whether listing or fetching was slow; the recording wave draws on both, so a
// per-phase total cannot say which tenant service its bytes came from.
//
// One thing the parallel fetch costs, stated rather than discovered: a 429
// taken during a wave is charged to the phase and to no source. Several fetches
// from two services are in flight, and naming one of them would be a guess.
//
// The records are INFO, which the workstation logger drops and the hosted one
// keeps. That is the right way round: this sweep runs as a scheduled job, and
// the run whose time is worth accounting for is the one nobody is watching.
type sweepMeter struct {
	mu  sync.Mutex
	now func() time.Time
	// at is the bucket work with no source of its own lands in. Every sweep
	// here reads concurrently, but only ever within one phase, so the current
	// bucket is stable for as long as one runs.
	//
	// Bytes do not use it. A fetch wave draws on whichever sources hold
	// artifacts of its cost class, several at once, so the current-bucket
	// arrangement that worked for a sequential loop would race — and the source
	// it landed on would be whichever goroutine wrote last. count takes the
	// source instead.
	at      meterKey
	since   time.Time
	order   []meterKey
	buckets map[meterKey]*meterCounts
	// elapsed is keyed by phase alone and never by source, because wall time is
	// not divisible by source: two sources fetched at once spend the same
	// seconds, and splitting them would report each of those seconds twice.
	elapsed map[string]time.Duration
}

type meterKey struct {
	phase  string
	source string
}

type meterCounts struct {
	graphCalls      int
	throttled       time.Duration
	transcriptBytes int64
	recordingBytes  int64
}

func newSweepMeter() *sweepMeter {
	return &sweepMeter{
		now:     time.Now,
		buckets: make(map[meterKey]*meterCounts),
		elapsed: make(map[string]time.Duration),
	}
}

// phase moves the meter to the bucket the run is now in, and closes the time on
// the one it was in. An empty source is a phase whose work cannot be charged to
// one tenant service.
//
// Phases are entered from the dispatching goroutine only — the concurrency in a
// sweep is inside a phase and never across two — so the clock this keeps needs
// nothing beyond the mutex it already holds.
func (m *sweepMeter) phase(label, source string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.close()
	m.at = meterKey{phase: label, source: source}
	m.since = m.now()
	m.bucket()
}

// close charges the time since the current phase began to that phase. Callers
// hold mu.
func (m *sweepMeter) close() {
	if m.at.phase == "" {
		return
	}
	m.elapsed[m.at.phase] += m.now().Sub(m.since)
	m.at = meterKey{}
}

// graphCall records one Graph metadata request. Passed to the Graph client as a
// bare callback, so nothing under internal/ has to know a meter exists.
func (m *sweepMeter) graphCall() {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.bucket().graphCalls++
}

// throttled records time a 429 held the sweep for.
func (m *sweepMeter) throttled(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.bucket().throttled += d
}

// count wraps an artifact's bytes so they are measured as they stream past.
// This is the only place the size passes through: the store hashes the bytes on
// their way to disk and its result carries the digest, not a length.
//
// The source travels with the artifact rather than being read off the current
// bucket, because several fetches are in flight and they are not all from one
// service. It is the one fact about a fetch that stays attributable when the
// loop stopped being a loop.
func (m *sweepMeter) count(source, kind string, body io.ReadCloser) io.ReadCloser {
	return &meteredBody{ReadCloser: body, meter: m, source: source, kind: kind}
}

func (m *sweepMeter) read(source, kind string, n int64) {
	m.mu.Lock()
	defer m.mu.Unlock()

	bucket := m.bucketAt(meterKey{phase: m.at.phase, source: source})
	if waveOf(kind) != intakeapp.WaveTranscripts {
		bucket.recordingBytes += n
		return
	}
	bucket.transcriptBytes += n
}

// bucket returns the current bucket, remembering the order buckets were first
// reached in so the report reads in the order the run happened.
//
// Callers hold mu.
func (m *sweepMeter) bucket() *meterCounts { return m.bucketAt(m.at) }

func (m *sweepMeter) bucketAt(key meterKey) *meterCounts {
	counts, ok := m.buckets[key]
	if !ok {
		counts = &meterCounts{}
		m.buckets[key] = counts
		m.order = append(m.order, key)
	}
	return counts
}

// report writes what the run spent, at INFO: one record per phase, one per
// source, and one for the run.
//
// Three groupings rather than one because they answer different questions. The
// phase records are where the time went; the source records are which tenant
// service it went to, which the fetch phase splits across two; the run total is
// what an operator comparing two nights' sweeps reads first.
func (m *sweepMeter) report(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// The phase the run stopped in is charged here, so a sweep that failed
	// halfway still accounts for the time it was in when it did.
	m.close()

	var (
		run        meterCounts
		total      time.Duration
		bySource   = make(map[string]*meterCounts)
		sourceSeen []string
	)
	for _, spent := range m.elapsed {
		total += spent
	}

	for _, key := range m.order {
		counts := m.buckets[key]
		run.add(counts)

		source, ok := bySource[key.source]
		if !ok {
			source = &meterCounts{}
			bySource[key.source] = source
			sourceSeen = append(sourceSeen, key.source)
		}
		source.add(counts)

		// phaseElapsed is the phase's and not this row's. A phase that read two
		// sources at once has a row each and one span of wall time, so the
		// number repeats across its rows rather than being divided between
		// them — dividing it would invent a split that did not happen.
		slog.InfoContext(ctx, "teams sweep phase",
			append([]any{
				"phase", key.phase,
				"source", key.source,
				"phaseElapsed", m.elapsed[key.phase].Round(time.Millisecond).String(),
			}, counts.attrs()...)...)
	}

	for _, name := range sourceSeen {
		if name == "" {
			// A phase that reads no tenant service. It is worth a phase record
			// — assembly and the index rebuild are real time — but "the source
			// that is not a source" is not worth a roll-up.
			continue
		}
		slog.InfoContext(ctx, "teams sweep source",
			append([]any{"source", name}, bySource[name].attrs()...)...)
	}

	slog.InfoContext(ctx, "teams sweep",
		append([]any{"elapsed", total.Round(time.Millisecond).String()}, run.attrs()...)...)
}

func (c *meterCounts) add(other *meterCounts) {
	c.graphCalls += other.graphCalls
	c.throttled += other.throttled
	c.transcriptBytes += other.transcriptBytes
	c.recordingBytes += other.recordingBytes
}

func (c *meterCounts) attrs() []any {
	return []any{
		"graphCalls", c.graphCalls,
		"throttleWait", c.throttled.String(),
		"transcriptBytes", c.transcriptBytes,
		"recordingBytes", c.recordingBytes,
	}
}

// meteredBody counts an artifact's bytes on their way to the store. It counts
// what was read rather than what was stored, which is the number this is about:
// a body cappy pulled and then discarded as unchanged cost the same minutes as
// one it kept.
type meteredBody struct {
	io.ReadCloser
	meter  *sweepMeter
	source string
	kind   string
}

func (b *meteredBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.meter.read(b.source, b.kind, int64(n))
	}
	return n, err
}
