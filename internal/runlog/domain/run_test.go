package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

// validSpec returns a spec that passes every invariant, for tests to break one
// field of at a time.
func validSpec(t *testing.T) domain.RunSpec {
	t.Helper()
	started := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)
	return domain.RunSpec{
		ID:         "run-1",
		Tool:       "ingest audio",
		Invocation: domain.Invocation{Summary: "mario ingest audio ./meeting.wav"},
		StartedAt:  started,
		FinishedAt: started.Add(90 * time.Second),
		Status:     domain.RunStatusCompleted,
	}
}

func completeRef() domain.ArtifactRef {
	return domain.ArtifactRef{
		ID:  "019fda81-83d0-7e0f-acb9-8021dcd0e0cf",
		Ref: artifact.Ref{Kind: "audio", Location: "./meeting.wav", ContentHash: "sha256:abc", MediaType: "audio/wav"},
	}
}

func TestNewRun_Completed(t *testing.T) {
	spec := validSpec(t)
	spec.Outputs = []domain.ArtifactRef{completeRef()}

	run, err := domain.NewRun(spec)
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}
	if run.Status != domain.RunStatusCompleted {
		t.Errorf("Status = %v, want %v", run.Status, domain.RunStatusCompleted)
	}
	if run.Error != nil {
		t.Errorf("Error = %v, want nil", run.Error)
	}
}

func TestNewRun_FailedRequiresError(t *testing.T) {
	spec := validSpec(t)
	spec.Status = domain.RunStatusFailed

	if _, err := domain.NewRun(spec); err == nil {
		t.Fatal("NewRun() error = nil, want error for failed run without an error")
	}
}

func TestNewRun_CompletedRejectsError(t *testing.T) {
	spec := validSpec(t)
	spec.Error = &domain.RunError{Code: "boom", Message: "went wrong"}

	if _, err := domain.NewRun(spec); err == nil {
		t.Fatal("NewRun() error = nil, want error for completed run carrying an error")
	}
}

func TestNewRun_NilArtifactSlicesBecomeEmptySlices(t *testing.T) {
	run, err := domain.NewRun(validSpec(t))
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}
	// Both sides are normalised, so no caller has to distinguish nil from
	// empty and the envelope's absent-means-empty reading has one
	// representation on this side of the boundary.
	if run.Inputs == nil {
		t.Error("Inputs = nil, want an empty, non-nil slice")
	}
	if len(run.Inputs) != 0 {
		t.Errorf("len(Inputs) = %d, want 0", len(run.Inputs))
	}
	if run.Outputs == nil {
		t.Error("Outputs = nil, want an empty, non-nil slice")
	}
	if len(run.Outputs) != 0 {
		t.Errorf("len(Outputs) = %d, want 0", len(run.Outputs))
	}
}

// The derivation edge the run log exists for: a run names what it read and what it
// wrote, and the two sides stay distinct.
func TestNewRun_KeepsInputsAndOutputsDistinct(t *testing.T) {
	source := completeRef()
	derived := domain.ArtifactRef{
		ID:  "019fda81-83d0-7e0f-acb9-8021dcd0e0d0",
		Ref: artifact.Ref{Kind: "transcript", Location: "./meeting.wav.transcript.md", ContentHash: "sha256:def", MediaType: "text/markdown"},
	}

	spec := validSpec(t)
	spec.Inputs = []domain.ArtifactRef{source}
	spec.Outputs = []domain.ArtifactRef{derived}

	run, err := domain.NewRun(spec)
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}
	if len(run.Inputs) != 1 || run.Inputs[0].ContentHash != source.ContentHash {
		t.Errorf("Inputs = %+v, want the source artifact", run.Inputs)
	}
	if len(run.Outputs) != 1 || run.Outputs[0].ContentHash != derived.ContentHash {
		t.Errorf("Outputs = %+v, want the derived artifact", run.Outputs)
	}
}

func TestNewRun_FinishedBeforeStarted(t *testing.T) {
	spec := validSpec(t)
	spec.FinishedAt = spec.StartedAt.Add(-time.Second)

	if _, err := domain.NewRun(spec); !errors.Is(err, domain.ErrFinishedBeforeStart) {
		t.Errorf("NewRun() error = %v, want %v", err, domain.ErrFinishedBeforeStart)
	}
}

