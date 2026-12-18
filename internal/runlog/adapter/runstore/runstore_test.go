package runstore_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

func newRun(t *testing.T, id domain.RunID) domain.Run {
	t.Helper()
	started := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)
	run, err := domain.NewRun(domain.RunSpec{
		ID:         id,
		Tool:       "mario transcribe",
		Invocation: domain.Invocation{Summary: "mario transcribe ./meeting.m4a"},
		StartedAt:  started,
		FinishedAt: started.Add(90 * time.Second),
		Status:     domain.RunStatusCompleted,
		Inputs: []domain.ArtifactRef{{
			ID:  "019fda81-83d0-7e0f-acb9-8021dcd0e0c1",
			Ref: artifact.Ref{Kind: "audio", Location: "./meeting.m4a", ContentHash: "sha256:source", MediaType: "audio/mp4"},
		}},
	})
	if err != nil {
		t.Fatalf("NewRun: %v", err)
	}
	return run
}

func TestWriter_WriteRun(t *testing.T) {
	root := t.TempDir()

	run := newRun(t, "019fda81-83cf-72d1-bd4a-f55b6715f8ae")
	if err := runstore.New(localfs.New(root)).WriteRun(context.Background(), run); err != nil {
		t.Fatalf("WriteRun() error = %v, want nil", err)
	}

	// The record is named after the run, not after anything the run touched —
	// which is the whole point of keying a record
	// by run id rather than by output path.
	path := filepath.Join(root, "runs", string(run.ID)+".run.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}

	var env map[string]any
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("unmarshal record: %v", err)
	}
	if env["id"] != string(run.ID) {
		t.Errorf("record id = %v, want %v", env["id"], run.ID)
	}
	if _, ok := env["inputs"]; !ok {
		t.Error("record has no inputs key, want the derivation edge persisted")
	}
}

// The tombstone regression, at the layer that caused it. Two runs
// about the same file — the failure and the retry that succeeded — must both
// record. Under the sidecar adapter this was impossible: both were named after
// the output path, so the second write hit ErrExists and the successful run,
// having already produced its artifacts, could never be recorded at all.
func TestWriter_FailedRunAndItsRetryBothRecord(t *testing.T) {
	root := t.TempDir()
	writer := runstore.New(localfs.New(root))
	ctx := context.Background()

	started := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)
	failed, err := domain.NewRun(domain.RunSpec{
		ID:         "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Tool:       "mario transcribe",
		Invocation: domain.Invocation{Summary: "mario transcribe ./meeting.m4a"},
		StartedAt:  started,
		FinishedAt: started.Add(time.Second),
		Status:     domain.RunStatusFailed,
		Error:      &domain.RunError{Code: "transcription_failed", Message: "no credential"},
	})
	if err != nil {
		t.Fatalf("NewRun(failed): %v", err)
	}
	if err := writer.WriteRun(ctx, failed); err != nil {
		t.Fatalf("WriteRun(failed) error = %v, want nil", err)
	}

	retry := newRun(t, "019fda81-83cf-72d1-bd4a-f55b6715f8af")
	if err := writer.WriteRun(ctx, retry); err != nil {
		t.Fatalf("WriteRun(retry) error = %v, want nil — a failed run must not block its own retry", err)
	}

	entries, err := os.ReadDir(filepath.Join(root, "runs"))
	if err != nil {
		t.Fatalf("read runs dir: %v", err)
	}
	if len(entries) != 2 {
		t.Errorf("stored %d records, want 2", len(entries))
	}
}

// A repeated run id is no longer something a routine retry provokes, so it now
// means a genuine defect and still fails closed.
func TestWriter_WriteRun_RefusesToOverwriteTheSameRunID(t *testing.T) {
	root := t.TempDir()
	writer := runstore.New(localfs.New(root))
	run := newRun(t, "019fda81-83cf-72d1-bd4a-f55b6715f8ae")

	if err := writer.WriteRun(context.Background(), run); err != nil {
		t.Fatalf("first WriteRun() error = %v, want nil", err)
	}
	err := writer.WriteRun(context.Background(), run)
	if !errors.Is(err, runstore.ErrExists) {
		t.Errorf("second WriteRun() error = %v, want it to wrap runstore.ErrExists", err)
	}
}

