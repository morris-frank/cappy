// Package artifactstore keeps captured bytes in cappy's custody, immutably.
//
// Committed bytes are never mutated in place. A re-fetch whose
// bytes are byte-identical is a silent no-op; a re-fetch whose bytes differ
// either keeps what is already stored or publishes the new bytes alongside it
// under a content-derived name — and, absent an explicit choice, refuses to
// pick one on the operator's behalf.
//
// Bytes and their sidecar are published together or not at all, so the store
// never holds an artifact nothing describes, or a description of bytes that are
// not there.
//
// Put never rewrites what it holds: identical bytes re-read the sidecar, and
// changed bytes are a new capture, with objectstore's create refusing an
// existing object behind it. That is Put's rule, not custody's: a capture
// damaged on the way in — a sidecar missing the title and roster its source
// had — is corrected in place by the operator and its meeting re-assembled.
// Derived artifacts, LLM output, review state and publications are
// projections and may be regenerated freely.
//
// Six exceptions. The sixth is RemoveSupersededJamie: a Jamie meeting a
// reader fetches again keeps Jamie's current answer alone (jamie.go). The
// fifth is RemoveSupersededSession: an agent session
// keeps its latest capture alone (sessions.go). The fourth is Purge: what an operator removed on purpose,
// blocked first so no source stores it again, and so destroying it. The first two each remove a capture whose identical bytes
// stay held, so neither destroys evidence. A OneDrive capture whose bytes a Teams capture
// already holds, by RemoveDriveTwin, the operator's answer of 2026-09-25: the
// drive copy and never the Teams one, because only the Teams route records who
// met and when. And a Teams capture whose bytes another Teams capture holds
// under another locator, by RemoveTeamsDuplicate: every one but the kept. The
// third does destroy what it removes, because it was never evidence of an
// item: a Zotero annotation, captured as an item before the capture knew to
// skip one, by RemoveZoteroAnnotation — the mirror holds one capture per
// top-level Zotero item, and an annotation is part of one.
package artifactstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/gen/contract/intakesidecar"
	"github.com/morris-frank/cappy/internal/intake/contract"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/quickxor"
)

// ErrChanged reports that the stored bytes for a locator differ from the ones
// just fetched, and the caller expressed no preference about that.
//
// It is deliberately an error rather than a default: choosing for the operator
// means either discarding a corrected transcript or silently doubling an
// artifact, and both are worse than stopping. cmd/cappy-worker maps it to exit 4.
var ErrChanged = errors.New("artifactstore: stored bytes differ from the fetched bytes")

// OnChanged is what to do when a locator's bytes have changed. There are
// exactly two outcomes, and nothing else. Every adapter implements this one.
type OnChanged string

const (
	// OnChangedFail refuses, returning ErrChanged. The default: an unattended
	// run that meets changed bytes should stop and say so.
	OnChangedFail OnChanged = ""
	// OnChangedSkip keeps what is already stored and reports the skip.
	OnChangedSkip OnChanged = "skip"
	// OnChangedCapture publishes the new bytes beside the old ones under a
	// content-derived name. Nothing is overwritten either way.
	OnChangedCapture OnChanged = "capture"
)

// Outcome is what a Put actually did.
type Outcome string

const (
	OutcomeCreated    Outcome = "created"
	OutcomeUnchanged  Outcome = "unchanged"
	OutcomeSkipped    Outcome = "skipped"
	OutcomeCaptureNew Outcome = "captured-new"
)

const (
	intakeDir     = "intake"
	sidecarSuffix = ".intake.json"
	sessionSuffix = ".session.json"
	// proposalSuffix is what a model inferred about a capture and what the
	// operator confirmed of it, beside the sidecar and never in it.
	proposalSuffix = ".proposal.json"

	// locatorDigestLen is how much of the locator's own hash is appended to its
	// sanitized form. Sanitizing is lossy — Graph artifact ids carry characters
	// a filename cannot — so two distinct locators can sanitize to one name, and
	// two artifacts sharing a name would make one of them look like a changed
	// version of the other. The digest makes the projection injective again.
	locatorDigestLen = 16
)

// Store holds captured artifacts under root, which is the cappy data root.
type Store struct {
	Reader
	objects objectstore.Store
	blocks  *blocks
}

