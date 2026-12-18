package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/runtime"
)

// Every source a sweep reaches is one ingest_run record Cloud Logging can
// select on, whatever it came to, and the sweep ends on one heartbeat. An idle
// Zotero — its 304 on the second pass — is ok, reading nothing.
func TestASweepLogsOneIngestRunPerSourceAndAHeartbeat(t *testing.T) {
	newZoteroLibrary(t)
	t.Setenv(runtime.EnvProfile, "job")
	t.Setenv(envCloudRunJob, "mario-intake-sweep")
	zoteroRow := source{verb: "zotero", run: sweepZotero}
	if err := sweep(t.Context(), newRootCmd(), []source{zoteroRow}, io.Discard, io.Discard); err != nil {
		t.Fatalf("first pass: %v", err)
	}

	var logged bytes.Buffer
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	slog.SetDefault(runtime.NewLogger(&logged, runtime.Job))

	lost := source{verb: "teams", run: func(context.Context, *cobra.Command, io.Writer, io.Writer) (*ingestCounts, error) {
		return nil, errors.New("graph refused")
	}}
	skipped := source{verb: "hubspot", run: func(context.Context, *cobra.Command, io.Writer, io.Writer) (*ingestCounts, error) {
		return nil, errNotConsulted
	}}
	if err := sweep(t.Context(), newRootCmd(), []source{lost, skipped, zoteroRow}, io.Discard, io.Discard); err != nil {
		t.Fatalf("a lost teams row under a job: err = %v, want a warning only", err)
	}

	runs := map[string]map[string]any{}
	var heartbeat map[string]any
	lines := bufio.NewScanner(&logged)
	for lines.Scan() {
		var record map[string]any
		if err := json.Unmarshal(lines.Bytes(), &record); err != nil {
			t.Fatalf("not one JSON record: %v (%q)", err, lines.Text())
		}
		switch record["msg"] {
		case "ingest_run":
			runs[record["source"].(string)] = record
		case "ingest_heartbeat":
			heartbeat = record
		}
	}

	for verb, want := range map[string]struct{ outcome, severity, err string }{
		"teams":   {ingestFailed, "ERROR", "graph refused"},
		"hubspot": {ingestNotConsulted, "INFO", errNotConsulted.Error()},
		"zotero":  {ingestOK, "INFO", ""},
	} {
		record := runs[verb]
		if record == nil {
			t.Errorf("%s: no ingest_run record in %s", verb, logged.String())
			continue
		}
		if record["outcome"] != want.outcome || record["severity"] != want.severity || record["error"] != want.err {
			t.Errorf("%s: outcome %v, severity %v, error %v; want %q, %q, %q",
				verb, record["outcome"], record["severity"], record["error"], want.outcome, want.severity, want.err)
		}
		for _, field := range []string{"trigger", "host", "duration_ms"} {
			if _, ok := record[field]; !ok {
				t.Errorf("%s: no %s field: %v", verb, field, record)
			}
		}
		if record["trigger"] != "cloud_run_job" {
			t.Errorf("%s: trigger = %v, want cloud_run_job", verb, record["trigger"])
		}
	}
	if zotero := runs["zotero"]; zotero != nil && (zotero["read"] != 0.0 || zotero["captured"] != 0.0) {
		t.Errorf("an idle zotero read %v and captured %v, want 0 and 0", zotero["read"], zotero["captured"])
	}
	if _, ok := runs["teams"]["read"]; ok {
		t.Errorf("a row reporting no counts logged some: %v", runs["teams"])
	}

	if heartbeat == nil {
		t.Fatalf("no ingest_heartbeat in %s", logged.String())
	}
	if heartbeat["sources"] != 3.0 || heartbeat["consulted"] != 2.0 || heartbeat["failed"] != 1.0 {
		t.Errorf("heartbeat = %v, want 3 sources, 2 consulted, 1 failed", heartbeat)
	}
}

