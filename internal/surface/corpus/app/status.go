package app

import (
	"context"
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/platform/console"
)

// Status is what corpus-status reads: the hosted sweep's own record of its
// last pass, and the meetings the context's reader may read.
type Status interface {
	// SweepSources names every source the hosted sweep consults, in order,
	// so a source is drawn even where no record says what it came to.
	SweepSources() []string
	// LastSweep answers the newest pass the sweep recorded, and false where
	// none has.
	LastSweep(ctx context.Context) (SweepRecord, bool, error)
	// Meetings counts the meetings the context's reader may read.
	Meetings(ctx context.Context) (int, error)
	// Outbox answers the search outbox's backlog, and false where this
	// listener has no projection to hold one.
	Outbox(ctx context.Context) (OutboxBacklog, bool, error)
}

// OutboxBacklog is what the search outbox still owes the index: how many
// entries, and when the oldest was enqueued, zero where none is.
type OutboxBacklog struct {
	Depth  int
	Oldest time.Time
}

// SearchOutbox is OutboxBacklog as corpus-status draws it.
type SearchOutbox struct {
	Depth  int        `json:"depth"`
	Oldest *time.Time `json:"oldest"`
}

// SweepRecord is one finished sweep as it recorded itself.
type SweepRecord struct {
	StartedAt  time.Time     `json:"startedAt"`
	FinishedAt time.Time     `json:"finishedAt"`
	Sources    []SweptSource `json:"sources"`
}

// SweptSource is one source's outcome in a sweep: SweepOK, SweepFailed or
// SweepNotConsulted, its ingest_run event's words.
type SweptSource struct {
	Source  string `json:"source"`
	Outcome string `json:"outcome"`
}

// A swept source's outcomes, as the sweep records them.
const (
	SweepOK           = "ok"
	SweepFailed       = "failed"
	SweepNotConsulted = "not_consulted"
)

// A source's state, as corpus-status draws it: ok and failed as swept, off
// where the last sweep did not consult it, and unknown where no sweep was
// read. Never absent.
const (
	SourceOK      = "ok"
	SourceFailed  = "failed"
	SourceOff     = "off"
	SourceUnknown = "unknown"
)

// StatusResult is corpus-status's payload. Swept is false, and SweptAt and
// Meetings null, where they were not read: unknown, never zero.
type StatusResult struct {
	SchemaVersion int            `json:"schemaVersion"`
	Scope         string         `json:"scope"`
	Swept         bool           `json:"swept"`
	Reason        string         `json:"reason,omitempty"`
	SweptAt       *time.Time     `json:"sweptAt"`
	Sources       []SourceStatus `json:"sources"`
	Meetings      *int           `json:"meetings"`
	SearchOutbox  *SearchOutbox  `json:"searchOutbox"`
}

// SourceStatus is one source and its state.
type SourceStatus struct {
	Source string `json:"source"`
	State  string `json:"state"`
}

// WithStatus answers corpus-status from status; without it every reading is
// unknown.
func (a *Answers) WithStatus(status Status) *Answers {
	a.status = status
	return a
}

// Status answers corpus-status. A record that was not read is reported in
// the payload, not as a failed request, so a desk draws unknown rather than
// an error; a source the record does not name was not consulted by it.
func (a *Answers) Status(ctx context.Context, _ string) (console.Result, error) {
	result := StatusResult{SchemaVersion: resultVersion, Scope: scopeOf(ctx), Sources: []SourceStatus{}}
	if a.status == nil {
		result.Reason = "this listener reads no sweep record"
		return statusResult(result), nil
	}
	record, found, err := a.status.LastSweep(ctx)
	switch {
	case err != nil:
		result.Reason = "the sweep's record was not read"
	case !found:
		result.Reason = "no sweep has recorded itself"
	default:
		result.Swept, result.SweptAt = true, &record.FinishedAt
	}
	swept := map[string]string{}
	for _, src := range record.Sources {
		swept[src.Source] = sourceState(src.Outcome)
	}
	named := map[string]bool{}
	for _, name := range a.status.SweepSources() {
		named[name] = true
		state, ok := swept[name]
		switch {
		case !result.Swept:
			state = SourceUnknown
		case !ok:
			state = SourceOff
		}
		result.Sources = append(result.Sources, SourceStatus{Source: name, State: state})
	}
	for _, src := range record.Sources {
		if result.Swept && !named[src.Source] {
			result.Sources = append(result.Sources, SourceStatus{Source: src.Source, State: swept[src.Source]})
		}
	}
	if count, err := a.status.Meetings(ctx); err == nil {
		result.Meetings = &count
	}
	if backlog, held, err := a.status.Outbox(ctx); err == nil && held {
		result.SearchOutbox = &SearchOutbox{Depth: backlog.Depth}
		if !backlog.Oldest.IsZero() {
			result.SearchOutbox.Oldest = &backlog.Oldest
		}
	}
	return statusResult(result), nil
}

// sourceState is a recorded outcome as a state; one this reader does not
// know is unknown, never ok.
func sourceState(outcome string) string {
	switch outcome {
	case SweepOK:
		return SourceOK
	case SweepFailed:
		return SourceFailed
	case SweepNotConsulted:
		return SourceOff
	}
	return SourceUnknown
}

func statusResult(result StatusResult) console.Result {
	summary := "the last sweep is unknown"
	if result.SweptAt != nil {
		summary = "last swept " + result.SweptAt.UTC().Format(time.RFC3339)
	}
	if result.Meetings != nil {
		summary += fmt.Sprintf(", %d meetings in %s", *result.Meetings, result.Scope)
	}
	return console.Result{Operation: "corpus-status", Status: console.StatusOK, Summary: summary, Data: result}
}
