package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/runlog/app"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

type fakeIDs struct {
	runIDs      []domain.RunID
	artifactIDs []domain.ArtifactRefID
	runErr      error
	artifactErr error
}

func (f *fakeIDs) NewRunID() (domain.RunID, error) {
	if f.runErr != nil {
		return "", f.runErr
	}
	id := f.runIDs[0]
	f.runIDs = f.runIDs[1:]
	return id, nil
}

func (f *fakeIDs) NewArtifactRefID() (domain.ArtifactRefID, error) {
	if f.artifactErr != nil {
		return "", f.artifactErr
	}
	id := f.artifactIDs[0]
	f.artifactIDs = f.artifactIDs[1:]
	return id, nil
}

type fakeWriter struct {
	got   domain.Run
	calls int
	err   error
}

func (f *fakeWriter) WriteRun(_ context.Context, run domain.Run) error {
	f.got = run
	f.calls++
	return f.err
}

func started() time.Time { return time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC) }

func TestRecorder_RecordCompleted(t *testing.T) {
	ids := &fakeIDs{
		runIDs:      []domain.RunID{"019fda81-83cf-72d1-bd4a-f55b6715f8ae"},
		artifactIDs: []domain.ArtifactRefID{"019fda81-83d0-7e0f-acb9-8021dcd0e0cf"},
	}
	writer := &fakeWriter{}
	recorder := app.NewRecorder(ids, writer)

	run, err := recorder.RecordCompleted(context.Background(), app.Record{
		Tool:              "ingest audio",
		InvocationSummary: "mario ingest audio ./meeting.wav",
		StartedAt:         started(),
		FinishedAt:        started().Add(90 * time.Second),
		Outputs: []app.Artifact{{
			Ref: artifact.Ref{Kind: "audio", Location: "./meeting.wav", ContentHash: "sha256:abc", MediaType: "audio/wav"},
		}},
	})
	if err != nil {
		t.Fatalf("RecordCompleted() error = %v, want nil", err)
	}
	if run.ID != "019fda81-83cf-72d1-bd4a-f55b6715f8ae" {
		t.Errorf("ID = %v, want the minted run id", run.ID)
	}
	if run.Status != domain.RunStatusCompleted {
		t.Errorf("Status = %v, want %v", run.Status, domain.RunStatusCompleted)
	}
	if len(run.Outputs) != 1 || run.Outputs[0].ID != "019fda81-83d0-7e0f-acb9-8021dcd0e0cf" {
		t.Errorf("Outputs = %+v, want one ref with the minted artifact id", run.Outputs)
	}
	if writer.got.ID != run.ID {
		t.Errorf("writer saw run %v, want %v", writer.got.ID, run.ID)
	}
}

// Both sides of the edge get their own minted ref id, and the recorder keeps
// them on the side the caller put them on.
func TestRecorder_MintsRefIDsForInputsAndOutputs(t *testing.T) {
	ids := &fakeIDs{
		runIDs: []domain.RunID{"019fda81-83cf-72d1-bd4a-f55b6715f8ae"},
		artifactIDs: []domain.ArtifactRefID{
			"019fda81-83d0-7e0f-acb9-8021dcd0e0c1",
			"019fda81-83d0-7e0f-acb9-8021dcd0e0c2",
		},
	}
	writer := &fakeWriter{}
	recorder := app.NewRecorder(ids, writer)

	run, err := recorder.RecordCompleted(context.Background(), app.Record{
		Tool:              "mario transcribe",
		InvocationSummary: "mario transcribe ./meeting.m4a",
		StartedAt:         started(),
		FinishedAt:        started().Add(time.Minute),
		Inputs: []app.Artifact{{
			Ref: artifact.Ref{Kind: "audio", Location: "./meeting.m4a", ContentHash: "sha256:source", MediaType: "audio/mp4"},
		}},
		Outputs: []app.Artifact{{
			Ref: artifact.Ref{Kind: "transcript", Location: "./meeting.m4a.transcript.md", ContentHash: "sha256:derived", MediaType: "text/markdown"},
		}},
	})
	if err != nil {
		t.Fatalf("RecordCompleted() error = %v, want nil", err)
	}
	if len(run.Inputs) != 1 || run.Inputs[0].ContentHash != "sha256:source" {
		t.Errorf("Inputs = %+v, want the source artifact", run.Inputs)
	}
	if len(run.Outputs) != 1 || run.Outputs[0].ContentHash != "sha256:derived" {
		t.Errorf("Outputs = %+v, want the derived artifact", run.Outputs)
	}
	// A ref id identifies the reference, not the bytes, so the two sides never
	// share one even when the same content appears on both.
	if run.Inputs[0].ID == run.Outputs[0].ID {
		t.Errorf("input and output share ref id %v, want distinct ids", run.Inputs[0].ID)
	}
	if writer.got.Inputs[0].ContentHash != "sha256:source" {
		t.Errorf("writer saw Inputs = %+v, want them persisted", writer.got.Inputs)
	}
}

