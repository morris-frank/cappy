package cloudrun

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type staticTokens string

func (s staticTokens) Token(context.Context) (string, error) { return string(s), nil }

// cloudRun is Cloud Run's Admin API as far as the job uses it: :run answers
// an operation naming the execution, and each GET of the execution answers
// the next reading in turn.
type cloudRun struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string
	auth     []string
	readings []Execution
}

func newCloudRun(t *testing.T, readings ...Execution) *cloudRun {
	t.Helper()
	cr := &cloudRun{readings: readings}
	const name = "projects/example-core/locations/europe-west3/jobs/mario-intake-sweep/executions/mario-intake-sweep-abc12"
	cr.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cr.mu.Lock()
		defer cr.mu.Unlock()
		cr.requests = append(cr.requests, r.Method+" "+r.URL.Path)
		cr.auth = append(cr.auth, r.Header.Get("Authorization"))
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v2/projects/example-core/locations/europe-west3/jobs/mario-intake-sweep:run":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "projects/example-core/locations/europe-west3/operations/op", "metadata": Execution{Name: name, TaskCount: 1}})
		case r.Method == http.MethodGet && r.URL.Path == "/v2/"+name && len(cr.readings) > 0:
			reading := cr.readings[0]
			cr.readings = cr.readings[1:]
			reading.Name = name
			_ = json.NewEncoder(w).Encode(reading)
		default:
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":{"message":"Permission 'run.jobs.run' denied"}}`)
		}
	}))
	t.Cleanup(cr.Close)
	return cr
}

func job(base string) Job {
	return New("example-core", "europe-west3", "mario-intake-sweep", staticTokens("adc-access-token"), WithBaseURL(base), WithInterval(time.Millisecond))
}

func TestTheJobStartsOnceAndFollowsItsExecutionToItsEnd(t *testing.T) {
	cr := newCloudRun(t,
		Execution{TaskCount: 1, RunningCount: 1},
		Execution{TaskCount: 1, SucceededCount: 1, CompletionTime: "2026-10-01T09:00:00Z"},
	)
	var progress bytes.Buffer
	exec, err := job(cr.URL).Run(t.Context(), &progress)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	want := []string{
		"POST /v2/projects/example-core/locations/europe-west3/jobs/mario-intake-sweep:run",
		"GET /v2/projects/example-core/locations/europe-west3/jobs/mario-intake-sweep/executions/mario-intake-sweep-abc12",
		"GET /v2/projects/example-core/locations/europe-west3/jobs/mario-intake-sweep/executions/mario-intake-sweep-abc12",
	}
	if strings.Join(cr.requests, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests:\n%s\nwant:\n%s", strings.Join(cr.requests, "\n"), strings.Join(want, "\n"))
	}
	for _, auth := range cr.auth {
		if auth != "Bearer adc-access-token" {
			t.Errorf("a request carried %q, want the ADC token", auth)
		}
	}
	if exec.Short() != "mario-intake-sweep-abc12" || exec.SucceededCount != 1 || exec.TaskCount != 1 {
		t.Errorf("ended as %+v", exec)
	}
	if !strings.Contains(progress.String(), "mario-intake-sweep-abc12: 1 running, 0 of 1 tasks done") {
		t.Errorf("no progress reading:\n%s", progress.String())
	}
}

func TestAFailedExecutionOrARefusedStartFailsTheRun(t *testing.T) {
	failed := newCloudRun(t, Execution{TaskCount: 1, FailedCount: 1, CompletionTime: "2026-10-01T09:00:00Z"})
	if _, err := job(failed.URL).Run(t.Context(), io.Discard); err == nil || !strings.Contains(err.Error(), "1 failed") {
		t.Errorf("a failed task: err = %v", err)
	}

	refused := newCloudRun(t)
	_, err := job(refused.URL+"/elsewhere").Run(t.Context(), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "run.jobs.run' denied") {
		t.Errorf("a refused start: err = %v", err)
	}
	if len(refused.requests) != 1 {
		t.Errorf("a refused start was sent %d times, want once: a POST is never retried", len(refused.requests))
	}
}
