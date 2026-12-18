// Package domain models a Run: what cappy capability executed, what it
// produced, and whether it succeeded. It has no notion of JSON, schemas, or
// the filesystem — internal/runlog/adapter/runstore maps this to and from the
// generated interchange type and writes it.
package domain

import (
	"errors"
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
)

// RunID identifies a Run. Stable per run; never reused. Conventionally a
// UUIDv7 (RFC 9562, see schemas/run-envelope.schema.json's uuidV7 def):
// minting is an app/adapter concern (it needs a clock and randomness),
// domain only validates that one was supplied.
type RunID string

// ArtifactRefID identifies one ArtifactRef record, distinct from the
// content-addressed hash it carries: the hash identifies the bytes, this
// identifies the reference so it stays stable even if the same content is
// referenced again elsewhere. Conventionally a UUIDv7, same reasoning as
// RunID.
type ArtifactRefID string

// IntakeRef points at the intake a Run was recorded for. It is deliberately
// its own type and not internal/intake/domain.IntakeID: contexts reference each
// other by identifier, never by importing one another's types, so this stays an
// opaque string runlog can carry, store and hand back without knowing anything
// about what an intake is. The composition root is what converts.
type IntakeRef string

// RunStatus is the outcome of a Run: it either finished or it did not.
//
// There was a third value, "partial", which nothing produced and nothing
// consumed — no capability could report one, and no reader branched on it. It
// is gone. What would bring it back is a capability that genuinely
// half-succeeds and can say which half; when one exists, it can be added
// alongside whatever describes the parts that did land, which is a decision
// this enum could not have made in advance.
type RunStatus string

const (
	RunStatusCompleted RunStatus = "completed"
	RunStatusFailed    RunStatus = "failed"
)

// Invocation is a redacted summary of what was invoked, never the raw argv.
type Invocation struct {
	Summary string
}

// Launch is what an agent launch was, as its launcher knew it: the facts the
// invocation summary spells for a person, carried as fields so no reader
// parses them back. Agent is required; every other field is empty where the
// launch had none.
type Launch struct {
	Agent      string
	About      string
	Credential string
	Quota      string
	Skipped    string
	TaskID     string
	// Owner is whose subscription the launch was billed to, a saved task's
	// owner; empty for none. Not Run.Member: that is who caused the run, and
	// a work-loop lane has an owner and no member.
	Owner string
}

// RunError describes why a Run did not complete cleanly.
type RunError struct {
	Code    string
	Message string
}

// ArtifactRef points at one artifact a Run read or produced. The same shape
// serves both directions: an input and an output differ only in which side of
// the run they sit on, and nothing about the bytes themselves changes.
type ArtifactRef struct {
	ID ArtifactRefID
	artifact.Ref

	// Origin is what produced the bytes, where whoever handed this ref over had
	// read them and could tell. MediaType says what the artifact is; Origin says
	// what made it, and the two answer different questions — every Slack huddle
	// transcript is text and almost no text is a huddle transcript.
	//
	// It is optional, and empty is a real state rather than a missing
	// measurement: most artifacts reach a run from a source that asserted a
	// media type and was never sniffed. ArtifactOriginUnknown is the other
	// thing — something looked and recognised nothing.
	//
	// A plain string carrying another context's vocabulary, for the usual
	// reason: internal/intake owns the detection and contexts reference each
	// other by value rather than by importing one another's types. The
	// enumeration below is this context's copy of the run envelope's, and
	// validateArtifactRef is what keeps a record out of the log that the
	// envelope could not hold.
	Origin string
}

// The artifact origins a Run may record. They are the run envelope's enum,
// spelled here because a record is built against this type and validated
// before anything serialises it — a value that only failed at the schema would
// fail after the work was done.
const (
	ArtifactOriginPlainMedia  = "plain-media"
	ArtifactOriginSlackHuddle = "slack-huddle"
	ArtifactOriginUnknown     = "unknown"
)