// New returns a Store over an object store — a directory locally, a bucket when
// cappy is hosted. Choosing the backend is the composition root's job, which
// keeps this adapter free of hidden filesystem assumptions. pepper tests the
// store's blocklist (Blocked); empty, a store holding entries refuses every Put.
func New(objects objectstore.Store, pepper []byte) Store {
	return Store{Reader: Reader{reads: objects}, objects: objects, blocks: &blocks{pepper: pepper}}
}

// Reader is the read half of Store, over a store it cannot write to.
type Reader struct{ reads objectstore.Reader }

// NewReader returns a Reader, for a caller whose custody must stay untouched.
func NewReader(objects objectstore.Reader) Reader { return Reader{reads: objects} }

// Request is one artifact to take custody of.
type Request struct {
	IntakeID     domain.IntakeID
	RunID        domain.RunRef
	Source       domain.Source
	ArtifactKind string
	MediaType    string
	CapturedAt   time.Time
	Association  domain.Association
	Body         io.Reader
	OnChanged    OnChanged
	// QuickXorHash is the source's own statement of the bytes' QuickXorHash —
	// Graph's, for a drive item — recorded as stated.
	QuickXorHash string
	// MeasureQuickXorHash asks the store to compute one over the bytes instead,
	// for a source that states none but whose bytes a drive may hold again.
	MeasureQuickXorHash bool
	// AgentSession is an agent session's own sidecar
	// (schemas/agent-session-sidecar.schema.json), written at
	// AgentSessionKey beside the bytes and before the intake sidecar, so a
	// session held is never one nothing says was redacted.
	AgentSession []byte
}

// Result is what the store did and what it now holds.
type Result struct {
	Intake  domain.Intake
	Outcome Outcome
	// Path is where the bytes live. On an unchanged or skipped Put it is the
	// path of what was already stored, not of what was fetched.
	Path string
	// Key is the same bytes as the store addresses them, which is what Read
	// takes. Path is for a record and for a human to read; only this reaches the
	// backend, and hosted the two are not interchangeable.
	Key string
}

// Put takes custody of req.Body's bytes.
//
// The bytes are streamed to a staging file and hashed on the way past, because
// the decision this method makes depends on the hash and a Teams recording is
// too large to hold in memory while deciding.
func (s Store) Put(ctx context.Context, req Request) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	if blocked, err := s.Blocked(ctx, req.Source); err != nil || blocked {
		if err == nil {
			err = fmt.Errorf("%w: %s", ErrBlocked, req.Source.Kind)
		}
		return Result{}, err
	}

	staged, sum, quickXor, err := stage(req)
	if err != nil {
		return Result{}, err
	}
	defer staged.discard()

	key, stored, settled, err := s.aim(ctx, req, sum)
	switch {
	case err != nil:
		return Result{}, err
	case settled != "":
		return s.result(*stored, key, settled)
	}

	// The bytes go first, and where they land is not always where they were
	// aimed: a name already taken sends them to the content-addressed one.
	// Building the record before knowing that would record a location the
	// artifact is not at.
	key, raced, err := s.putBytes(ctx, key, staged, sum)
	if err != nil {
		return Result{}, err
	}
	if raced {
		// Another run stored these exact bytes between this one's look and its
		// write. Converging on its sidecar keeps one capture record for one
		// artifact, which is what identical bytes get.
		return s.reread(ctx, key, OutcomeUnchanged)
	}

	intake, already, err := s.record(ctx, req, key, sum, quickXor)
	if err != nil {
		return Result{}, err
	}
	if already {
		// These exact bytes were already here, complete. Re-reading the sidecar
		// beside them keeps the original capture's id and time — the record of
		// when cappy actually took custody — and makes a repeated capture of
		// the same changed bytes converge instead of accumulating.
		return s.reread(ctx, key, OutcomeUnchanged)
	}

	outcome := OutcomeCreated
	if req.OnChangedCapture() && stored != nil {
		outcome = OutcomeCaptureNew
	}
	return Result{Intake: intake, Outcome: outcome, Path: s.objects.Location(key), Key: key}, nil
}

