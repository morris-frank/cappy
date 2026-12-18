// Package overridestore keeps the operator's corrections to automatic meeting
// grouping: an append-only set of immutable records, one JSON file each, under
// <root>/meetings/overrides.
//
// Append-only rather than editable because an override is a judgement, and the
// question a judgement has to survive is "what did cappy believe when it
// published that note". An edited record cannot answer it. A change of mind is
// therefore a new record naming the one it supersedes, and nothing here ever
// deletes or rewrites.
//
// The record's on-disk shape is a hand-written struct rather than a generated
// contract, for the reason cmd/cappy-worker's result payload gives: a schema is what
// cappy owes a reader outside this binary, and the only reader of an override
// record is assembly. What an outside reader sees is the meeting document's
// overrides[], which is schema'd. A second reader — the index's override
// column, a DuckDB query — is what earns this one a schema.
//
// An override is an assertion, never an inference: a grouping a source or a
// person stated may be imported; one cappy derived from a shared date or a
// similar title may not, or the store stops being an audit trail and becomes a
// second grouping rule nobody reviews. Its one writer is meeting/app's
// Overrides, behind `cappy-corpus corpus override`.
package overridestore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// ErrExists refuses a second in-force record of one relation. Not a duplicate
// write — those are two records saying the same thing, which would then have to
// be revoked twice and would disagree the first time only one of them was.
var ErrExists = errors.New("overridestore: this relation is already overridden")

const (
	suffix = ".override.json"
	// overridesDir sits beside meetings/store, under
	// the data root locally and the bucket when hosted.
	overridesDir = "meetings/overrides"

	// schemaVersion versions the record on disk. A constant per release: one
	// build writes one shape, and a reader meeting a later one says so rather
	// than guessing which fields it understands.
	schemaVersion = 1
)

// record is one override as it is stored. It carries no hash of its own — a
// record cannot contain its own content hash, which is why the hash is the
// filename and is recomputed from the bytes on the way back in.
type record struct {
	SchemaVersion int      `json:"schemaVersion"`
	Kind          string   `json:"kind"`
	Anchors       []string `json:"anchors"`
	Date          string   `json:"date,omitempty"`
	// Time is omitted where empty, so every day-only record keeps its hash.
	Time       string    `json:"time,omitempty"`
	Reason     string    `json:"reason"`
	Revokes    string    `json:"revokes,omitempty"`
	RecordedAt time.Time `json:"recordedAt"`
	RunID      string    `json:"runId"`
	// AssertedBy is omitted where empty, so a record written before it
	// existed keeps its bytes and therefore its hash.
	AssertedBy string `json:"assertedBy,omitempty"`
}

// Store reads and appends overrides through an object store, which is a
// directory locally and a bucket when cappy is hosted.
type Store struct{ objects objectstore.Store }

func New(objects objectstore.Store) Store { return Store{objects: objects} }

// Result is where a record went and what it is called.
//
// It is also returned beside ErrExists, naming the record already in force
// rather than the one Put declined to write — because that is the record the
// caller now has to talk about, and the alternative was reading it back out of
// an error string. Path is empty on that path: the record's location is only
// derivable from its name, and decode deliberately trusts the bytes over the
// name, so a hand-renamed record would be given an address it is not at.
type Result struct {
	Hash string
	Path string
}

// Put validates and appends one override.
//
// It reads the store first, to refuse a relation already in force. That read
// and this write are not one atomic act, and deliberately so: making them one
// would need a lock over a store whose whole shape is append-only immutable
// objects. What a lost race produces is two in-force records asserting the same
// relation, which assembly applies exactly once — the same outcome, recorded
// twice. The check is there to keep an operator from accumulating beliefs they
// would then have to revoke one by one, not to defend an invariant.
func (s Store) Put(ctx context.Context, override domain.Override) (Result, error) {
	if err := override.Validate(); err != nil {
		return Result{}, err
	}

	existing, err := s.List(ctx)
	if err != nil {
		return Result{}, err
	}
	relation := override.Relation()
	for _, inForce := range domain.InForce(existing) {
		if inForce.Relation() == relation {
			return Result{Hash: inForce.Hash}, fmt.Errorf("%w: %s", ErrExists, inForce.Hash)
		}
	}

	data, err := json.MarshalIndent(toRecord(override), "", "  ")
	if err != nil {
		return Result{}, fmt.Errorf("overridestore: encode override: %w", err)
	}

	hash := contenthash.String(string(data))
	key := keyFor(hash)
	where := s.objects.Location(key)

	if err := s.objects.Create(ctx, key, bytes.NewReader(data)); err != nil {
		// Byte-identical records are the same record: the name is the bytes,
		// so there is nothing to reconcile and nothing was lost. Reachable
		// only if two writes agree down to the recorded instant, which the
		// relation check above has already made all but impossible.
		if errors.Is(err, objectstore.ErrExists) {
			return Result{Hash: hash, Path: where}, nil
		}
		return Result{}, fmt.Errorf("overridestore: write %s: %w", where, err)
	}
	return Result{Hash: hash, Path: where}, nil
}

