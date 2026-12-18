package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// sweepRecordKey is where the hosted sweep leaves its last pass, replaced
// whole each time, for corpus-status to read. Neither the run log nor
// ingest_run answers it: a source not consulted, or failing before it
// records a run, leaves no run, and ingest_run is a log line serve cannot
// read. Its format is this file's and never a schema.
const sweepRecordKey = "index/sweep.json"

// recordSweep leaves record at sweepRecordKey. A record that could not be
// written is a warning and never the sweep failing: the captures are held.
func recordSweep(ctx context.Context, record corpusapp.SweepRecord) {
	data, err := dataStore()
	if err == nil {
		err = writeSweepRecord(ctx, data, record)
	}
	if err != nil {
		slog.WarnContext(ctx, "the sweep's record was not written", "err", err)
	}
}

func writeSweepRecord(ctx context.Context, data objectstore.Store, record corpusapp.SweepRecord) error {
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	held, err := data.Get(ctx, sweepRecordKey)
	switch {
	case errors.Is(err, objectstore.ErrNotFound):
		return data.Create(ctx, sweepRecordKey, bytes.NewReader(body))
	case err != nil:
		return err
	}
	return data.Replace(ctx, sweepRecordKey, body, held.Generation)
}

// sweepStatus is corpus-status's port: the record in data, and the meetings
// corpus gives the context's reader.
type sweepStatus struct {
	data   objectstore.Store
	corpus teamCorpus
}

func (s sweepStatus) SweepSources() []string {
	var names []string
	for _, src := range sweepSources() {
		names = append(names, src.verb)
	}
	return names
}

func (s sweepStatus) LastSweep(ctx context.Context) (corpusapp.SweepRecord, bool, error) {
	held, err := s.data.Get(ctx, sweepRecordKey)
	if errors.Is(err, objectstore.ErrNotFound) {
		return corpusapp.SweepRecord{}, false, nil
	}
	if err != nil {
		return corpusapp.SweepRecord{}, false, err
	}
	var record corpusapp.SweepRecord
	if err := json.Unmarshal(held.Data, &record); err != nil {
		return corpusapp.SweepRecord{}, false, err
	}
	return record, true, nil
}

// Meetings counts the reader's documents that are meetings, which alone
// carry Metadata.
func (s sweepStatus) Meetings(ctx context.Context) (int, error) {
	docs, err := s.corpus.documents(ctx)
	count := 0
	for _, doc := range docs {
		if doc.Metadata != nil {
			count++
		}
	}
	return count, err
}

// Outbox answers the search outbox's backlog from the request's projection,
// and false where none is configured.
func (s sweepStatus) Outbox(ctx context.Context) (corpusapp.OutboxBacklog, bool, error) {
	store, err := listingIn(ctx, false)
	if err != nil || store == nil {
		return corpusapp.OutboxBacklog{}, false, err
	}
	backlog, err := store.Outbox(ctx)
	return corpusapp.OutboxBacklog{Depth: backlog.Depth, Oldest: backlog.Oldest}, true, err
}
