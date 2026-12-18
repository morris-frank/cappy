package main

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// A sweep leaves each source's outcome where serve reads it, a failed and an
// unconsulted source included, and the next sweep replaces it whole.
func TestASweepLeavesTheRecordCorpusStatusReads(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv(runtime.EnvProfile, "job")
	row := func(verb string, err error) source {
		return source{verb: verb, run: func(context.Context, *cobra.Command, io.Writer, io.Writer) (*ingestCounts, error) { return nil, err }}
	}
	data, err := dataStore()
	if err != nil {
		t.Fatal(err)
	}
	status := sweepStatus{data: data}
	if _, found, err := status.LastSweep(t.Context()); found || err != nil {
		t.Fatalf("before any sweep: found %v, err %v; want neither", found, err)
	}

	sources := []source{row("teams", nil), row("slack", errors.New("slack refused")), row("zotero", errNotConsulted)}
	_ = sweep(t.Context(), newRootCmd(), sources, io.Discard, io.Discard)
	record, found, err := status.LastSweep(t.Context())
	if err != nil || !found || record.FinishedAt.IsZero() {
		t.Fatalf("record %v, found %v, err %v", record, found, err)
	}
	want := []corpusapp.SweptSource{{Source: "teams", Outcome: ingestOK}, {Source: "slack", Outcome: ingestFailed}, {Source: "zotero", Outcome: ingestNotConsulted}}
	if len(record.Sources) != len(want) || record.Sources[0] != want[0] || record.Sources[1] != want[1] || record.Sources[2] != want[2] {
		t.Errorf("sources = %v, want %v", record.Sources, want)
	}

	if err := sweep(t.Context(), newRootCmd(), []source{row("teams", nil)}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	if record, _, _ := status.LastSweep(t.Context()); len(record.Sources) != 1 {
		t.Errorf("the second sweep's record = %v, want its one source", record.Sources)
	}
}