// A row's counts reach its ingest_run record as it reported them, and the
// sweep's verdict is the partial-success rule read across its sources: every
// consulted row failing is the first one's own error, a partial loss fails a
// job alone, and a row not consulted is in neither count.
func TestASweepReportsEachSourcesCountsAndItsVerdict(t *testing.T) {
	clitest.IsolatedStore(t)
	refused, unreachable := errors.New("slack refused"), errors.New("zotero unreachable")
	row := func(verb string, counts *ingestCounts, err error) source {
		return source{verb: verb, run: func(context.Context, *cobra.Command, io.Writer, io.Writer) (*ingestCounts, error) { return counts, err }}
	}
	held := row("literature", &ingestCounts{read: 3, captured: 2, watermark: "41"}, nil)
	lost := row("slack", nil, refused)
	down := row("zotero", nil, unreachable)
	idle := row("feeds", nil, errNotConsulted)

	for _, tc := range []struct {
		name, profile string
		sources       []source
		want          error
		wantText      string
	}{
		{"a clean sweep", "job", []source{held, idle}, nil, ""},
		{"a partial loss on a workstation", "workstation", []source{lost, held}, nil, ""},
		{"a partial loss under a job", "job", []source{lost, idle, held}, nil, ""},
		{"every consulted row failing", "workstation", []source{lost, idle, down}, refused, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(runtime.EnvProfile, tc.profile)
			err := sweep(t.Context(), newRootCmd(), tc.sources, io.Discard, io.Discard)
			switch {
			case tc.wantText != "":
				if err == nil || err.Error() != tc.wantText {
					t.Errorf("err = %v, want %q", err, tc.wantText)
				}
			case !errors.Is(err, tc.want) || (err != nil && err.Error() != tc.want.Error()):
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}

	var logged bytes.Buffer
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	slog.SetDefault(runtime.NewLogger(&logged, runtime.Job))
	t.Setenv(runtime.EnvProfile, "job")
	_ = sweep(t.Context(), newRootCmd(), []source{held, lost}, io.Discard, io.Discard)
	runs := map[string]map[string]any{}
	lines := bufio.NewScanner(&logged)
	for lines.Scan() {
		var record map[string]any
		if json.Unmarshal(lines.Bytes(), &record) == nil && record["msg"] == "ingest_run" {
			runs[record["source"].(string)] = record
		}
	}
	if got := runs["literature"]; got["read"] != 3.0 || got["captured"] != 2.0 || got["watermark"] != "41" {
		t.Errorf("literature's record = %v, want read 3, captured 2, watermark 41", got)
	}
	if got := runs["slack"]; got["error"] != refused.Error() || got["outcome"] != ingestFailed {
		t.Errorf("slack's record = %v, want failed with %q", got, refused)
	}
	if _, ok := runs["slack"]["watermark"]; ok {
		t.Errorf("a row reporting no counts logged a watermark: %v", runs["slack"])
	}
}

// Only the sweep's own context stops it: cancelled mid-row it returns that
// row's error and runs no later row, and a row's own request timing out is
// that row failing, the sweep going on to the next.
func TestOnlyTheSweepsOwnContextStopsIt(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv(runtime.EnvProfile, "job")
	var ran []string
	row := func(verb string, run func(context.Context) error) source {
		return source{verb: verb, run: func(ctx context.Context, _ *cobra.Command, _, _ io.Writer) (*ingestCounts, error) {
			ran = append(ran, verb)
			return nil, run(ctx)
		}}
	}
	ok := func(context.Context) error { return nil }
	timedOut := func(context.Context) error { return fmt.Errorf("request: %w", context.DeadlineExceeded) }

	ctx, cancel := context.WithCancel(t.Context())
	stopping := row("slack", func(context.Context) error { cancel(); return fmt.Errorf("read: %w", context.Canceled) })
	err := sweep(ctx, newRootCmd(), []source{stopping, row("zotero", ok)}, io.Discard, io.Discard)
	if !errors.Is(err, context.Canceled) || len(ran) != 1 {
		t.Errorf("cancelled mid-row: err = %v, ran %v; want the row's cancellation and slack alone", err, ran)
	}

	ran = nil
	err = sweep(ctx, newRootCmd(), []source{row("slack", ok)}, io.Discard, io.Discard)
	if !errors.Is(err, context.Canceled) || len(ran) != 0 {
		t.Errorf("cancelled before a row: err = %v, ran %v; want the cancellation and no row", err, ran)
	}

	ran = nil
	err = sweep(t.Context(), newRootCmd(), []source{row("slack", timedOut), row("zotero", ok)}, io.Discard, io.Discard)
	if err != nil || len(ran) != 2 {
		t.Errorf("a row timing out: err = %v, ran %v; want a warning only and both run", err, ran)
	}
}