// Trigger is what started a work-loop pass: its clock, a saved task, the
// chain handing off, the rolling supervisor, or a person typing it. It is
// the run envelope's enum, spelled here as ArtifactOrigin's values are, and the
// work loop's vocabulary carried by value rather than imported.
//
// Empty is the only reading a record written before the field existed can
// have, and it is unknown — never manual: nothing was measured, and a pass the
// clock started is not one somebody typed.
type Trigger string

const (
	TriggerScheduled  Trigger = "scheduled"
	TriggerOnTask     Trigger = "on-task"
	TriggerChain      Trigger = "chain"
	TriggerSupervisor Trigger = "supervisor"
	TriggerManual     Trigger = "manual"
)

// Word is the trigger as a reader is told it, "unknown" where none was recorded.
func (t Trigger) Word() string {
	if t == "" {
		return "unknown"
	}
	return string(t)
}

func knownTrigger(t Trigger) bool {
	switch t {
	case "", TriggerScheduled, TriggerOnTask, TriggerChain, TriggerSupervisor, TriggerManual:
		return true
	default:
		return false
	}
}

// GitRef says where a run's work sat in version control: which working tree,
// which branch, which commit.
//
// A Run carries a slice of these rather than one, because one run spans
// repositories — an agent launched against a worktree can be asked about the
// project beside it, and a record able to name only one of them would have to
// choose which truth to keep. Today a launch contributes the one working tree
// it ran in, which is one element of a list rather than a different shape.
//
// Branch, Commit and PullRequest are all allowed to be empty, and each absence
// is a real state rather than a missing measurement: a worktree an agent was
// handed commonly sits on a detached HEAD, a repository initialised but never
// committed to has a HEAD that resolves to nothing, and most runs propose
// nothing at all. RepoPath is the one thing a ref cannot be without, since it
// is what the other three are about.
//
// PullRequest is what the run opened on this branch. It sits here rather than
// on the Run because what was opened is a fact about one repository, and a run
// spanning several would otherwise have to say which — the same reason the Run
// carries a list of these at all.
type GitRef struct {
	RepoPath    string
	Branch      string
	Commit      string
	PullRequest string
}

// Run is the runlog aggregate root. Runs are never edited in place: a run
// records what happened once, and stays that record.
//
// A Run is also one edge of the artifact graph: Inputs are the bytes
// it read, Outputs the bytes it wrote, and the content hashes on either side are
// the nodes. Artifacts deliberately do not carry their own ancestry — every
// derivation edge lives here, so there is one place to look and one place to
// keep correct. Traversal is the same predicate read in either direction: what
// produced these bytes is the run with that hash in Outputs, what came of them
// is the run with that hash in Inputs.
//
// Intake, when set, is what ties this run to the capture that occasioned it —
// the custody edge, not the data edge. A run may have one, both or neither.
//
// GitRefs is a list because one run spans repositories.
type Run struct {
	ID         RunID
	Tool       string
	Invocation Invocation
	StartedAt  time.Time
	FinishedAt time.Time
	Status     RunStatus
	Error      *RunError
	Inputs     []ArtifactRef
	Outputs    []ArtifactRef
	GitRefs    []GitRef
	Intake     *IntakeRef
	// Trigger is what started the run, set on a work-loop pass's and empty on
	// every other.
	Trigger Trigger
	// Session is the agent session the run launched, the shared kernel's
	// identity: the exact join to its transcript and to a held capture of it.
	// The zero value is none — a run that launched no session, a harness that
	// could not say which, or a record from before the field existed.
	Session agentlog.Identity
	// Launch is an agent launch's facts. nil is a run that launched nothing,
	// or a launch recorded before the field existed, whose facts are unknown
	// rather than read out of its summary.
	Launch *Launch
	// Member is the roster member who caused the run, as a saved task's
	// origin names them: set only where the worker's API or chat started it
	// for an identified caller. Empty is no member, never a guessed one.
	Member string
}