func TestNewRun_MissingRequiredFields(t *testing.T) {
	tests := map[string]struct {
		breakIt func(*domain.RunSpec)
		wantErr error
	}{
		"missing id":      {func(s *domain.RunSpec) { s.ID = "" }, domain.ErrMissingID},
		"missing tool":    {func(s *domain.RunSpec) { s.Tool = "" }, domain.ErrMissingTool},
		"missing summary": {func(s *domain.RunSpec) { s.Invocation = domain.Invocation{} }, domain.ErrMissingSummary},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			spec := validSpec(t)
			tt.breakIt(&spec)
			if _, err := domain.NewRun(spec); !errors.Is(err, tt.wantErr) {
				t.Errorf("NewRun() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

// Inputs are validated exactly as strictly as outputs. A half-described input
// would put an unresolvable node in the graph, making a traversal that finds
// nothing indistinguishable from one whose edge was never usable.
func TestNewRun_RejectsIncompleteArtifactRef(t *testing.T) {
	breakers := map[string]func(domain.ArtifactRef) domain.ArtifactRef{
		"missing id":          func(r domain.ArtifactRef) domain.ArtifactRef { r.ID = ""; return r },
		"missing kind":        func(r domain.ArtifactRef) domain.ArtifactRef { r.Kind = ""; return r },
		"missing location":    func(r domain.ArtifactRef) domain.ArtifactRef { r.Location = ""; return r },
		"missing contentHash": func(r domain.ArtifactRef) domain.ArtifactRef { r.ContentHash = ""; return r },
		"missing mediaType":   func(r domain.ArtifactRef) domain.ArtifactRef { r.MediaType = ""; return r },
	}
	sides := map[string]func(*domain.RunSpec, domain.ArtifactRef){
		"input":  func(s *domain.RunSpec, r domain.ArtifactRef) { s.Inputs = []domain.ArtifactRef{r} },
		"output": func(s *domain.RunSpec, r domain.ArtifactRef) { s.Outputs = []domain.ArtifactRef{r} },
	}

	for side, put := range sides {
		for name, breakIt := range breakers {
			t.Run(side+"/"+name, func(t *testing.T) {
				spec := validSpec(t)
				put(&spec, breakIt(completeRef()))
				if _, err := domain.NewRun(spec); err == nil {
					t.Fatalf("NewRun() error = nil, want error for %s with %s", side, name)
				}
			})
		}
	}
}

func TestNewRun_Intake(t *testing.T) {
	intake := domain.IntakeRef("019fda81-83cf-72d1-bd4a-f55b6715f8ae")
	spec := validSpec(t)
	spec.Intake = &intake

	run, err := domain.NewRun(spec)
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}
	if run.Intake == nil || *run.Intake != intake {
		t.Errorf("Intake = %v, want %v", run.Intake, intake)
	}
}

func TestNewRun_RejectsAnEmptyIntakeRef(t *testing.T) {
	empty := domain.IntakeRef("")
	spec := validSpec(t)
	spec.Intake = &empty

	if _, err := domain.NewRun(spec); !errors.Is(err, domain.ErrEmptyIntakeRef) {
		t.Errorf("NewRun() error = %v, want %v", err, domain.ErrEmptyIntakeRef)
	}
}

// A run with no intake is the normal case, not a degraded one: speak and
// transcribe do not route through intake, and a capture that failed never
// produced one to point at.
func TestNewRun_WithoutIntake(t *testing.T) {
	run, err := domain.NewRun(validSpec(t))
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}
	if run.Intake != nil {
		t.Errorf("Intake = %v, want nil", run.Intake)
	}
}

// Intake and Inputs are different edges and must not be conflated: one says the
// run was occasioned by a capture, the other says which bytes it read. A run
// can carry both, and each has to survive the other being present.
func TestNewRun_IntakeAndInputsAreIndependentEdges(t *testing.T) {
	intake := domain.IntakeRef("019fda81-83cf-72d1-bd4a-f55b6715f8ae")
	spec := validSpec(t)
	spec.Intake = &intake
	spec.Inputs = []domain.ArtifactRef{completeRef()}

	run, err := domain.NewRun(spec)
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}
	if run.Intake == nil || *run.Intake != intake {
		t.Errorf("Intake = %v, want %v", run.Intake, intake)
	}
	if len(run.Inputs) != 1 {
		t.Errorf("len(Inputs) = %d, want 1", len(run.Inputs))
	}
}

// HasInputHash and HasOutputHash are the traversal predicate the graph needs
// — "one predicate over the same field pair" — read from whichever side a
// caller is asking about. These are the primitives a reader builds "has this
// been transcribed" and "where did this come from" out of.
func TestRun_HasInputHash(t *testing.T) {
	spec := validSpec(t)
	spec.Inputs = []domain.ArtifactRef{completeRef()}
	run, err := domain.NewRun(spec)
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}

	if !run.HasInputHash("sha256:abc") {
		t.Error("HasInputHash(sha256:abc) = false, want true")
	}
	if run.HasInputHash("sha256:other") {
		t.Error("HasInputHash(sha256:other) = true, want false")
	}
	if run.HasOutputHash("sha256:abc") {
		t.Error("HasOutputHash(sha256:abc) = true, want false — that hash is an input, not an output")
	}
}

