package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

// compareProjection reports a projection that differs from custody as one
// summary, a partial JSON status or caution lines on stderr, and exit 1; an
// agreeing one as ok and no error; an unconfigured one as exit 4.
func TestCompareProjectionReportsAMismatchAndExitsOne(t *testing.T) {
	ctx := projectedDatabase(t)
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())

	seedAttendedRecording(t, root, "19:first-01", "first recording")
	assembleKey(t, ctx, root, "19:first-01")

	var stdout, stderr bytes.Buffer
	if err := compareProjection(ctx, false, false, true, &stdout, &stderr); err != nil {
		t.Fatalf("an agreeing projection = %v; stderr %s", err, stderr.String())
	}
	var agreed struct {
		Status  string `json:"status"`
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &agreed); err != nil {
		t.Fatalf("%v: %s", err, stdout.String())
	}
	if agreed.Status != "ok" || agreed.Summary != "1 documents, 1 current meetings, 0 differ; 1 listed, 0 differ from the custody" {
		t.Fatalf("agreeing JSON = %+v", agreed)
	}

	// Assembled without the projection: custody holds a meeting it lacks.
	seedAttendedRecording(t, root, "19:second-02", "second recording")
	assembleKey(t, context.Background(), root, "19:second-02")

	const summary = "2 documents, 2 current meetings, 1 differ; 1 listed, 1 differ from the custody"
	const failure = "the projection differs on 1 meetings and 1 listed documents"

	stdout.Reset()
	stderr.Reset()
	err := compareProjection(ctx, false, false, true, &stdout, &stderr)
	if code := cli.ExitCode(ctx, err); code != exitCapabilityFailure || err.Error() != failure {
		t.Fatalf("JSON mismatch = %d %v, want %d %q", code, err, exitCapabilityFailure, failure)
	}
	var differed struct {
		Status  string `json:"status"`
		Summary string `json:"summary"`
		Data    struct {
			SchemaVersion     int               `json:"schemaVersion"`
			Mismatches        []json.RawMessage `json:"mismatches"`
			ListingMismatches []json.RawMessage `json:"listingMismatches"`
			Drift             json.RawMessage   `json:"drift"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &differed); err != nil {
		t.Fatalf("%v: %s", err, stdout.String())
	}
	if differed.Status != "partial" || differed.Summary != summary || differed.Data.SchemaVersion != projectionResultVersion ||
		len(differed.Data.Mismatches) != 1 || len(differed.Data.ListingMismatches) != 1 || differed.Data.Drift != nil {
		t.Fatalf("mismatch JSON = %+v", differed)
	}

	stdout.Reset()
	stderr.Reset()
	err = compareProjection(ctx, false, false, false, &stdout, &stderr)
	if code := cli.ExitCode(ctx, err); code != exitCapabilityFailure || err.Error() != failure {
		t.Fatalf("themed mismatch = %d %v", code, err)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), summary) || !strings.Contains(stderr.String(), "listing ") {
		t.Fatalf("themed mismatch: stdout %q, stderr %q", stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	// --reconcile repairs it first, and says what it read.
	if err := compareProjection(ctx, false, true, true, &stdout, &stderr); err != nil {
		t.Fatalf("reconciled = %v; stderr %s", err, stderr.String())
	}
	differed.Data.Drift = nil
	if err := json.Unmarshal(stdout.Bytes(), &differed); err != nil {
		t.Fatalf("%v: %s", err, stdout.String())
	}
	if differed.Status != "ok" || differed.Summary != "2 documents, 2 current meetings, 0 differ; 2 listed, 0 differ from the custody; reconciled 2 read, 0 gone, overrides changed: false" || differed.Data.Drift == nil {
		t.Fatalf("reconciled JSON = %+v", differed)
	}
}

func TestCompareProjectionWithoutADatabaseIsADependencyUnavailable(t *testing.T) {
	t.Setenv(envCorpusDatabaseURL, "")
	ctx := withProjection(context.Background())
	var stdout, stderr bytes.Buffer
	err := compareProjection(ctx, false, false, true, &stdout, &stderr)
	const want = "$" + envCorpusDatabaseURL + " is unset: there is no meeting projection to compare"
	if code := cli.ExitCode(ctx, err); code != exitDependencyUnavailable || err.Error() != want || stdout.Len()+stderr.Len() != 0 {
		t.Fatalf("unset = %d %v, stdout %q stderr %q", code, err, stdout.String(), stderr.String())
	}
}