// HasInputHash reports whether one of the run's Inputs carries hash as its
// ContentHash — "did this run read these bytes". This is one half of the
// traversal predicate the graph needs: a reader answers "has this been
// transcribed" (or spoken, or anything else) by finding runs where this is
// true, then narrowing by Tool itself — the predicate stays generic over
// content rather than any one capability.
func (r Run) HasInputHash(hash string) bool {
	return refsContainHash(r.Inputs, hash)
}

// HasOutputHash reports whether one of the run's Outputs carries hash as its
// ContentHash — "did this run produce these bytes". The other half of the same
// predicate: a reader answers "where did this come from" by finding the run
// where this is true.
func (r Run) HasOutputHash(hash string) bool {
	return refsContainHash(r.Outputs, hash)
}

func refsContainHash(refs []ArtifactRef, hash string) bool {
	for _, ref := range refs {
		if ref.ContentHash == hash {
			return true
		}
	}
	return false
}

var (
	ErrMissingID           = errors.New("runlog: id is required")
	ErrMissingTool         = errors.New("runlog: tool is required")
	ErrMissingSummary      = errors.New("runlog: invocation summary is required")
	ErrFinishedBeforeStart = errors.New("runlog: finishedAt precedes startedAt")
	ErrEmptyIntakeRef      = errors.New("runlog: intake reference is present but empty")
	ErrMissingRepoPath     = errors.New("runlog: git ref has no repository path")
)

// RunSpec is what a caller supplies to NewRun. It is a struct rather than a
// parameter list because Inputs and Outputs are the same type sitting next to
// each other: positionally, swapping them compiles and silently reverses every
// edge in the graph. Named fields make that particular mistake unwriteable.
type RunSpec struct {
	ID         RunID
	Tool       string
	Invocation Invocation
	StartedAt  time.Time
	FinishedAt time.Time
	Status     RunStatus
	Error      *RunError
	Inputs     []ArtifactRef
	Outputs    []ArtifactRef
	GitRefs    []GitRef
	Intake     *IntakeRef
	Trigger    Trigger
	Session    agentlog.Identity
	Launch     *Launch
	Member     string
}

// NewRun builds a Run, enforcing the invariants the JSON Schema can only
// describe structurally: error presence must track status, and a run can't
// finish before it started.
func NewRun(spec RunSpec) (Run, error) {
	if err := spec.validate(); err != nil {
		return Run{}, err
	}
	return spec.build(), nil
}

// validate runs every check in a fixed order, so a spec broken in several
// ways always reports the same first defect.
func (spec RunSpec) validate() error {
	if err := spec.validateRequired(); err != nil {
		return err
	}
	// A present-but-empty reference is a caller bug, not "no intake": nil says
	// there was none. Left unchecked it would serialize an empty intakeId, which
	// the envelope's uuidV7 pattern rejects — a domain that let through something
	// the contract cannot represent.
	if spec.Intake != nil && *spec.Intake == "" {
		return ErrEmptyIntakeRef
	}
	if err := spec.validateOutcome(); err != nil {
		return err
	}
	if err := spec.validateArtifacts(); err != nil {
		return err
	}
	if err := spec.validateOrigin(); err != nil {
		return err
	}
	return spec.validateGitRefs()
}

func (spec RunSpec) validateRequired() error {
	if spec.ID == "" {
		return ErrMissingID
	}
	if spec.Tool == "" {
		return ErrMissingTool
	}
	if spec.Invocation.Summary == "" {
		return ErrMissingSummary
	}
	if spec.FinishedAt.Before(spec.StartedAt) {
		return ErrFinishedBeforeStart
	}
	return nil
}

// validateOutcome holds error presence to status: a completed run carries
// none, every other status carries one.
func (spec RunSpec) validateOutcome() error {
	if spec.Status == RunStatusCompleted && spec.Error != nil {
		return fmt.Errorf("runlog: completed run %q must not carry an error", spec.ID)
	}
	if spec.Status != RunStatusCompleted && spec.Error == nil {
		return fmt.Errorf("runlog: %s run %q must carry an error", spec.Status, spec.ID)
	}
	return nil
}