func TestRecorder_RecordFailed(t *testing.T) {
	ids := &fakeIDs{
		runIDs:      []domain.RunID{"019fda81-83cf-72d1-bd4a-f55b6715f8ae"},
		artifactIDs: []domain.ArtifactRefID{"019fda81-83d0-7e0f-acb9-8021dcd0e0cf"},
	}
	writer := &fakeWriter{}
	recorder := app.NewRecorder(ids, writer)
	runErr := domain.RunError{Code: "source-unreadable", Message: "open ./missing.wav: no such file or directory"}

	// A run that produced nothing still says what it was working on — which is
	// what the removed `alongside` parameter was standing in for, now recorded
	// as an actual graph edge.
	run, err := recorder.RecordFailed(context.Background(), app.Record{
		Tool:              "ingest audio",
		InvocationSummary: "mario ingest audio ./missing.wav",
		StartedAt:         started(),
		FinishedAt:        started().Add(2 * time.Second),
		Inputs: []app.Artifact{{
			Ref: artifact.Ref{Kind: "audio", Location: "./missing.wav", ContentHash: "sha256:abc", MediaType: "audio/wav"},
		}},
	}, runErr)
	if err != nil {
		t.Fatalf("RecordFailed() error = %v, want nil", err)
	}
	if run.Status != domain.RunStatusFailed {
		t.Errorf("Status = %v, want %v", run.Status, domain.RunStatusFailed)
	}
	if run.Error == nil || *run.Error != runErr {
		t.Errorf("Error = %v, want %v", run.Error, runErr)
	}
	if len(run.Outputs) != 0 {
		t.Errorf("Outputs = %+v, want empty", run.Outputs)
	}
	if len(run.Inputs) != 1 {
		t.Errorf("Inputs = %+v, want the artifact the run was working on", run.Inputs)
	}
}

// The tombstone regression. Recording a failure and then recording
// the retry that succeeded must produce two records, not a collision: the
// recorder mints a fresh run id per call and the writer is keyed by nothing
// else. Before this, both were named after the output path, so the successful
// retry could not be recorded at all.
func TestRecorder_FailedRunDoesNotBlockItsSuccessfulRetry(t *testing.T) {
	ids := &fakeIDs{
		runIDs: []domain.RunID{
			"019fda81-83cf-72d1-bd4a-f55b6715f8ae",
			"019fda81-83cf-72d1-bd4a-f55b6715f8af",
		},
		artifactIDs: []domain.ArtifactRefID{"019fda81-83d0-7e0f-acb9-8021dcd0e0cf"},
	}
	writer := &fakeWriter{}
	recorder := app.NewRecorder(ids, writer)

	rec := app.Record{
		Tool:              "mario transcribe",
		InvocationSummary: "mario transcribe ./meeting.m4a",
		StartedAt:         started(),
		FinishedAt:        started().Add(time.Second),
	}

	failed, err := recorder.RecordFailed(context.Background(), rec,
		domain.RunError{Code: "transcription_failed", Message: "no credential"})
	if err != nil {
		t.Fatalf("RecordFailed() error = %v, want nil", err)
	}

	// The retry: same command, same file, now succeeding and producing output.
	rec.Outputs = []app.Artifact{{
		Ref: artifact.Ref{Kind: "transcript", Location: "./meeting.m4a.transcript.md", ContentHash: "sha256:derived", MediaType: "text/markdown"},
	}}
	completed, err := recorder.RecordCompleted(context.Background(), rec)
	if err != nil {
		t.Fatalf("RecordCompleted() after a failure error = %v, want nil — the retry must be recordable", err)
	}

	if failed.ID == completed.ID {
		t.Errorf("both runs got id %v, want two distinct records", failed.ID)
	}
	if writer.calls != 2 {
		t.Errorf("writer.calls = %d, want 2", writer.calls)
	}
}

