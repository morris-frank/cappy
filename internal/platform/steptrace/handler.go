package steptrace

import (
	"bytes"
	"context"
	"errors"
	"io"
	"iter"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime/trace"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
)

// DefaultBudget is how long a read may take before its flight recorder window
// is kept: where the board and the corpus page stood before #1470–#1473, so a
// read back at that cost is caught and one at today's is not.
const DefaultBudget = time.Second

// Cooldown is how long after one snapshot no other is written. A window is
// seconds to a few megabytes, and a read that is slow every time would
// otherwise write one per request into a data root nobody prunes; one in ten
// minutes is enough to see what a slow read was doing.
const Cooldown = 10 * time.Minute

// window bounds the flight recorder: the last few seconds, a few megabytes.
var window = trace.FlightRecorderConfig{MinAge: 5 * time.Second, MaxBytes: 16 << 20}

// Options configures a Server. Every field may be zero.
type Options struct {
	// Surface names the listener on every log line: "worker api", "corpus".
	Surface string
	Logger  *slog.Logger
	// Budget is how long r may take before a snapshot is kept, zero for
	// never. Nil budgets a GET or HEAD at DefaultBudget and nothing else: a
	// write's time is its vendor's. A response that flushed is never over
	// budget, whatever this says: a stream lasts as long as its reader.
	Budget func(r *http.Request) time.Duration
	// Keep writes a snapshot under name, a file name the Server chose, into
	// the data root. Nil runs no flight recorder.
	Keep func(ctx context.Context, name string, snapshot io.Reader) error
}

// Server instruments the requests its Handler serves.
type Server struct {
	opts     Options
	recorder *trace.FlightRecorder // nil when none runs
	now      func() time.Time

	mu   sync.Mutex
	last time.Time // the last snapshot's start
	busy bool
	wg   sync.WaitGroup
}

// New is a Server, its flight recorder started where opts keeps snapshots.
// Only one flight recorder may run in a process: one that will not start is
// logged and the Server goes on without it.
func New(opts Options) *Server {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Budget == nil {
		opts.Budget = readBudget
	}
	s := &Server{opts: opts, now: time.Now}
	if opts.Keep != nil {
		recorder := trace.NewFlightRecorder(window)
		if err := recorder.Start(); err != nil {
			opts.Logger.Warn("steptrace: no flight recorder; a slow read will not be captured", "surface", opts.Surface, "err", err)
		} else {
			s.recorder = recorder
		}
	}
	return s
}

func readBudget(r *http.Request) time.Duration {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return DefaultBudget
	}
	return 0
}

// Close waits for a snapshot being written and stops the flight recorder.
func (s *Server) Close() {
	s.wg.Wait()
	if s.recorder != nil {
		s.recorder.Stop()
	}
}

// Handler serves next as one trace task per request.
func (s *Server) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		route := r.Method + " " + r.URL.Path
		written := serve(next, w, r, route, &Trace{start: s.now()})
		elapsed := time.Since(written.trace.start)

		attrs := s.requestAttrs(route, written, elapsed)
		budget := s.opts.Budget(r)
		over := budget > 0 && !written.flushed && elapsed > budget
		if over {
			attrs = append(attrs, "over_budget_ms", ms(budget))
		}
		s.opts.Logger.InfoContext(r.Context(), "request", attrs...)
		if over {
			s.snapshot(context.WithoutCancel(r.Context()), route)
		}
	})
}

// serve runs next as route's trace task, carrying t, through a writer that
// times its response.
func serve(next http.Handler, w http.ResponseWriter, r *http.Request, route string, t *Trace) *timedWriter {
	ctx, task := trace.NewTask(with(r.Context(), t), route)
	written := &timedWriter{ResponseWriter: w, trace: t, status: http.StatusOK}
	next.ServeHTTP(written, r.WithContext(ctx))
	task.End()
	return written
}

// requestAttrs is a served request's log line: its route, status and time,
// when its first byte went, and every stage and count it ran.
func (s *Server) requestAttrs(route string, written *timedWriter, elapsed time.Duration) []any {
	attrs := []any{"surface", s.opts.Surface, "route", route, "status", written.status, "ms", ms(elapsed)}
	if written.wrote {
		attrs = append(attrs, "first_byte_ms", ms(written.firstByte))
	}
	steps, counts := written.trace.snapshot()
	attrs = appendGroup(attrs, "steps", func(yield func(string, float64) bool) {
		for _, step := range steps {
			if !yield(step.name, ms(step.dur)) {
				return
			}
		}
	})
	return appendGroup(attrs, "counts", maps.All(counts))
}

// appendGroup appends each pair as the group name, and nothing where there is
// no pair.
func appendGroup[V any](attrs []any, name string, pairs iter.Seq2[string, V]) []any {
	var group []any
	for key, value := range pairs {
		group = append(group, key, value)
	}
	if len(group) == 0 {
		return attrs
	}
	return append(attrs, slog.Group(name, group...))
}