// List returns every recorded override, revoked ones included, sorted by hash.
//
// Revoked records come back because revocation is a rule over the whole set
// (domain.InForce) rather than a property of one file: a caller that wants the
// current belief folds them, and a caller reconstructing what cappy believed at
// some past moment needs the ones that are no longer true.
func (s Store) List(ctx context.Context) ([]domain.Override, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	keys, err := s.objects.List(ctx, overridesDir+"/")
	if err != nil {
		return nil, fmt.Errorf("overridestore: list overrides: %w", err)
	}

	overrides := make([]domain.Override, 0, len(keys))
	for _, name := range keys {
		if !strings.HasSuffix(name, suffix) {
			continue
		}
		override, err := s.Read(ctx, name)
		if err != nil {
			return nil, err
		}
		overrides = append(overrides, override)
	}

	// Sorted by the hash rather than by the recorded instant: the hash is the
	// identity, two records written in the same millisecond still need an
	// order, and assembly's output must not depend on a clock.
	sort.Slice(overrides, func(i, j int) bool { return overrides[i].Hash < overrides[j].Hash })
	return overrides, nil
}

// Read is the record named name, as Names lists it. A name holds one record
// for good, nothing here rewriting one, so a reader may keep what it read.
func (s Store) Read(ctx context.Context, name string) (domain.Override, error) {
	object, err := s.objects.Get(ctx, name)
	if err != nil {
		return domain.Override{}, fmt.Errorf("overridestore: read %s: %w", s.objects.Location(name), err)
	}
	override, err := decode(object.Data)
	if err != nil {
		return domain.Override{}, fmt.Errorf("overridestore: decode %s: %w", s.objects.Location(name), err)
	}
	return override, nil
}

// Name is the name Put gives the record hashed hash.
func Name(hash string) string { return keyFor(hash) }

// Names is every record's name, read in one listing: a record is named by
// its hash, so the names change exactly when the records do.
func (s Store) Names(ctx context.Context) ([]string, error) {
	keys, err := s.objects.List(ctx, overridesDir+"/")
	if err != nil {
		return nil, fmt.Errorf("overridestore: list overrides: %w", err)
	}
	keys = slices.DeleteFunc(keys, func(key string) bool { return !strings.HasSuffix(key, suffix) })
	sort.Strings(keys)
	return keys, nil
}

// Digests is every record by its hash with the digest the listing reports
// for it, in one listing: no record is read.
func (s Store) Digests(ctx context.Context) (map[string]string, error) {
	listed, err := s.objects.Digests(ctx, overridesDir+"/")
	if err != nil {
		return nil, fmt.Errorf("overridestore: list overrides: %w", err)
	}
	out := make(map[string]string, len(listed))
	for key, digest := range listed {
		if strings.HasSuffix(key, suffix) {
			out["sha256:"+strings.TrimSuffix(path.Base(key), suffix)] = string(digest)
		}
	}
	return out, nil
}

func keyFor(hash string) string {
	return path.Join(overridesDir, strings.TrimPrefix(hash, "sha256:")+suffix)
}

func toRecord(override domain.Override) record {
	return record{
		SchemaVersion: schemaVersion,
		Kind:          string(override.Kind),
		Anchors:       override.Anchors,
		Date:          override.Date,
		Time:          override.Time,
		Reason:        override.Reason,
		Revokes:       override.Revokes,
		RecordedAt:    override.RecordedAt,
		RunID:         override.RunID,
		AssertedBy:    override.AssertedBy,
	}
}

// decode reads one record back and re-derives its hash from the bytes it was
// read from, rather than from the name it was found under. The name is a
// convenience; the bytes are the identity, and a record renamed by hand should
// still be the override it says it is.
func decode(data []byte) (domain.Override, error) {
	var stored record
	if err := json.Unmarshal(data, &stored); err != nil {
		return domain.Override{}, fmt.Errorf("overridestore: unmarshal override: %w", err)
	}
	if stored.SchemaVersion != schemaVersion {
		return domain.Override{}, fmt.Errorf(
			"overridestore: record schema version %d, this build reads %d",
			stored.SchemaVersion, schemaVersion)
	}

	override := domain.Override{
		Hash:       contenthash.String(string(data)),
		Kind:       domain.OverrideKind(stored.Kind),
		Anchors:    stored.Anchors,
		Date:       stored.Date,
		Time:       stored.Time,
		Reason:     stored.Reason,
		Revokes:    stored.Revokes,
		RecordedAt: stored.RecordedAt,
		RunID:      stored.RunID,
		AssertedBy: stored.AssertedBy,
	}
	// Re-checked on the way in, not only on the way out. A record that fails
	// the rules got there by something other than Put, and assembly reading it
	// as valid is how one hand-edited file would come to regroup a quarter of
	// meetings.
	if err := override.Validate(); err != nil {
		return domain.Override{}, err
	}
	return override, nil
}