func TestRecorder_RunIDGeneratorError(t *testing.T) {
	wantErr := errors.New("no randomness available")
	recorder := app.NewRecorder(&fakeIDs{runErr: wantErr}, &fakeWriter{})

	_, err := recorder.RecordCompleted(context.Background(), app.Record{
		Tool: "ingest audio", InvocationSummary: "summary",
		StartedAt: started(), FinishedAt: started(),
	})
	if !errors.Is(err, wantErr) {
		t.Errorf("RecordCompleted() error = %v, want it to wrap %v", err, wantErr)
	}
}

func TestRecorder_ArtifactIDGeneratorError(t *testing.T) {
	wantErr := errors.New("no randomness available")
	ids := &fakeIDs{runIDs: []domain.RunID{"019fda81-83cf-72d1-bd4a-f55b6715f8ae"}, artifactErr: wantErr}
	recorder := app.NewRecorder(ids, &fakeWriter{})

	_, err := recorder.RecordCompleted(context.Background(), app.Record{
		Tool: "ingest audio", InvocationSummary: "summary",
		StartedAt: started(), FinishedAt: started(),
		Outputs: []app.Artifact{{Ref: artifact.Ref{Kind: "audio", Location: "./meeting.wav", ContentHash: "sha256:abc", MediaType: "audio/wav"}}},
	})
	if !errors.Is(err, wantErr) {
		t.Errorf("RecordCompleted() error = %v, want it to wrap %v", err, wantErr)
	}
}

// The same failure must surface when it is an *input* that cannot be given a
// ref id, not only an output — the two sides go through one code path and this
// is what proves it stayed that way.
func TestRecorder_ArtifactIDGeneratorErrorOnInputs(t *testing.T) {
	wantErr := errors.New("no randomness available")
	ids := &fakeIDs{runIDs: []domain.RunID{"019fda81-83cf-72d1-bd4a-f55b6715f8ae"}, artifactErr: wantErr}
	recorder := app.NewRecorder(ids, &fakeWriter{})

	_, err := recorder.RecordCompleted(context.Background(), app.Record{
		Tool: "mario transcribe", InvocationSummary: "summary",
		StartedAt: started(), FinishedAt: started(),
		Inputs: []app.Artifact{{Ref: artifact.Ref{Kind: "audio", Location: "./meeting.m4a", ContentHash: "sha256:abc", MediaType: "audio/mp4"}}},
	})
	if !errors.Is(err, wantErr) {
		t.Errorf("RecordCompleted() error = %v, want it to wrap %v", err, wantErr)
	}
}

func TestRecorder_WriterError(t *testing.T) {
	wantErr := errors.New("run file already exists")
	ids := &fakeIDs{runIDs: []domain.RunID{"019fda81-83cf-72d1-bd4a-f55b6715f8ae"}}
	recorder := app.NewRecorder(ids, &fakeWriter{err: wantErr})

	_, err := recorder.RecordCompleted(context.Background(), app.Record{
		Tool: "ingest audio", InvocationSummary: "summary",
		StartedAt: started(), FinishedAt: started(),
	})
	if !errors.Is(err, wantErr) {
		t.Errorf("RecordCompleted() error = %v, want it to wrap %v", err, wantErr)
	}
}