// stage streams req.Body to a staging file, reporting its content hash and the
// QuickXorHash to record: the stated one, or one measured on the way past.
//
// Staged locally whatever the backend is, because the key depends on the hash
// and the hash is only known once the bytes have all gone past. A recording is
// hundreds of megabytes, so it cannot be held in memory to defer that decision.
func stage(req Request) (*stagedBody, string, string, error) {
	quickXor := req.QuickXorHash
	body := req.Body
	var measured *quickxor.Hasher
	if req.MeasureQuickXorHash && body != nil {
		measured = quickxor.New()
		body = io.TeeReader(body, measured)
	}
	staged, sum, err := stageAndHash(body)
	if err != nil {
		return nil, "", "", err
	}
	if measured != nil {
		quickXor = measured.Sum()
	}
	return staged, sum, quickXor, nil
}

// aim decides where bytes hashing to sum should go, against the sidecar
// already held for req's locator, which it returns. A non-empty Outcome means
// the store already settles it — what is held is the answer, and nothing is
// written.
func (s Store) aim(ctx context.Context, req Request, sum string) (string, *intakesidecar.IntakeSidecar, Outcome, error) {
	key := path.Join(intakeDir, string(req.Source.Kind), s.name(req))

	stored, err := s.readSidecar(ctx, key)
	switch {
	case err != nil:
		return "", nil, "", err

	case stored == nil:
		// Nothing here yet: the ordinary first capture.
		return key, nil, "", nil

	case stored.Artifact.ContentHash == sum:
		// Identical bytes are the same object, always. Re-reading
		// the sidecar rather than rewriting it keeps the original capture's id
		// and time, which is the record of when cappy actually took custody.
		return key, stored, OutcomeUnchanged, nil

	case req.OnChanged == OnChangedSkip:
		return key, stored, OutcomeSkipped, nil

	case req.OnChangedCapture():
		// Content-derived, so the same changed bytes fetched twice land on one
		// name rather than accumulating copies.
		return contentKey(key, sum), stored, "", nil

	default:
		return "", nil, "", fmt.Errorf("%w: %s", ErrChanged, req.Source.Locator)
	}
}

// record describes the bytes now at key, writing an agent session's own
// sidecar first and the intake sidecar that makes them a capture last, and
// reports whether that intake sidecar was already there.
func (s Store) record(ctx context.Context, req Request, key, sum, quickXor string) (domain.Intake, bool, error) {
	intake, err := domain.NewIntake(
		req.IntakeID,
		req.Source,
		req.CapturedAt,
		domain.CapturedArtifact{
			Ref:          artifact.Ref{Kind: req.ArtifactKind, Location: s.objects.Location(key), ContentHash: sum, MediaType: req.MediaType},
			QuickXorHash: quickXor,
		},
		req.Association,
	)
	if err != nil {
		return domain.Intake{}, false, err
	}

	if req.AgentSession != nil {
		// Already there is an interrupted run's, beside these same bytes.
		err := s.objects.Create(ctx, AgentSessionKey(key), bytes.NewReader(req.AgentSession))
		if err != nil && !errors.Is(err, objectstore.ErrExists) {
			return domain.Intake{}, false, fmt.Errorf("artifactstore: write agent-session sidecar for %s: %w", s.objects.Location(key), err)
		}
	}

	sidecar, err := json.MarshalIndent(contract.ToSidecar(intake, req.RunID), "", "  ")
	if err != nil {
		return domain.Intake{}, false, fmt.Errorf("artifactstore: marshal sidecar for %s: %w", key, err)
	}

	already, err := s.putSidecar(ctx, key, sidecar)
	if err != nil {
		return domain.Intake{}, false, err
	}
	return intake, already, nil
}

// Held reports what this store already holds for req's locator, without needing
// the bytes.
//
// It answers what Put answers as a side effect, for the one situation Put
// cannot: a re-read of an archive documented as frozen and demonstrably not.
// The legacy archive has lost 47 of the 425 files its own group records reference — every
// one a recording, every one already in cappy's custody from the first import —
// and Put must hash a body before it can look, so a missing file fails on
// custody the store already has.
//
// Locator and nothing else. Deliberately not "and the source's recorded hash
// matches": that hash cannot be checked against anything once the file is gone,
// and the legacy archive's records are not reliably right about it. What the store holds is
// what cappy hashed itself while taking custody, so the honest statement is
// "this locator has a capture" — and a caller that has a claim to compare
// should compare it and *say so*, not silently fail. There is no version of
// this that can verify absent bytes, and pretending otherwise would be a check
// in name only.
func (s Store) Held(ctx context.Context, req Request) (Result, bool, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, false, err
	}

	key := path.Join(intakeDir, string(req.Source.Kind), s.name(req))
	stored, err := s.readSidecar(ctx, key)
	if err != nil {
		return Result{}, false, err
	}
	if stored == nil {
		return Result{}, false, nil
	}

	result, err := s.result(*stored, key, OutcomeUnchanged)
	if err != nil {
		return Result{}, false, err
	}
	return result, true, nil
}