func TestWriter_WriteRun_CanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := runstore.New(localfs.New(t.TempDir())).WriteRun(ctx, newRun(t, "019fda81-83cf-72d1-bd4a-f55b6715f8ae"))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("WriteRun() error = %v, want it to wrap context.Canceled", err)
	}
}

// The following tests cover runlog's first reader (the reader the artifact graph
// left as an open item): a Store
// round-trips what it writes, and can list every run it holds.

func TestStore_ReadRun_RoundTripsWhatWasWritten(t *testing.T) {
	store := runstore.New(localfs.New(t.TempDir()))
	written := newRun(t, "019fda81-83cf-72d1-bd4a-f55b6715f8ae")
	if err := store.WriteRun(context.Background(), written); err != nil {
		t.Fatalf("WriteRun() error = %v, want nil", err)
	}

	got, err := store.ReadRun(context.Background(), written.ID)
	if err != nil {
		t.Fatalf("ReadRun() error = %v, want nil", err)
	}
	if got.ID != written.ID || got.Tool != written.Tool || got.Status != written.Status {
		t.Errorf("ReadRun() = %+v, want %+v", got, written)
	}
	if len(got.Inputs) != 1 || got.Inputs[0].ContentHash != written.Inputs[0].ContentHash {
		t.Errorf("ReadRun() Inputs = %+v, want %+v", got.Inputs, written.Inputs)
	}
}

func TestStore_ReadRun_MissingRunWrapsErrNotExist(t *testing.T) {
	store := runstore.New(localfs.New(t.TempDir()))

	_, err := store.ReadRun(context.Background(), "019fda81-83cf-72d1-bd4a-f55b6715f8ae")
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ReadRun() error = %v, want it to wrap os.ErrNotExist", err)
	}
}

func TestStore_ReadRun_CanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := runstore.New(localfs.New(t.TempDir())).ReadRun(ctx, "019fda81-83cf-72d1-bd4a-f55b6715f8ae")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("ReadRun() error = %v, want it to wrap context.Canceled", err)
	}
}

// A store nothing has written to yet — no "runs" directory at all — is a
// coherent, empty answer, not an error: it's exactly the state a fresh
// CAPPY_DATA_DIR starts in.
func TestStore_ListRuns_EmptyStoreDirectory(t *testing.T) {
	runs, err := runstore.New(localfs.New(t.TempDir())).ListRuns(context.Background())
	if err != nil {
		t.Fatalf("ListRuns() error = %v, want nil", err)
	}
	if len(runs) != 0 {
		t.Errorf("ListRuns() = %+v, want empty", runs)
	}
}

// UUIDv7 run ids encode a millisecond timestamp in their leading bits (RFC
// 9562), so string sort is chronological. ListRuns is written to rely on that
// rather than reading each file's startedAt, and this pins it: runs are
// written out of order and must come back in id order regardless.
func TestStore_ListRuns_SortsByRunID(t *testing.T) {
	store := runstore.New(localfs.New(t.TempDir()))
	ctx := context.Background()

	later := newRun(t, "019fda81-83d1-70aa-8000-000000000002")
	earlier := newRun(t, "019fda81-83d0-70aa-8000-000000000001")
	if err := store.WriteRun(ctx, later); err != nil {
		t.Fatalf("WriteRun(later) error = %v, want nil", err)
	}
	if err := store.WriteRun(ctx, earlier); err != nil {
		t.Fatalf("WriteRun(earlier) error = %v, want nil", err)
	}

	runs, err := store.ListRuns(ctx)
	if err != nil {
		t.Fatalf("ListRuns() error = %v, want nil", err)
	}
	if len(runs) != 2 {
		t.Fatalf("ListRuns() = %d runs, want 2", len(runs))
	}
	if runs[0].ID != earlier.ID || runs[1].ID != later.ID {
		t.Errorf("ListRuns() order = [%v, %v], want [%v, %v]", runs[0].ID, runs[1].ID, earlier.ID, later.ID)
	}
}

