// Package app holds runlog's use case for recording a Run and the ports it
// needs. Like internal/intake/app, time is not a port: callers pass
// startedAt/finishedAt in rather than this package reading a clock.
package app

import (
	"context"
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

// IDGenerator mints RunIDs and ArtifactRefIDs. Implemented by
// internal/runlog/adapter/idgen, which wraps internal/platform/idgen.
type IDGenerator interface {
	NewRunID() (domain.RunID, error)
	NewArtifactRefID() (domain.ArtifactRefID, error)
}

// Writer persists a Run. It takes only the Run: a record is
// stored under the run's own id, so there is nothing else the adapter needs to
// be told about where it goes. The parameter it used to take — the path the
// caller was operating on — was a weaker stand-in for what Record.Inputs now
// says properly, and it made a failed run and its own successful retry compete
// for one filename.
type Writer interface {
	WriteRun(ctx context.Context, run domain.Run) error
}

// Artifact is what a caller reports reading or producing; Recorder mints the
// ArtifactRefID and builds the domain.ArtifactRef itself, so minting stays
// an internal detail callers don't need to know about. One type serves both
// directions, as domain.ArtifactRef does: which slice of a Record it lands in
// is what makes it an input or an output.
type Artifact struct {
	artifact.Ref

	// Origin is optional and carries whatever detection the caller already ran.
	// See domain.ArtifactRef.Origin for what an empty one means.
	Origin string
}

// Record is what a caller reports about one invocation. It is a struct and not
// a parameter list for the reason domain.RunSpec is: Inputs and Outputs are the
// same type adjacent to each other, and positionally, swapping them compiles
// and silently reverses the derivation edge.
//
// Intake is a field rather than the functional option it used to be. The option
// existed so call sites with no intake would not have to pass nil to say so; a
// struct gets that for free by letting them leave the field out. Only ingest
// sets it: speak and transcribe do not route through intake, and making them do
// so is a separate decision.
type Record struct {
	// ID is the run's identifier. Zero means "mint one", which is what most
	// callers want: they know what they did only once it is over. `mario
	// meetings` is the exception — every artifact it captures records the run
	// that captured it, so it needs the id before there is
	// anything to record, and both must be the same id or the edge points at
	// no run at all.
	ID                domain.RunID
	Tool              string
	InvocationSummary string
	StartedAt         time.Time
	FinishedAt        time.Time
	Inputs            []Artifact
	Outputs           []Artifact
	// GitRefs is where the work sat in version control. Unlike Inputs and
	// Outputs it is passed through as the domain type: a ref carries no
	// identifier for this package to mint, so there is nothing for a second
	// type to hide.
	GitRefs []domain.GitRef
	Intake  *domain.IntakeRef
	// Trigger is what started a work-loop pass, and empty for any other run.
	Trigger domain.Trigger
	// Session is the agent session the run launched, zero for none.
	Session agentlog.Identity
	// Launch is an agent launch's facts, nil for any other run.
	Launch *domain.Launch
	// Member is the roster member who caused the run, empty for none.
	Member string
}

// Recorder is runlog's use case: given what a tool invocation did, mint a
// RunID, build a Run, and persist it.
type Recorder struct {
	ids    IDGenerator
	writer Writer
}

func NewRecorder(ids IDGenerator, writer Writer) *Recorder {
	return &Recorder{ids: ids, writer: writer}
}

// NewRunID mints an id ahead of the run it will identify, for a caller that
// has to stamp the id into artifacts while the run is still going.
func (r *Recorder) NewRunID() (domain.RunID, error) {
	id, err := r.ids.NewRunID()
	if err != nil {
		return "", fmt.Errorf("runlog: mint run id: %w", err)
	}
	return id, nil
}

// RecordCompleted records a Run that finished cleanly.
func (r *Recorder) RecordCompleted(ctx context.Context, rec Record) (domain.Run, error) {
	return r.record(ctx, rec, domain.RunStatusCompleted, nil)
}

// RecordFailed records a Run that did not complete. Outputs may be empty; a run
// that failed before producing anything still has Inputs to say what it was
// working on, and still gets its own record rather than contesting one.
func (r *Recorder) RecordFailed(ctx context.Context, rec Record, runErr domain.RunError) (domain.Run, error) {
	return r.record(ctx, rec, domain.RunStatusFailed, &runErr)
}

func (r *Recorder) record(
	ctx context.Context,
	rec Record,
	status domain.RunStatus,
	runErr *domain.RunError,
) (domain.Run, error) {
	runID := rec.ID
	if runID == "" {
		var err error
		if runID, err = r.NewRunID(); err != nil {
			return domain.Run{}, err
		}
	}

	inputs, err := r.toRefs(rec.Inputs)
	if err != nil {
		return domain.Run{}, err
	}
	outputs, err := r.toRefs(rec.Outputs)
	if err != nil {
		return domain.Run{}, err
	}

	run, err := domain.NewRun(domain.RunSpec{
		ID:         runID,
		Tool:       rec.Tool,
		Invocation: domain.Invocation{Summary: rec.InvocationSummary},
		StartedAt:  rec.StartedAt,
		FinishedAt: rec.FinishedAt,
		Status:     status,
		Error:      runErr,
		Inputs:     inputs,
		Outputs:    outputs,
		GitRefs:    rec.GitRefs,
		Intake:     rec.Intake,
		Trigger:    rec.Trigger,
		Session:    rec.Session,
		Launch:     rec.Launch,
		Member:     rec.Member,
	})
	if err != nil {
		return domain.Run{}, fmt.Errorf("runlog: build run: %w", err)
	}

	if err := r.writer.WriteRun(ctx, run); err != nil {
		return domain.Run{}, fmt.Errorf("runlog: write run %s: %w", run.ID, err)
	}

	return run, nil
}

// toRefs mints an ArtifactRefID per artifact. A ref id identifies the
// reference, not the bytes, so the same content appearing as one run's output
// and another's input gets two ids and one content hash — which is exactly what
// makes the hash usable as the graph's node key.
func (r *Recorder) toRefs(artifacts []Artifact) ([]domain.ArtifactRef, error) {
	refs := make([]domain.ArtifactRef, len(artifacts))
	for i, a := range artifacts {
		refID, err := r.ids.NewArtifactRefID()
		if err != nil {
			return nil, fmt.Errorf("runlog: mint artifact ref id: %w", err)
		}
		refs[i] = domain.ArtifactRef{
			ID:     refID,
			Ref:    a.Ref,
			Origin: a.Origin,
		}
	}
	return refs, nil
}
