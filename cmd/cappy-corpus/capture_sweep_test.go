package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/automation/adapter/cloudrun"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs"
)

// The run's end is its outcome line: the job is started and followed by
// cloudrun, tested there, and this only says it.
func TestTheSweepRunEndsOnTheExecutionsOutcome(t *testing.T) {
	const name = "projects/example-core/locations/europe-west3/jobs/mario-intake-sweep/executions/mario-intake-sweep-abc12"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(map[string]any{"metadata": cloudrun.Execution{Name: name, TaskCount: 1}})
			return
		}
		_ = json.NewEncoder(w).Encode(cloudrun.Execution{Name: name, TaskCount: 1, SucceededCount: 1, CompletionTime: "2026-10-01T09:00:00Z"})
	}))
	t.Cleanup(server.Close)
	job := cloudrun.New("example-core", sweepRegion, sweepJobName, gcs.StaticTokens("adc-access-token"),
		cloudrun.WithBaseURL(server.URL), cloudrun.WithHTTPClient(httpx.New()), cloudrun.WithInterval(time.Millisecond))
	var stderr bytes.Buffer
	if err := sweepRun(t.Context(), job, &stderr); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.HasSuffix(stderr.String(), "cappy-corpus: mario-intake-sweep-abc12 succeeded, 1 of 1 tasks\n") {
		t.Errorf("the run does not end on its outcome:\n%s", stderr.String())
	}
}

// capture sweep with no [job] project is a missing dependency, exit 4, naming
// the key; on the job itself it is an invalid invocation.
func TestCaptureSweepRefusesWhereThereIsNoJobToStart(t *testing.T) {
	t.Setenv(envCloudRunJob, "")
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	run := func() error {
		cmd := newSweepCmd()
		cmd.SetContext(t.Context())
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		return cmd.RunE(cmd, nil)
	}
	err := run()
	if code := cli.ExitCode(t.Context(), err); code != cli.ExitDependencyUnavailable || err.Error() != "config.toml has no [job] project" {
		t.Errorf("unnamed: exit %d, %v; want 4 naming the key", code, err)
	}
	t.Setenv(envCloudRunJob, sweepJobName)
	err = run()
	if code := cli.ExitCode(t.Context(), err); code != cli.ExitInvalidInvocation {
		t.Errorf("on the job: exit %d, %v; want 2", code, err)
	}
}