func TestRecorder_WithIntake(t *testing.T) {
	// D-13: the capture that occasioned a run used to be discarded at the
	// composition root, so nothing on disk connected an ingest's record to the
	// intake it came from.
	ids := &fakeIDs{runIDs: []domain.RunID{"019fda81-83cf-72d1-bd4a-f55b6715f8ae"}}
	writer := &fakeWriter{}
	recorder := app.NewRecorder(ids, writer)
	intake := domain.IntakeRef("019fda81-83d0-7111-9000-0000000000aa")

	run, err := recorder.RecordCompleted(context.Background(), app.Record{
		Tool: "mario ingest", InvocationSummary: "mario ingest ./meeting.wav",
		StartedAt: started(), FinishedAt: started().Add(time.Second),
		Intake: &intake,
	})
	if err != nil {
		t.Fatalf("RecordCompleted() error = %v, want nil", err)
	}
	if run.Intake == nil || *run.Intake != intake {
		t.Errorf("Intake = %v, want %v", run.Intake, intake)
	}
	if writer.got.Intake == nil || *writer.got.Intake != intake {
		t.Errorf("writer saw Intake = %v, want it persisted", writer.got.Intake)
	}
}

func TestRecorder_WithoutIntakeIsUnchanged(t *testing.T) {
	// Leaving the field out is how a call site with no intake to declare —
	// speak, transcribe, a failed capture — says so.
	ids := &fakeIDs{runIDs: []domain.RunID{"019fda81-83cf-72d1-bd4a-f55b6715f8ae"}}
	recorder := app.NewRecorder(ids, &fakeWriter{})

	run, err := recorder.RecordFailed(context.Background(), app.Record{
		Tool: "mario ingest", InvocationSummary: "mario ingest ./missing.wav",
		StartedAt: started(), FinishedAt: started().Add(time.Second),
	}, domain.RunError{Code: "capture_failed", Message: "open ./missing.wav: no such file"})
	if err != nil {
		t.Fatalf("RecordFailed() error = %v, want nil", err)
	}
	if run.Intake != nil {
		t.Errorf("Intake = %v, want nil", run.Intake)
	}
}

// Git refs carry no identifier for this package to mint, so they pass straight
// through — the assertion is that they arrive at the writer at all, since a
// field dropped in the middle layer looks exactly like a caller that named no
// repository.
func TestRecordCompleted_CarriesGitRefsToTheWriter(t *testing.T) {
	ids := &fakeIDs{runIDs: []domain.RunID{"019fe200-0000-7000-8000-000000000001"}}
	writer := &fakeWriter{}
	recorder := app.NewRecorder(ids, writer)

	_, err := recorder.RecordCompleted(context.Background(), app.Record{
		Tool:              "mario agent",
		InvocationSummary: "claude, task tg-18",
		StartedAt:         started(),
		FinishedAt:        started().Add(time.Minute),
		GitRefs: []domain.GitRef{
			{RepoPath: "/projects/tasks-tg-18", Branch: "tasks-tg-18", Commit: "9f86d081"},
		},
	})
	if err != nil {
		t.Fatalf("RecordCompleted() error = %v, want nil", err)
	}
	if len(writer.got.GitRefs) != 1 || writer.got.GitRefs[0].Branch != "tasks-tg-18" {
		t.Errorf("GitRefs = %+v, want the ref the caller reported", writer.got.GitRefs)
	}
}

func TestRecorder_KeepsTheTrigger(t *testing.T) {
	writer := &fakeWriter{}
	recorder := app.NewRecorder(&fakeIDs{runIDs: []domain.RunID{"019fda81-83cf-72d1-bd4a-f55b6715f8ae"}}, writer)
	if _, err := recorder.RecordCompleted(context.Background(), app.Record{
		Tool:              "mario agent",
		InvocationSummary: "mario agent claude work-orchestrator",
		StartedAt:         started(),
		FinishedAt:        started(),
		Trigger:           domain.TriggerSupervisor,
	}); err != nil {
		t.Fatalf("RecordCompleted() error = %v", err)
	}
	if writer.got.Trigger != domain.TriggerSupervisor {
		t.Errorf("Trigger = %q, want supervisor", writer.got.Trigger)
	}
}