// Read returns a stored artifact's bytes.
//
// A transcript has to be read back before it can be parsed, and the only place
// it is is the backend it was written to. Reading it through the store rather
// than off a path is what makes that true of a bucket as well as a directory.
func (s Store) Read(ctx context.Context, key string) ([]byte, error) {
	object, err := s.objects.Get(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("artifactstore: read %s: %w", s.objects.Location(key), err)
	}
	return object.Data, nil
}

// putBytes writes the artifact, reporting the key it landed on and whether what
// was already there is these same bytes, completely stored.
//
// The bytes and the sidecar are separate objects and no object store can make
// them appear together, so the pair is ordered instead: bytes first, sidecar
// second, and a capture counts only once both exist. A run interrupted between
// them leaves bytes nobody refers to.
//
// A name found taken is therefore ambiguous, and only the sidecar beside it
// resolves which of the two it is. Reading it is worth a round trip, because the
// two answers could not be further apart:
//
//   - A sidecar holding this same hash means a concurrent run got here first and
//     finished. Converge on it. Overlapping refreshes are ordinary now that a
//     hosted run is scheduled, and two of them must not file two captures of one
//     artifact under two ids.
//   - No sidecar means an orphan, which is never adopted. What it holds is
//     unknown without downloading it — which for a recording is the thing this
//     package exists not to do — so writing a sidecar beside it would be
//     asserting a hash for bytes nobody checked.
//
// An orphan and a genuinely different hash both step over onto the
// content-addressed name, which is a name these exact bytes can always safely
// claim.
func (s Store) putBytes(ctx context.Context, key string, staged *stagedBody, sum string) (string, bool, error) {
	err := s.create(ctx, key, staged)
	if err == nil || !errors.Is(err, objectstore.ErrExists) {
		return key, false, err
	}

	stored, err := s.readSidecar(ctx, key)
	switch {
	case err != nil:
		return "", false, err
	case stored != nil && stored.Artifact.ContentHash == sum:
		return key, true, nil
	}

	content := contentKey(key, sum)
	if content == key {
		// Already the content-addressed name, so the orphan there is these bytes
		// — the name vouches for the hash — and completing the pair is the whole
		// repair. Falling through instead would reach the same outcome by
		// re-sending a recording to be told the name is taken, which is the one
		// cost this package is built to avoid.
		return key, false, nil
	}
	// Already there under the content name means these same bytes; identical
	// bytes are the same object, so there is nothing to write.
	if err := s.create(ctx, content, staged); err != nil && !errors.Is(err, objectstore.ErrExists) {
		return "", false, err
	}
	return content, false, nil
}

// create sends the staged bytes, rewinding them first because a write that lost
// a race has to send them a second time. ErrExists is passed through bare, for
// the caller to resolve; anything else is this package's failure to report.
func (s Store) create(ctx context.Context, key string, staged *stagedBody) error {
	body, err := staged.reader()
	if err != nil {
		return err
	}
	switch err := s.objects.Create(ctx, key, body); {
	case errors.Is(err, objectstore.ErrExists):
		return err
	case err != nil:
		return fmt.Errorf("artifactstore: write %s: %w", s.objects.Location(key), err)
	}
	return nil
}

// putSidecar completes the pair, reporting whether one was already there.
func (s Store) putSidecar(ctx context.Context, key string, sidecar []byte) (bool, error) {
	err := s.objects.Create(ctx, key+sidecarSuffix, bytes.NewReader(sidecar))
	switch {
	case errors.Is(err, objectstore.ErrExists):
		return true, nil
	case err != nil:
		return false, fmt.Errorf("artifactstore: write sidecar for %s: %w", s.objects.Location(key), err)
	}
	return false, nil
}

