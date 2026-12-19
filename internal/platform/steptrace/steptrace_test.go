package steptrace_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/steptrace"
)

// A request carries Server-Timing with every stage finished before its first
// byte, and its log line its status, when its first byte went, and every stage
// and count, the one after it included.
func TestARequestCarriesServerTimingWithItsStages(t *testing.T) {
	var logged bytes.Buffer
	server := steptrace.New(steptrace.Options{Surface: "test", Logger: slog.New(slog.NewJSONHandler(&logged, nil))})
	defer server.Close()
	handler := server.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		end := steptrace.Step(ctx, "discover")
		time.Sleep(2 * time.Millisecond)
		end()
		steptrace.Step(ctx, "read repos")()
		steptrace.Count(ctx, "repos.hit")
		steptrace.Count(ctx, "repos.hit")
		_, _ = io.WriteString(w, "board")
		steptrace.Step(ctx, "render")()
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/board", nil))

	timing := rec.Header().Get("Server-Timing")
	for _, want := range []string{"discover;dur=", "read_repos;dur=", "total;dur="} {
		if !strings.Contains(timing, want) {
			t.Errorf("Server-Timing %q has no %q", timing, want)
		}
	}
	if strings.Contains(timing, "render") {
		t.Errorf("Server-Timing %q names a stage that ended after the first byte", timing)
	}
	var line struct {
		Msg         string
		Route       string
		Status      int
		FirstByteMs *float64 `json:"first_byte_ms"`
		Steps       map[string]float64
		Counts      map[string]int
	}
	if err := json.Unmarshal(logged.Bytes(), &line); err != nil {
		t.Fatalf("one log line was not written: %q: %v", logged.String(), err)
	}
	if line.Route != "GET /v1/board" || line.Steps["discover"] < 2 || len(line.Steps) != 3 || line.Counts["repos.hit"] != 2 ||
		line.Status != http.StatusOK || line.FirstByteMs == nil || *line.FirstByteMs < line.Steps["discover"] {
		t.Errorf("log line = %+v", line)
	}
}

// Outside a request a stage is a region and nothing else.
func TestAStageOutsideARequestCostsNothing(t *testing.T) {
	steptrace.Step(context.Background(), "discover")()
	steptrace.Count(context.Background(), "repos.hit")
}

// A read over its budget writes the flight recorder's window, once within the
// cooldown; a stream that flushed and a write are never over.
func TestAReadOverBudgetWritesAFlightRecorderSnapshot(t *testing.T) {
	var kept snapshots
	server := steptrace.New(steptrace.Options{
		Logger: slog.New(slog.DiscardHandler),
		Budget: func(r *http.Request) time.Duration {
			if r.Method == http.MethodGet {
				return 5 * time.Millisecond
			}
			return 0
		},
		Keep: kept.keep,
	})
	slow := server.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stream" {
			w.(http.Flusher).Flush()
		}
		defer steptrace.Step(r.Context(), "slow")()
		time.Sleep(20 * time.Millisecond)
	}))
	slow.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/write", nil))
	slow.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/stream", nil))
	slow.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/board", nil))
	slow.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/board", nil))
	server.Close()

	if len(kept.by) != 1 {
		t.Fatalf("kept %d snapshots, want the first slow read's alone: %v", len(kept.by), kept.names())
	}
	for name, data := range kept.by {
		if !strings.HasSuffix(name, "-GET__v1_board.trace") {
			t.Errorf("snapshot name = %q", name)
		}
		if !bytes.HasPrefix(data, []byte("go 1.")) {
			t.Errorf("snapshot is not an execution trace: %q", data[:min(len(data), 16)])
		}
	}
}

type snapshots struct {
	mu sync.Mutex
	by map[string][]byte
}

func (s *snapshots) keep(_ context.Context, name string, snapshot io.Reader) error {
	data, err := io.ReadAll(snapshot)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.by == nil {
		s.by = map[string][]byte{}
	}
	s.by[name] = data
	return err
}

func (s *snapshots) names() []string {
	var names []string
	for name := range s.by {
		names = append(names, name)
	}
	return names
}

// Writing a snapshot removes those older than KeepFor and nothing else.
func TestInDirPrunesSnapshotsOlderThanKeepFor(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, age time.Duration) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stale := write("old.trace", steptrace.KeepFor+time.Hour)
	fresh := write("recent.trace", steptrace.KeepFor-time.Hour)
	other := write("notes.txt", steptrace.KeepFor+time.Hour)

	if err := steptrace.InDir(dir)(context.Background(), "new.trace", strings.NewReader("y")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("%s is still there", stale)
	}
	for _, kept := range []string{fresh, other, filepath.Join(dir, "new.trace")} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s was removed: %v", kept, err)
		}
	}
}
