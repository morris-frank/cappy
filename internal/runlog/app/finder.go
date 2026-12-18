package app

import (
	"context"
	"fmt"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

// Reader lists every run in the store. Implemented by
// internal/runlog/adapter/runstore, whose Store type owns both directions of
// I/O the run log needs (storing a run under its own id made records
// addressable; this is what reads them back).
type Reader interface {
	ListRuns(ctx context.Context) ([]domain.Run, error)
}

// Finder answers the two graph questions the run log exists for, given a content
// hash: "has this been [transcribed / spoken / anything else]" and "where did
// this come from". Both are the same shape — find every run whose Inputs (or
// Outputs) reference the hash — so Finder stays generic over content rather
// than any one tool; filtering the result by Run.Tool is the caller's job.
//
// Both questions are answered by one linear scan over every run in the store.
// ListRuns already returns the whole dataset a personal toolbox has, so a scan
// is honestly all this needs today: the
// store is append-only JSON, which is the input an index would be built from,
// not a signal that one is needed yet. If store size ever makes that scan slow,
// this is the one place that changes.
type Finder struct {
	reader Reader
}

// NewFinder builds a Finder over reader.
func NewFinder(reader Reader) *Finder {
	return &Finder{reader: reader}
}

// FindConsumers returns every run whose Inputs reference hash, in store order
// (chronological, since ListRuns returns runs sorted by RunID and a RunID is a
// UUIDv7). "Has this been transcribed" is FindConsumers narrowed to runs whose
// Tool is "mario transcribe"; the narrowing is deliberately not done here so
// the same method answers every question of that shape.
func (f *Finder) FindConsumers(ctx context.Context, hash string) ([]domain.Run, error) {
	runs, err := f.reader.ListRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("runlog: list runs: %w", err)
	}

	var consumers []domain.Run
	for _, run := range runs {
		if run.HasInputHash(hash) {
			consumers = append(consumers, run)
		}
	}
	return consumers, nil
}

// ConsumedBy reports whether some run by tool read the artifact at location
// whose bytes hash to hash — "is this file's work already over".
//
// It is FindConsumers narrowed twice, and it returns a decision rather than the
// runs because that is what its callers do with it: an agent launch records the
// task file it was handed as an input, and the queue asks this to tell a task
// still in flight from one whose outcome is already on disk. Both narrowings
// are needed. Tool alone would answer for any capability that happened to read
// the same bytes; hash alone would answer yes for a second task whose prompt
// is byte-identical to a finished one's, which is not a rare shape at all —
// "run the tests" is the same bytes every time.
//
// Location is compared exactly. A store whose records were written under a
// different data root therefore answers "not recorded", which leaves a finished
// task reading as in flight: visible and repairable, rather than a claim
// silently dropped.
func (f *Finder) ConsumedBy(ctx context.Context, tool, location, hash string) (bool, error) {
	runs, err := f.reader.ListRuns(ctx)
	if err != nil {
		return false, fmt.Errorf("runlog: list runs: %w", err)
	}

	for _, run := range runs {
		if run.Tool != tool {
			continue
		}
		for _, in := range run.Inputs {
			if in.Location == location && in.ContentHash == hash {
				return true, nil
			}
		}
	}
	return false, nil
}

// FindProducers returns every run whose Outputs reference hash — "where did
// this come from". It returns a slice rather than a single run because nothing
// in the domain enforces that exactly one run ever claims a given hash as an
// output; if that invariant is wanted later, this is where it gets checked,
// not assumed by the return type today. In the common case it holds zero runs
// (the hash was never produced by cappy — an ingested recording, say, which
// only ever appears as an Input) or exactly one.
func (f *Finder) FindProducers(ctx context.Context, hash string) ([]domain.Run, error) {
	runs, err := f.reader.ListRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("runlog: list runs: %w", err)
	}

	var producers []domain.Run
	for _, run := range runs {
		if run.HasOutputHash(hash) {
			producers = append(producers, run)
		}
	}
	return producers, nil
}

// LaunchedSessions is every agent session a run recorded launching, in store
// order, once each: the join a session's projection reads to say cappy
// started it. A run that recorded none — a launch whose harness could not say
// which, or one from before the field existed — names nothing, never a guess.
func (f *Finder) LaunchedSessions(ctx context.Context) ([]agentlog.Identity, error) {
	runs, err := f.reader.ListRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("runlog: list runs: %w", err)
	}
	seen := map[agentlog.Identity]bool{}
	var out []agentlog.Identity
	for _, run := range runs {
		if run.Session == (agentlog.Identity{}) || seen[run.Session] {
			continue
		}
		seen[run.Session] = true
		out = append(out, run.Session)
	}
	return out, nil
}