// RemoveDriveTwin removes the OneDrive capture at key, sidecar and bytes, and
// refuses a key of any other source: the immutability exception in the
// package doc, and only it. Whether the bytes really are a Teams capture's is
// intake/app's DriveTwins to decide; this is the line that holds the Teams
// side safe whatever a caller decided. Removal is removePair's.
func (s Store) RemoveDriveTwin(ctx context.Context, key string) error {
	if !strings.HasPrefix(key, path.Join(intakeDir, string(domain.SourceKindOneDrive))+"/") {
		return fmt.Errorf("artifactstore: %s is not a OneDrive capture, and only a drive twin is ever removed", key)
	}
	return s.removePair(ctx, key)
}

// SidecarKey is where the sidecar describing the artifact at key lives, for a
// caller copying custody object by object rather than taking it.
func SidecarKey(key string) string { return key + sidecarSuffix }

// AgentSessionKey is where the agent-session sidecar of the capture at key
// lives.
func AgentSessionKey(key string) string { return key + sessionSuffix }

// ProposalKey is where what was inferred about the capture at key lives:
// beside its sidecar, because the sidecar is custody's own words.
func ProposalKey(key string) string { return key + proposalSuffix }

// ChangedKey is contentKey, for a caller copying custody object by object
// whose key is held with other bytes.
func ChangedKey(key, sum string) string { return contentKey(key, sum) }

// contentKey is the name changed bytes take, so the same changed bytes fetched
// twice land on one name rather than accumulating copies.
func contentKey(key, sum string) string {
	suffix := "." + strings.TrimPrefix(sum, "sha256:")
	if strings.HasSuffix(key, suffix) {
		return key
	}
	return key + suffix
}

// OnChangedCapture reports whether this request asked for capture-as-new.
func (r Request) OnChangedCapture() bool { return r.OnChanged == OnChangedCapture }

// name projects a locator onto a filename. It is a projection and never an
// identity: the store may be renamed wholesale without anything losing meaning,
// because every fact about the bytes lives in the sidecar.
func (s Store) name(req Request) string {
	digest := strings.TrimPrefix(contenthash.String(req.Source.Locator), "sha256:")[:locatorDigestLen]
	return sanitize(req.Source.Locator) + "-" + digest + extensionFor(req.MediaType)
}

func sanitize(locator string) string {
	// A locator can be an absolute path or a Graph id; only its last segment is
	// worth keeping legible, and only the characters a filename can hold.
	base := filepath.Base(filepath.ToSlash(locator))
	base = strings.TrimSuffix(base, filepath.Ext(base))

	var out strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			out.WriteRune(r)
		default:
			out.WriteRune('-')
		}
	}

	trimmed := strings.Trim(out.String(), "-")
	if trimmed == "" {
		return "artifact"
	}
	if len(trimmed) > 48 {
		return trimmed[:48]
	}
	return trimmed
}

// extensionFor keeps the store browsable. The table is explicit rather than
// mime.ExtensionsByType, whose answer depends on the host's mime database.
func extensionFor(mediaType string) string {
	switch mediaType {
	case "text/vtt":
		return ".vtt"
	case "application/jsonl":
		return ".jsonl"
	case "video/mp4":
		return ".mp4"
	case "audio/mp4":
		return ".m4a"
	case "audio/wav":
		return ".wav"
	default:
		return ""
	}
}

// stagedBody is a fetched artifact held on local disk while its destination is
// decided. It is local even when the store is a bucket: the key depends on the
// hash, so the bytes have to be somewhere replayable before the first one can
// be uploaded.
type stagedBody struct{ file *os.File }

func stageAndHash(body io.Reader) (*stagedBody, string, error) {
	if body == nil {
		return nil, "", errors.New("artifactstore: no body to store")
	}

	file, err := os.CreateTemp("", "mario-intake-*")
	if err != nil {
		return nil, "", fmt.Errorf("artifactstore: stage: %w", err)
	}
	staged := &stagedBody{file: file}

	hasher := contenthash.NewHasher()
	if _, err := io.Copy(file, io.TeeReader(body, hasher)); err != nil {
		staged.discard()
		return nil, "", fmt.Errorf("artifactstore: stage: %w", err)
	}
	return staged, hasher.Sum(), nil
}

// reader rewinds the staged bytes so they can be sent again, which a write that
// lost a race has to do.
func (s *stagedBody) reader() (io.Reader, error) {
	if _, err := s.file.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("artifactstore: rewind staged bytes: %w", err)
	}
	return s.file, nil
}