// snapshot writes the flight recorder's window behind the response, where
// none is being written and none was within Cooldown.
func (s *Server) snapshot(ctx context.Context, route string) {
	if s.recorder == nil {
		return
	}
	at := s.now()
	if !s.claim(at) {
		return
	}
	go func() {
		defer s.release()
		s.keep(ctx, at, route)
	}()
}

// claim takes the one snapshot slot for a snapshot started at, unless one is
// being written or the last started within Cooldown; release gives it back.
func (s *Server) claim(at time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy || !s.last.IsZero() && at.Sub(s.last) < Cooldown {
		return false
	}
	s.busy, s.last = true, at
	s.wg.Add(1)
	return true
}

func (s *Server) release() {
	s.mu.Lock()
	s.busy = false
	s.mu.Unlock()
	s.wg.Done()
}

// keep hands the flight recorder's window to Keep, named for at and route,
// and logs what came of it.
func (s *Server) keep(ctx context.Context, at time.Time, route string) {
	logger := s.opts.Logger.With("surface", s.opts.Surface, "route", route)
	var window bytes.Buffer
	if _, err := s.recorder.WriteTo(&window); err != nil {
		logger.WarnContext(ctx, "steptrace: the flight recorder's window could not be read", "err", err)
		return
	}
	name := SnapshotName(at, route)
	if err := s.opts.Keep(ctx, name, &window); err != nil {
		logger.WarnContext(ctx, "steptrace: a slow read's trace was not kept", "err", err)
		return
	}
	logger.InfoContext(ctx, "steptrace: a slow read's trace was kept; read it with go tool trace", "snapshot", name)
}

// SnapshotName is a snapshot's file name: when, then the route, in characters
// any filesystem and object key takes.
func SnapshotName(at time.Time, route string) string {
	safe := strings.Map(func(r rune) rune {
		if r < 0x80 && (r == '-' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') {
			return r
		}
		return '_'
	}, strings.Trim(route, "/ "))
	return at.UTC().Format("20060102T150405.000Z") + "-" + safe + ".trace"
}

func ms(d time.Duration) float64 {
	return float64(d.Microseconds()) / 1000
}

// timedWriter sets Server-Timing from the stages finished when the first byte
// goes out, and keeps the status, when it went, and whether the handler
// flushed. It forwards Flush itself, for a handler that asserts http.Flusher,
// and everything else through Unwrap.
type timedWriter struct {
	http.ResponseWriter
	trace     *Trace
	status    int
	wrote     bool
	flushed   bool
	firstByte time.Duration
}

func (w *timedWriter) begin() {
	if w.wrote {
		return
	}
	w.wrote = true
	w.firstByte = time.Since(w.trace.start)
	steps, _ := w.trace.snapshot()
	w.Header().Set("Server-Timing", serverTiming(steps, w.firstByte))
}

func (w *timedWriter) WriteHeader(status int) {
	if !w.wrote {
		w.status = status
	}
	// An informational status is not the response: its header goes later.
	if status >= 200 {
		w.begin()
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *timedWriter) Write(b []byte) (int, error) {
	w.begin()
	return w.ResponseWriter.Write(b)
}

func (w *timedWriter) Flush() {
	w.begin()
	w.flushed = true
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// ReadFrom keeps the connection's own ReadFrom, sendfile where it has one, for
// a file served whole.
func (w *timedWriter) ReadFrom(r io.Reader) (int64, error) {
	w.begin()
	if from, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return from.ReadFrom(r)
	}
	return io.Copy(struct{ io.Writer }{w.ResponseWriter}, r)
}

// Unwrap lets http.ResponseController reach the connection underneath.
func (w *timedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// KeepFor is how long InDir keeps a snapshot: each write removes the older
// ones, so a slow read every Cooldown stays a few hundred files, not the
// 3,359 (8.9 GB) the worker held by 2026-12-19.
const KeepFor = 7 * 24 * time.Hour

// InDir is a Keep writing each snapshot as a new file under dir, made owner-only
// where it is not there: a trace names this machine's paths and goroutines.
func InDir(dir string) func(context.Context, string, io.Reader) error {
	return func(_ context.Context, name string, snapshot io.Reader) error {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		data, err := io.ReadAll(snapshot)
		if err != nil {
			return err
		}
		if err := atomicfile.WriteNew(filepath.Join(dir, name), data, 0o600); err != nil {
			return err
		}
		return prune(dir, time.Now().Add(-KeepFor))
	}
}

// prune removes every snapshot under dir last written before cutoff.
func prune(dir string, cutoff time.Time) error {
	old, err := filepath.Glob(filepath.Join(dir, "*.trace"))
	if err != nil {
		return err
	}
	var errs []error
	for _, path := range old {
		if info, err := os.Stat(path); err == nil && info.ModTime().Before(cutoff) {
			errs = append(errs, os.Remove(path))
		}
	}
	return errors.Join(errs...)
}
