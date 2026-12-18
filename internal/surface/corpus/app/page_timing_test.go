package app

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/steptrace"
)

// The index names the stages it ran before its first byte in Server-Timing:
// the list and the front; render writes the bytes, so it is the log line's.
func TestTheIndexNamesItsStagesInServerTiming(t *testing.T) {
	handler := steptrace.New(steptrace.Options{Logger: slog.New(slog.DiscardHandler)}).Handler(dashboardPage(nil).Handler())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(WithReader(t.Context(), "ada@acme.example"), http.MethodGet, "/", nil))

	timing := rec.Header().Get("Server-Timing")
	for _, stage := range []string{"list;dur=", "front;dur=", "total;dur="} {
		if !strings.Contains(timing, stage) {
			t.Errorf("Server-Timing %q names no %s", timing, stage)
		}
	}
}