// A multi-run graph built through the real writer: an ingest run that takes
// custody of a recording (Inputs only — ingest never produces bytes), a
// transcribe run that reads the same recording and produces a transcript, and
// an unrelated run. ListRuns must return all three so a Finder built on top of
// it (internal/runlog/app.Finder) can answer both graph questions from real,
// round-tripped records rather than only from in-memory fixtures.
func TestStore_ListRuns_ReturnsAMultiRunGraph(t *testing.T) {
	store := runstore.New(localfs.New(t.TempDir()))
	ctx := context.Background()
	start := time.Date(2026, 8, 8, 9, 0, 0, 0, time.UTC)

	ingest, err := domain.NewRun(domain.RunSpec{
		ID:         "019fda81-83d0-7000-8000-000000000001",
		Tool:       "mario ingest",
		Invocation: domain.Invocation{Summary: "mario ingest ./meeting.m4a"},
		StartedAt:  start,
		FinishedAt: start.Add(time.Second),
		Status:     domain.RunStatusCompleted,
		Inputs: []domain.ArtifactRef{{
			ID: "019fda81-83d0-7000-8000-000000000011", Ref: artifact.Ref{Kind: "audio", Location: "./meeting.m4a", ContentHash: "sha256:recording", MediaType: "audio/mp4"},
		}},
	})
	if err != nil {
		t.Fatalf("NewRun(ingest): %v", err)
	}

	transcribe, err := domain.NewRun(domain.RunSpec{
		ID:         "019fda81-83d1-7000-8000-000000000002",
		Tool:       "mario transcribe",
		Invocation: domain.Invocation{Summary: "mario transcribe ./meeting.m4a"},
		StartedAt:  start.Add(time.Minute),
		FinishedAt: start.Add(2 * time.Minute),
		Status:     domain.RunStatusCompleted,
		Inputs: []domain.ArtifactRef{{
			ID: "019fda81-83d1-7000-8000-000000000021", Ref: artifact.Ref{Kind: "audio", Location: "./meeting.m4a", ContentHash: "sha256:recording", MediaType: "audio/mp4"},
		}},
		Outputs: []domain.ArtifactRef{{
			ID: "019fda81-83d1-7000-8000-000000000022", Ref: artifact.Ref{Kind: "transcript", Location: "./meeting.m4a.transcript.md", ContentHash: "sha256:transcript", MediaType: "text/markdown"},
		}},
	})
	if err != nil {
		t.Fatalf("NewRun(transcribe): %v", err)
	}

	unrelated, err := domain.NewRun(domain.RunSpec{
		ID:         "019fda81-83d2-7000-8000-000000000003",
		Tool:       "mario ingest",
		Invocation: domain.Invocation{Summary: "mario ingest ./other.wav"},
		StartedAt:  start.Add(5 * time.Minute),
		FinishedAt: start.Add(5*time.Minute + time.Second),
		Status:     domain.RunStatusCompleted,
		Inputs: []domain.ArtifactRef{{
			ID: "019fda81-83d2-7000-8000-000000000031", Ref: artifact.Ref{Kind: "audio", Location: "./other.wav", ContentHash: "sha256:unrelated", MediaType: "audio/wav"},
		}},
	})
	if err != nil {
		t.Fatalf("NewRun(unrelated): %v", err)
	}

	for _, run := range []domain.Run{ingest, transcribe, unrelated} {
		if err := store.WriteRun(ctx, run); err != nil {
			t.Fatalf("WriteRun(%s): %v", run.ID, err)
		}
	}

	runs, err := store.ListRuns(ctx)
	if err != nil {
		t.Fatalf("ListRuns() error = %v, want nil", err)
	}
	if len(runs) != 3 {
		t.Fatalf("ListRuns() = %d runs, want 3", len(runs))
	}

	var consumers, producers int
	for _, run := range runs {
		if run.HasInputHash("sha256:recording") {
			consumers++
		}
		if run.HasOutputHash("sha256:transcript") {
			producers++
		}
	}
	if consumers != 2 {
		t.Errorf("runs referencing sha256:recording as an Input = %d, want 2 (ingest and transcribe)", consumers)
	}
	if producers != 1 {
		t.Errorf("runs referencing sha256:transcript as an Output = %d, want 1 (transcribe)", producers)
	}
}

func TestStore_ListRuns_CanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := runstore.New(localfs.New(t.TempDir())).ListRuns(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("ListRuns() error = %v, want it to wrap context.Canceled", err)
	}
}
