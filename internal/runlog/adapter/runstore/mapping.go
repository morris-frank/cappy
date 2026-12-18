// The mapping between internal/runlog/domain's Run and the generated
// schemas/run-envelope.schema.json interchange type this store writes.
// Nothing here carries business behavior; it only translates.

package runstore

import (
	"fmt"

	"github.com/morris-frank/cappy/internal/gen/contract/runenvelope"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

// schemaVersion is the run-envelope version this package writes. A record
// without one was written before the field existed, in the same shape, and is
// read as this version.
const schemaVersion = 1

// toEnvelope maps a domain Run to its generated interchange representation.
func toEnvelope(run domain.Run) runenvelope.RunEnvelope {
	version := schemaVersion
	env := runenvelope.RunEnvelope{
		SchemaVersion: &version,
		Id:            runenvelope.UuidV7(run.ID),
		Tool:          run.Tool,
		Invocation:    runenvelope.Invocation{Summary: run.Invocation.Summary},
		StartedAt:     run.StartedAt,
		FinishedAt:    run.FinishedAt,
		Status:        runenvelope.RunEnvelopeStatus(run.Status),
		Outputs:       refsToEnvelope(run.Outputs),
	}

	// Inputs is optional in the schema and left nil when there are none, so a
	// run that read nothing serializes exactly as it did before inputs existed, rather
	// than growing an empty array. Outputs is required and always emitted.
	if len(run.Inputs) > 0 {
		env.Inputs = refsToEnvelope(run.Inputs)
	}

	// Same reading, same reason: a run that named no repository keeps the shape
	// records had before git refs existed rather than growing an empty array.
	if len(run.GitRefs) > 0 {
		env.GitRefs = gitRefsToEnvelope(run.GitRefs)
	}

	if run.Error != nil {
		env.Error = &runenvelope.RunError{Code: run.Error.Code, Message: run.Error.Message}
	}
	// Absent rather than empty, as origin is: no key is "nothing recorded what
	// started this", which a reader says as unknown.
	if run.Trigger != "" {
		trigger := runenvelope.RunEnvelopeTrigger(run.Trigger)
		env.Trigger = &trigger
	}
	if run.Session != (agentlog.Identity{}) {
		env.Session = &runenvelope.Session{Harness: runenvelope.SessionHarness(run.Session.Harness), SessionId: run.Session.SessionID}
	}
	if run.Launch != nil {
		env.Launch = launchToEnvelope(*run.Launch)
	}
	env.Member = optional(run.Member)
	if run.Intake != nil {
		intakeID := runenvelope.UuidV7(*run.Intake)
		env.IntakeId = &intakeID
	}

	return env
}

// fromEnvelope maps a generated interchange record back to a domain Run,
// re-checking the invariants the JSON Schema can't express structurally
// (error-presence-tracks-status, finish-not-before-start).
func fromEnvelope(env runenvelope.RunEnvelope) (domain.Run, error) {
	if env.SchemaVersion != nil && *env.SchemaVersion != schemaVersion {
		return domain.Run{}, fmt.Errorf("runlog: envelope %q has schemaVersion %d, this cappy reads %d", env.Id, *env.SchemaVersion, schemaVersion)
	}

	status, err := statusFromEnvelope(env.Status)
	if err != nil {
		return domain.Run{}, err
	}

	var runErr *domain.RunError
	if env.Error != nil {
		runErr = &domain.RunError{Code: env.Error.Code, Message: env.Error.Message}
	}

	var intake *domain.IntakeRef
	if env.IntakeId != nil {
		ref := domain.IntakeRef(*env.IntakeId)
		intake = &ref
	}

	var trigger domain.Trigger
	if env.Trigger != nil {
		trigger = domain.Trigger(*env.Trigger)
	}

	// Absent on a record written before the field existed, which reads as no
	// session and never as one nobody could find.
	var session agentlog.Identity
	if env.Session != nil {
		session = agentlog.Identity{Harness: agentlog.Harness(env.Session.Harness), SessionID: env.Session.SessionId}
	}

	// Absent on a run that launched nothing and on a launch recorded before
	// the field existed, whose facts are unknown and never read from its
	// summary.
	var launch *domain.Launch
	if env.Launch != nil {
		launch = launchFromEnvelope(*env.Launch)
	}

	run, err := domain.NewRun(domain.RunSpec{
		ID:         domain.RunID(env.Id),
		Tool:       env.Tool,
		Invocation: domain.Invocation{Summary: env.Invocation.Summary},
		StartedAt:  env.StartedAt,
		FinishedAt: env.FinishedAt,
		Status:     status,
		Error:      runErr,
		// An absent inputs array and an empty one both arrive here as a nil
		// slice, which NewRun normalises: a record written before inputs existed is
		// indistinguishable from one whose run genuinely read nothing, and
		// nothing downstream has to tell them apart.
		Inputs:  refsFromEnvelope(env.Inputs),
		Outputs: refsFromEnvelope(env.Outputs),
		GitRefs: gitRefsFromEnvelope(env.GitRefs),
		Intake:  intake,
		Trigger: trigger,
		Session: session,
		Launch:  launch,
		// Absent on a record written before the field existed, which reads
		// as no member and never as a guessed one.
		Member: deref(env.Member),
	})
	if err != nil {
		return domain.Run{}, fmt.Errorf("runlog: envelope %q failed domain validation: %w", env.Id, err)
	}

	return run, nil
}

// launchToEnvelope and launchFromEnvelope keep each absent fact an absent
// key, as the git refs' optional fields do.
func launchToEnvelope(l domain.Launch) *runenvelope.Launch {
	return &runenvelope.Launch{
		Agent:      l.Agent,
		About:      optional(l.About),
		Credential: optional(l.Credential),
		Quota:      optional(l.Quota),
		Skipped:    optional(l.Skipped),
		TaskId:     optional(l.TaskID),
		Owner:      optional(l.Owner),
	}
}

func launchFromEnvelope(l runenvelope.Launch) *domain.Launch {
	return &domain.Launch{
		Agent:      l.Agent,
		About:      deref(l.About),
		Credential: deref(l.Credential),
		Quota:      deref(l.Quota),
		Skipped:    deref(l.Skipped),
		TaskID:     deref(l.TaskId),
		Owner:      deref(l.Owner),
	}
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// refsToEnvelope and refsFromEnvelope translate one side of the graph. Inputs
// and outputs are the same shape, so they share the conversion rather than
// having two copies that could drift into disagreeing about a field.
func refsToEnvelope(refs []domain.ArtifactRef) []runenvelope.ArtifactRef {
	out := make([]runenvelope.ArtifactRef, len(refs))
	for i, ref := range refs {
		out[i] = runenvelope.ArtifactRef{
			Id:          runenvelope.UuidV7(ref.ID),
			Kind:        ref.Kind,
			Location:    ref.Location,
			ContentHash: ref.ContentHash,
			MediaType:   ref.MediaType,
			Origin:      originToEnvelope(ref.Origin),
		}
	}
	return out
}

// originToEnvelope keeps the absence, exactly as the git refs' optional fields
// do: a ref nothing sniffed writes no key rather than an empty string, so the
// record distinguishes "nothing looked" from "something looked and could not
// tell".
func originToEnvelope(origin string) *runenvelope.ArtifactRefOrigin {
	if origin == "" {
		return nil
	}
	out := runenvelope.ArtifactRefOrigin(origin)
	return &out
}

func refsFromEnvelope(refs []runenvelope.ArtifactRef) []domain.ArtifactRef {
	out := make([]domain.ArtifactRef, len(refs))
	for i, ref := range refs {
		out[i] = domain.ArtifactRef{
			ID:     domain.ArtifactRefID(ref.Id),
			Ref:    artifact.Ref{Kind: ref.Kind, Location: ref.Location, ContentHash: ref.ContentHash, MediaType: ref.MediaType},
			Origin: originFromEnvelope(ref.Origin),
		}
	}
	return out
}

func originFromEnvelope(origin *runenvelope.ArtifactRefOrigin) string {
	if origin == nil {
		return ""
	}
	return string(*origin)
}

// gitRefsToEnvelope and gitRefsFromEnvelope translate the version-control side
// of a record. Branch, commit and pull request are pointers in the generated
// type because they are optional in the schema, and the translation keeps that
// distinction exactly: an empty string on this side becomes an absent key
// rather than an empty one, so "HEAD was detached" reads as an absence in the
// record too, as does "this run opened nothing".
func gitRefsToEnvelope(refs []domain.GitRef) []runenvelope.GitRef {
	out := make([]runenvelope.GitRef, len(refs))
	for i, ref := range refs {
		out[i] = runenvelope.GitRef{RepoPath: ref.RepoPath}
		if ref.Branch != "" {
			branch := ref.Branch
			out[i].Branch = &branch
		}
		if ref.Commit != "" {
			commit := ref.Commit
			out[i].Commit = &commit
		}
		if ref.PullRequest != "" {
			pull := ref.PullRequest
			out[i].PullRequest = &pull
		}
	}
	return out
}

func gitRefsFromEnvelope(refs []runenvelope.GitRef) []domain.GitRef {
	out := make([]domain.GitRef, len(refs))
	for i, ref := range refs {
		out[i] = domain.GitRef{RepoPath: ref.RepoPath}
		if ref.Branch != nil {
			out[i].Branch = *ref.Branch
		}
		if ref.Commit != nil {
			out[i].Commit = *ref.Commit
		}
		if ref.PullRequest != nil {
			out[i].PullRequest = *ref.PullRequest
		}
	}
	return out
}

func statusFromEnvelope(status runenvelope.RunEnvelopeStatus) (domain.RunStatus, error) {
	switch status {
	case runenvelope.RunEnvelopeStatusCompleted:
		return domain.RunStatusCompleted, nil
	case runenvelope.RunEnvelopeStatusFailed:
		return domain.RunStatusFailed, nil
	default:
		return "", fmt.Errorf("runlog: unknown run status %q", status)
	}
}
