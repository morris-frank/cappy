// Package runstore implements internal/runlog/app.Writer and
// internal/runlog/app.Reader by storing each Run as a JSON file named after
// the run's own id, under a single store directory.
//
// It replaces the earlier sidecar adapter, which named records after the
// artifact they described. That made a run's identity a filename it did not
// own: a run that failed *before* producing its output still claimed the
// output's only record slot, so the successful retry — having already done and
// paid for the work — could not record itself at all. Keying by run id does not
// fix that case so much as remove it: a failed run and its retry were always
// two runs, and now they are two records.
//
// The reader half (ReadRun, ListRuns) closes the "reading the run store" open
// item: records had a home and a key, and until this, nothing read
// them back.
package runstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/morris-frank/cappy/internal/gen/contract/runenvelope"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

// ErrExists is returned when a record for this run id already exists. Unlike
// the sentinel it replaces, this is no longer something a routine retry
// provokes: run ids are minted per run and never reused, so a collision means
// either a repeated id or a store written by something other than cappy. Both
// are worth failing on rather than absorbing.
var ErrExists = errors.New("runstore: run file already exists")

const suffix = ".run.json"

// Dir is the key prefix every run is written under: on a data root
// directory, the directory a run recorded moves.
const Dir = "runs"

// Store persists and reads back runs through an object store, which is a
// directory locally and a bucket when cappy is hosted. The caller supplies it —
// choosing a backend is a composition-root concern, which keeps this adapter
// free of hidden filesystem assumptions.
type Store struct{ objects objectstore.Store }

func New(objects objectstore.Store) Store { return Store{objects: objects} }

// key is where one run's record lives.
func key(id domain.RunID) string { return path.Join(Dir, string(id)+suffix) }

// WriteRun marshals run via toEnvelope and publishes it as
// <root>/runs/<run-id>.run.json.
func (s Store) WriteRun(ctx context.Context, run domain.Run) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	env := toEnvelope(run)
	data, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return fmt.Errorf("runstore: marshal run %s: %w", run.ID, err)
	}

	// A record appears under its final name complete, or not at all, instead of
	// appearing empty and being filled in afterwards. A run id is minted per run
	// and never reused, so a name already taken means this run was recorded
	// twice.
	if err := s.objects.Create(ctx, key(run.ID), bytes.NewReader(data)); err != nil {
		if errors.Is(err, objectstore.ErrExists) {
			return fmt.Errorf("%w: %s", ErrExists, s.objects.Location(key(run.ID)))
		}
		return fmt.Errorf("runstore: write %s: %w", s.objects.Location(key(run.ID)), err)
	}

	return nil
}

// ReadRun reads and decodes the record for id. A missing record's error wraps
// both objectstore.ErrNotFound and os.ErrNotExist, so a caller can tell "never
// recorded" apart from a genuine I/O or decode failure without parsing a
// message — and callers written against the filesystem adapter this replaced
// keep working.
func (s Store) ReadRun(ctx context.Context, id domain.RunID) (domain.Run, error) {
	if err := ctx.Err(); err != nil {
		return domain.Run{}, err
	}

	object, err := s.objects.Get(ctx, key(id))
	if errors.Is(err, objectstore.ErrNotFound) {
		return domain.Run{}, fmt.Errorf("runstore: read run %s: %w: %w", id, err, os.ErrNotExist)
	}
	if err != nil {
		return domain.Run{}, fmt.Errorf("runstore: read run %s: %w", id, err)
	}
	return decodeRun(object.Data)
}

// ListRuns returns every run in the store. A store with no "runs" directory
// yet — nothing has ever been recorded — is an empty, valid answer, not an
// error.
//
// Runs come back sorted by RunID rather than by StartedAt: a RunID is a
// UUIDv7 (RFC 9562), whose leading bits encode a millisecond timestamp, so
// lexicographic string sort of the id already matches creation order (see
// internal/platform/idgen and schemas/run-envelope.schema.json's uuidV7 def).
// cmd/cappy-worker/runstore_test.go's readRuns helper relies on the same fact.
func (s Store) ListRuns(ctx context.Context) ([]domain.Run, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	keys, err := s.objects.List(ctx, Dir+"/")
	if err != nil {
		return nil, fmt.Errorf("runstore: list runs: %w", err)
	}

	runs := make([]domain.Run, 0, len(keys))
	for _, name := range keys {
		if !strings.HasSuffix(name, suffix) {
			continue
		}
		object, err := s.objects.Get(ctx, name)
		if err != nil {
			return nil, fmt.Errorf("runstore: read %s: %w", s.objects.Location(name), err)
		}
		run, err := decodeRun(object.Data)
		if err != nil {
			return nil, fmt.Errorf("runstore: decode %s: %w", s.objects.Location(name), err)
		}
		runs = append(runs, run)
	}

	sort.Slice(runs, func(i, j int) bool { return runs[i].ID < runs[j].ID })

	return runs, nil
}

// decodeRun is ReadRun and ListRuns' shared inverse of WriteRun's
// json.MarshalIndent(toEnvelope(run)): unmarshal the envelope, then
// hand it to fromEnvelope, which re-checks the invariants the schema
// can only describe structurally.
func decodeRun(data []byte) (domain.Run, error) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return domain.Run{}, fmt.Errorf("runstore: unmarshal run: %w", err)
	}
	return fromEnvelope(env)
}
