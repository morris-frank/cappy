package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/console"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
)

// pushQuota posts one reading to the worker's real API, wired as `cappy-worker
// watch` wires it, over a fresh data root.
func pushQuota(t *testing.T, h http.Handler, reading string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"reading": reading})
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost/v1/quota-push", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	return rec
}

func quotaWorker(t *testing.T) http.Handler {
	t.Helper()
	clitest.IsolatedStore(t)
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	roster, err := surfaceapi.NewRoster([]surfaceapi.Member{{Email: "op@example.com", Entitlements: []surfaceapi.Entitlement{surfaceapi.EntitlementOperator}}})
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := surfaceapi.New(console.Default(), workerPorts(&reviewStarter{ctx: t.Context()}, surfaceapi.NewBroker(4), nil, nil),
		surfaceapi.Operator("op@example.com"), roster, nil)
	if err != nil {
		t.Fatal(err)
	}
	return endpoint.Handler()
}

func deskReading(at time.Time, used float64) string {
	return `{"account":"Mara@acme.example","readAt":"` + at.UTC().Format(time.RFC3339) + `","source":"desk",` +
		`"windows":[{"name":"five_hour","kind":"session","utilization":` + jsonNumber(used) + `,"resetsAt":"` + at.Add(3*time.Hour).UTC().Format(time.RFC3339) + `"}]}`
}

func jsonNumber(f float64) string { b, _ := json.Marshal(f); return string(b) }

func cachedQuota(t *testing.T) agentrundomain.Quota {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(usageCache(), "mara@acme.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	var q agentrundomain.Quota
	if err := json.Unmarshal(b, &q); err != nil {
		t.Fatal(err)
	}
	return q
}

// An accepted reading lands in the cache claudeUsage reads, as the desk's
// evidence at the desk's ReadAt; an older one after it is answered and not
// kept.
func TestAPushedReadingIsKeptAsTheDesksInTheUsageCache(t *testing.T) {
	h := quotaWorker(t)
	readAt := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	if rec := pushQuota(t, h, deskReading(readAt, 0.42)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"kept":true`) {
		t.Fatalf("push = %d %s", rec.Code, rec.Body)
	}
	if q := cachedQuota(t); q.Source != "desk" || !q.ReadAt.Equal(readAt) || q.Windows[0].Utilization != 0.42 {
		t.Fatalf("cached %+v, want the desk's reading at %s", q, readAt)
	}
	if rec := pushQuota(t, h, deskReading(readAt.Add(-time.Minute), 0.1)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"kept":false`) {
		t.Fatalf("older push = %d %s", rec.Code, rec.Body)
	}
	if q := cachedQuota(t); q.Windows[0].Utilization != 0.42 {
		t.Fatalf("an older push replaced the newer reading: %+v", q)
	}
}

func TestAReadingTheWorkerCannotTrustIsRefused400(t *testing.T) {
	h := quotaWorker(t)
	for name, reading := range map[string]string{
		"not a reading":   `{"account":"mara@acme.example"}`,
		"from the future": deskReading(time.Now().Add(time.Hour), 0.1),
	} {
		if rec := pushQuota(t, h, reading); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: push = %d %s, want 400", name, rec.Code, rec.Body)
		}
	}
	if _, err := os.Stat(filepath.Join(usageCache(), "mara@acme.example.json")); err == nil {
		t.Error("a refused reading was cached")
	}
}