func (spec RunSpec) validateArtifacts() error {
	// Inputs are validated exactly as strictly as outputs. A half-described
	// input is worse than none: it would put an unresolvable node in the graph
	// and make a traversal that finds nothing indistinguishable from one whose
	// edge was never usable.
	for i, in := range spec.Inputs {
		if err := validateArtifactRef(in); err != nil {
			return fmt.Errorf("runlog: input %d: %w", i, err)
		}
	}
	for i, out := range spec.Outputs {
		if err := validateArtifactRef(out); err != nil {
			return fmt.Errorf("runlog: output %d: %w", i, err)
		}
	}
	return nil
}

// validateOrigin checks what started the run: its trigger, the agent session
// it ran in and the launch that asked for it.
func (spec RunSpec) validateOrigin() error {
	if !knownTrigger(spec.Trigger) {
		return fmt.Errorf("runlog: trigger %q is not one a run may record", spec.Trigger)
	}
	if spec.Session != (agentlog.Identity{}) && !knownSession(spec.Session) {
		return fmt.Errorf("runlog: session %+v is not one a run may record", spec.Session)
	}
	if spec.Launch != nil && spec.Launch.Agent == "" {
		return errors.New("runlog: launch names no agent")
	}
	return nil
}

// validateGitRefs rejects a ref with no path. It is the same defect as an
// empty intake reference: it says "a repository" while naming none, and the
// envelope's own minLength would reject it one layer later, where the caller
// has already been told the run was recorded.
func (spec RunSpec) validateGitRefs() error {
	for i, ref := range spec.GitRefs {
		if ref.RepoPath == "" {
			return fmt.Errorf("runlog: git ref %d: %w", i, ErrMissingRepoPath)
		}
	}
	return nil
}

// build assembles a Run from a validated spec.
func (spec RunSpec) build() Run {
	return Run{
		ID:         spec.ID,
		Tool:       spec.Tool,
		Invocation: spec.Invocation,
		StartedAt:  spec.StartedAt,
		FinishedAt: spec.FinishedAt,
		Status:     spec.Status,
		Error:      spec.Error,
		Inputs:     nonNil(spec.Inputs),
		Outputs:    nonNil(spec.Outputs),
		GitRefs:    nonNil(spec.GitRefs),
		Intake:     spec.Intake,
		Trigger:    spec.Trigger,
		Session:    spec.Session,
		Launch:     spec.Launch,
		Member:     spec.Member,
	}
}

// nonNil turns nil into an empty slice, so callers never have to distinguish
// nil from empty, and so the envelope's absent-means-empty reading has exactly
// one representation on this side of the boundary. Git refs are normalised for
// the same reason: "this run named no repository" is one fact, not two
// spellings of one.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// knownSession is a whole identity under a harness the run envelope
// enumerates: half of one names no session.
func knownSession(s agentlog.Identity) bool {
	return s.SessionID != "" && (s.Harness == agentlog.HarnessClaudeCode || s.Harness == agentlog.HarnessCodex)
}

func validateArtifactRef(ref ArtifactRef) error {
	switch {
	case ref.ID == "":
		return errors.New("id is required")
	case ref.Kind == "":
		return errors.New("kind is required")
	case ref.Location == "":
		return errors.New("location is required")
	case ref.ContentHash == "":
		return errors.New("contentHash is required")
	case ref.MediaType == "":
		return errors.New("mediaType is required")
	case !knownArtifactOrigin(ref.Origin):
		return fmt.Errorf("origin %q is not one of the origins a run may record", ref.Origin)
	default:
		return nil
	}
}

// knownArtifactOrigin accepts the empty string, which is the common case: a
// ref whose bytes nothing sniffed states no origin at all. With the enum in
// schemas/run-envelope.schema.json it refuses an origin nothing produces (a
// google-recorder, say) where the record is built rather than where it is
// serialised.
func knownArtifactOrigin(origin string) bool {
	switch origin {
	case "", ArtifactOriginPlainMedia, ArtifactOriginSlackHuddle, ArtifactOriginUnknown:
		return true
	default:
		return false
	}
}