func (s *stagedBody) discard() {
	name := s.file.Name()
	_ = s.file.Close()
	_ = os.Remove(name)
}

// readSidecar returns what the store already holds for path, or nil if it holds
// nothing. A sidecar that cannot be decoded is an error rather than a nil: the
// bytes beside it are then of unknown provenance, and treating that as "nothing
// stored" would overwrite them.
func (s Reader) readSidecar(ctx context.Context, key string) (*intakesidecar.IntakeSidecar, error) {
	object, err := s.reads.Get(ctx, key+sidecarSuffix)
	if err != nil {
		if errors.Is(err, objectstore.ErrNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("artifactstore: read sidecar for %s: %w", key, err)
	}

	var sidecar intakesidecar.IntakeSidecar
	if err := json.Unmarshal(object.Data, &sidecar); err != nil {
		return nil, fmt.Errorf("artifactstore: decode sidecar for %s: %w", key, err)
	}
	return &sidecar, nil
}

func (s Store) reread(ctx context.Context, key string, outcome Outcome) (Result, error) {
	sidecar, err := s.readSidecar(ctx, key)
	if err != nil {
		return Result{}, err
	}
	if sidecar == nil {
		return Result{}, fmt.Errorf("artifactstore: %s exists but has no sidecar", s.objects.Location(key))
	}
	return s.result(*sidecar, key, outcome)
}

func (s Store) result(sidecar intakesidecar.IntakeSidecar, key string, outcome Outcome) (Result, error) {
	where := s.objects.Location(key)
	intake, _, err := contract.FromSidecar(sidecar, where)
	if err != nil {
		return Result{}, err
	}
	return Result{Intake: intake, Outcome: outcome, Path: where, Key: key}, nil
}

// List names every artifact of one kind this store holds a sidecar for, by the
// key the bytes are at.
//
// The sidecars and not the bytes, which is the whole of the reading: the pair
// is written bytes-first, so an interrupted capture leaves an artifact nothing
// describes, and listing the bytes would put a row on a reader's screen for
// something cappy has no record of taking custody of. A sidecar exists only
// once its artifact does, so this direction can never name bytes that are not
// there.
//
// A kind that has never been captured is an empty list and not an error: a
// store nothing has swept into yet is the ordinary first run.
func (s Reader) List(ctx context.Context, kind domain.SourceKind) ([]string, error) {
	keys, err := s.reads.List(ctx, path.Join(intakeDir, string(kind))+"/")
	if err != nil {
		return nil, fmt.Errorf("artifactstore: list %s: %w", kind, err)
	}

	artifacts := make([]string, 0, len(keys))
	for _, key := range keys {
		if strings.HasSuffix(key, sidecarSuffix) {
			artifacts = append(artifacts, strings.TrimSuffix(key, sidecarSuffix))
		}
	}
	return artifacts, nil
}

// Proposed is the key of every capture of kind with a proposal recorded
// beside it, from the one listing List reads: a capture with none, which is
// most, costs no read.
func (s Reader) Proposed(ctx context.Context, kind domain.SourceKind) ([]string, error) {
	keys, err := s.reads.List(ctx, path.Join(intakeDir, string(kind))+"/")
	if err != nil {
		return nil, fmt.Errorf("artifactstore: list %s: %w", kind, err)
	}
	var proposed []string
	for _, key := range keys {
		if strings.HasSuffix(key, proposalSuffix) {
			proposed = append(proposed, strings.TrimSuffix(key, proposalSuffix))
		}
	}
	return proposed, nil
}

// Capture reads back what the store recorded about the artifact at key.
//
// It is the read half of Put and shares its decoding, so a capture is read
// back the way it was written rather than by a second opinion about the
// sidecar format. A key with no sidecar is an error and never a zero Intake: a
// caller given one could not tell "mario holds no record of this" from "the
// record says nothing".
func (s Reader) Capture(ctx context.Context, key string) (domain.Intake, error) {
	sidecar, err := s.readSidecar(ctx, key)
	if err != nil {
		return domain.Intake{}, err
	}
	if sidecar == nil {
		return domain.Intake{}, fmt.Errorf("artifactstore: %s has no sidecar", s.reads.Location(key))
	}

	intake, _, err := contract.FromSidecar(*sidecar, s.reads.Location(key))
	if err != nil {
		return domain.Intake{}, err
	}
	return intake, nil
}