func TestRun_HasOutputHash(t *testing.T) {
	spec := validSpec(t)
	spec.Outputs = []domain.ArtifactRef{completeRef()}
	run, err := domain.NewRun(spec)
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}

	if !run.HasOutputHash("sha256:abc") {
		t.Error("HasOutputHash(sha256:abc) = false, want true")
	}
	if run.HasInputHash("sha256:abc") {
		t.Error("HasInputHash(sha256:abc) = true, want false — that hash is an output, not an input")
	}
}

// A run that read and wrote the same content hash reports true on both sides.
// Nothing in the domain says this can't happen (a no-op transform, a copy), so
// the predicate must not assume the two sides are disjoint.
func TestRun_HasHash_SameHashOnBothSides(t *testing.T) {
	spec := validSpec(t)
	spec.Inputs = []domain.ArtifactRef{completeRef()}
	spec.Outputs = []domain.ArtifactRef{completeRef()}
	run, err := domain.NewRun(spec)
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}

	if !run.HasInputHash("sha256:abc") || !run.HasOutputHash("sha256:abc") {
		t.Error("want both sides true when the same hash appears on both")
	}
}

// A git ref with no repository path says "a repository" and names none. The
// envelope's own minLength would reject it one layer later, where the caller
// has already been told the run was recorded.
func TestNewRun_RejectsAGitRefWithNoRepoPath(t *testing.T) {
	_, err := domain.NewRun(domain.RunSpec{
		ID:         "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Tool:       "mario agent",
		Invocation: domain.Invocation{Summary: "claude, task tg-18"},
		StartedAt:  time.Date(2026, 8, 21, 9, 0, 0, 0, time.UTC),
		FinishedAt: time.Date(2026, 8, 21, 9, 30, 0, 0, time.UTC),
		Status:     domain.RunStatusCompleted,
		GitRefs:    []domain.GitRef{{Branch: "tasks-tg-18", Commit: "9f86d081"}},
	})
	if !errors.Is(err, domain.ErrMissingRepoPath) {
		t.Fatalf("NewRun() error = %v, want ErrMissingRepoPath", err)
	}
}

// A branch and a commit are each allowed to be absent, because each absence is
// a real state of a directory an agent was handed: a worktree checked out at a
// commit rather than a name, and a repository nobody has committed to yet.
func TestNewRun_AcceptsAGitRefWithNeitherBranchNorCommit(t *testing.T) {
	run, err := domain.NewRun(domain.RunSpec{
		ID:         "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Tool:       "mario agent",
		Invocation: domain.Invocation{Summary: "claude, task tg-18"},
		StartedAt:  time.Date(2026, 8, 21, 9, 0, 0, 0, time.UTC),
		FinishedAt: time.Date(2026, 8, 21, 9, 30, 0, 0, time.UTC),
		Status:     domain.RunStatusCompleted,
		GitRefs:    []domain.GitRef{{RepoPath: "/srv/agent/projects/fresh"}},
	})
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}
	if len(run.GitRefs) != 1 || run.GitRefs[0].RepoPath != "/srv/agent/projects/fresh" {
		t.Fatalf("GitRefs = %+v, want the one repository the run named", run.GitRefs)
	}
}

// "This run named no repository" is one fact, so it has one representation on
// this side of the boundary — the same normalisation inputs and outputs get.
func TestNewRun_NormalisesAbsentGitRefs(t *testing.T) {
	run, err := domain.NewRun(domain.RunSpec{
		ID:         "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Tool:       "mario transcribe",
		Invocation: domain.Invocation{Summary: "mario transcribe ./meeting.m4a"},
		StartedAt:  time.Date(2026, 8, 21, 9, 0, 0, 0, time.UTC),
		FinishedAt: time.Date(2026, 8, 21, 9, 30, 0, 0, time.UTC),
		Status:     domain.RunStatusCompleted,
	})
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}
	if run.GitRefs == nil {
		t.Error("GitRefs = nil, want an empty, non-nil slice")
	}
}

// An origin the run envelope has no enum value for is refused where the record
// is built, not where it is serialised: a run whose work is done and whose
// record cannot be written has lost the only evidence the work happened.
func TestNewRun_RefusesAnOriginTheEnvelopeCouldNotHold(t *testing.T) {
	for _, origin := range []string{"", domain.ArtifactOriginPlainMedia, domain.ArtifactOriginSlackHuddle, domain.ArtifactOriginUnknown} {
		spec := validSpec(t)
		ref := completeRef()
		ref.Origin = origin
		spec.Inputs = []domain.ArtifactRef{ref}
		if _, err := domain.NewRun(spec); err != nil {
			t.Errorf("NewRun() with origin %q error = %v, want nil", origin, err)
		}
	}

	spec := validSpec(t)
	ref := completeRef()
	ref.Origin = "google-recorder"
	spec.Inputs = []domain.ArtifactRef{ref}
	if _, err := domain.NewRun(spec); err == nil {
		t.Error("NewRun() with an origin nothing produces error = nil, want a refusal")
	}
}

// A pass's trigger is kept, and a run with none reads as unknown — never as
// manual, which is a claim somebody typed it.
func TestNewRun_Trigger(t *testing.T) {
	spec := validSpec(t)
	spec.Trigger = domain.TriggerOnTask
	run, err := domain.NewRun(spec)
	if err != nil {
		t.Fatalf("NewRun() error = %v", err)
	}
	if run.Trigger != domain.TriggerOnTask {
		t.Errorf("Trigger = %q, want on-task", run.Trigger)
	}
	if got := domain.Trigger("").Word(); got != "unknown" {
		t.Errorf("empty trigger reads %q, want unknown", got)
	}

	spec.Trigger = "cron"
	if _, err := domain.NewRun(spec); err == nil {
		t.Error("NewRun() accepted a trigger the envelope cannot hold")
	}
}

// A session is a harness and an id or nothing: half of one names no session,
// and a harness the envelope does not enumerate would fail only after the
// work was done.
func TestNewRun_RefusesAHalfOrUnknownSession(t *testing.T) {
	for name, session := range map[string]agentlog.Identity{
		"no id":           {Harness: agentlog.HarnessClaudeCode},
		"no harness":      {SessionID: "2b88b8fa-700e-43b0-846d-9be4e2afefd5"},
		"unknown harness": {Harness: "aider", SessionID: "2b88b8fa-700e-43b0-846d-9be4e2afefd5"},
	} {
		spec := validSpec(t)
		spec.Session = session
		if _, err := domain.NewRun(spec); err == nil {
			t.Errorf("%s: NewRun() accepted session %+v", name, session)
		}
	}
	spec := validSpec(t)
	spec.Session = agentlog.Identity{Harness: agentlog.HarnessCodex, SessionID: "019a-thread"}
	if run, err := domain.NewRun(spec); err != nil || run.Session != spec.Session {
		t.Fatalf("NewRun() = %+v, %v; want the session carried", run.Session, err)
	}
}

// A launch's facts name the agent that ran or are absent: a block naming no
// agent says "a launch" about nothing, which the envelope could not hold.
func TestNewRun_RefusesALaunchNamingNoAgent(t *testing.T) {
	spec := validSpec(t)
	spec.Launch = &domain.Launch{Credential: "mara"}
	if _, err := domain.NewRun(spec); err == nil {
		t.Error("NewRun() accepted a launch naming no agent")
	}
	spec.Launch = &domain.Launch{Agent: "claude", About: "work-orchestrator"}
	if run, err := domain.NewRun(spec); err != nil || *run.Launch != *spec.Launch {
		t.Fatalf("NewRun() = %+v, %v; want the launch carried", run.Launch, err)
	}
}
