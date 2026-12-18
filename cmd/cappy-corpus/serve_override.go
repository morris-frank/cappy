package main

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// pageOverrides is the page's Overrides for a known reader: overrideWriter,
// so the record, its run and the rebuild are the verb's, and the record names
// the reader. Offered behind IAP alone, where a reader asserts only over
// captures of meetings the attendee rule grants them (mayAssert); never in
// the public scope, which knows nobody, nor under --operator, whose overrides
// are `cappy-corpus corpus override`'s.
type pageOverrides struct {
	port   overrideWriter
	corpus teamCorpus
}

func (o pageOverrides) InForce(ctx context.Context) ([]corpusapp.OverrideRecord, error) {
	ledger := meetingapp.OverrideLedger(overrideLedger{overridestore.New(o.port.data)})
	if o.port.held != nil {
		ledger = heldLedger{overrideLedger{overridestore.New(o.port.data)}, o.port.held, o.port.data}
	}
	entries, err := meetingapp.NewOverrides(ledger).InForce(ctx)
	records := make([]corpusapp.OverrideRecord, 0, len(entries))
	for _, entry := range entries {
		v := entry.Override
		records = append(records, corpusapp.OverrideRecord{Hash: v.Hash, AssertedBy: v.AssertedBy, OverrideAssertion: corpusapp.OverrideAssertion{
			Kind: string(v.Kind), Anchors: v.Anchors, Date: v.Date, Time: v.Time, Reason: v.Reason, Revokes: v.Revokes,
		}})
	}
	return records, err
}

// Assert refuses in words what the verb answers exit 2 or 5, and records the
// rest through overrideWriter.
func (o pageOverrides) Assert(ctx context.Context, a corpusapp.OverrideAssertion) (string, error) {
	assertion := meetingapp.Assertion{Kind: meetingdomain.OverrideKind(a.Kind), Anchors: a.Anchors, Date: a.Date, Time: a.Time, Reason: a.Reason, Revokes: a.Revokes}
	if assertion.Kind != meetingdomain.OverrideDate {
		assertion.Date, assertion.Time = "", ""
	}
	if assertion.Kind == meetingdomain.OverrideWithdraw {
		assertion.Anchors = nil
	}
	shape := meetingdomain.Override{Kind: assertion.Kind, Anchors: assertion.Anchors, Date: assertion.Date, Time: assertion.Time, Reason: assertion.Reason, Revokes: assertion.Revokes}
	if err := shape.Validate(); err != nil {
		return "", corpusapp.Refuse(err, "not recorded: "+strings.TrimPrefix(err.Error(), "meeting: "))
	}
	if may, err := o.mayAssert(ctx, assertion); err != nil || !may {
		return "", cmp.Or(err, corpusapp.Refuse(errOverrideUnreadable, "not recorded: it names a capture of a meeting you may not read"))
	}
	recorded, err := o.port.Assert(ctx, assertion)
	switch {
	case errors.Is(err, meetingapp.ErrOverrideRevokesUnknown):
		return "", corpusapp.Refuse(err, "not recorded: no override held by the hash it revokes")
	case errors.Is(err, meetingapp.ErrOverrideInForce),
		errors.Is(err, meetingapp.ErrOverrideRevoked),
		errors.Is(err, objectstore.ErrStale),
		errors.Is(err, objectstore.ErrExists):
		return "", corpusapp.Refuse(corpusapp.ErrOverrideConflict, "not recorded: "+strings.TrimPrefix(err.Error(), "meeting: "))
	case err != nil:
		return "", err
	}
	return "recorded " + a.Kind + " override " + recorded.Override.Hash + "; the meetings it touches are rebuilt", nil
}

// errOverrideUnreadable is an assertion naming a capture, its own or the
// revoked record's, of no meeting the reader may read.
var errOverrideUnreadable = errors.New("an override names a capture the reader may not read")

// mayAssert is whether the context's reader may read a meeting holding every
// capture assertion names, and every capture of the record it revokes: an
// override reshapes those meetings for all their readers. An excluded
// meeting counts, its exclude being what a revoke would undo.
func (o pageOverrides) mayAssert(ctx context.Context, assertion meetingapp.Assertion) (bool, error) {
	anchors := slices.Clone(assertion.Anchors)
	if assertion.Revokes != "" {
		held, err := o.port.writer().InForce(ctx)
		if err != nil {
			return false, err
		}
		for _, entry := range held {
			if entry.Override.Hash == assertion.Revokes {
				anchors = append(anchors, entry.Override.Anchors...)
			}
		}
	}
	rows, served, err := touchedMeetings(ctx, nil, anchors)
	if !served {
		rows, err = scannedMeetings(ctx, o.port.data)
	}
	if err != nil {
		return false, err
	}
	readable := map[string]bool{}
	for _, row := range rows {
		if o.corpus.mayReadMeeting(ctx, row.Meeting.Participants) {
			for _, part := range row.Meeting.Parts {
				readable[part.ContentHash] = true
			}
		}
	}
	for _, anchor := range anchors {
		if !readable[anchor] {
			return false, nil
		}
	}
	return true, nil
}

// scannedMeetings is touchedMeetings' off and shadow fallback: every
// meeting, excluded ones included, as Projector reads them.
func scannedMeetings(ctx context.Context, data objectstore.Store) ([]meetingdomain.IndexRow, error) {
	rows, _, err := meetingRowsIn(ctx, data, io.Discard, true)
	return rows, err
}

// heldLedger lists the records serve holds (vaultListings), as a refresh
// last listed them and this serve wrote them; Put is the store's.
type heldLedger struct {
	overrideLedger
	held *vaultListings
	data objectstore.Store
}

func (l heldLedger) List(ctx context.Context) ([]meetingdomain.Override, error) {
	return l.held.overrideRecords(ctx, l.data)
}

// overrideWriter is the use case `cappy-corpus corpus override` writes
// through, each record's run recorded as recordOverride records it and the
// meetings it touches rebuilt by rebuildAffected, the verb's own; via names
// the run summary's invocation. hosted is a writer behind IAP, which needs no
// vault: it publishes into one only where envVaultDir names it, as the page's
// transcript filing does. held, where set, is serve's copy of the records,
// the page's InForce read from it and each record written added to it.
type overrideWriter struct {
	data   objectstore.Store
	via    string
	hosted bool
	held   *vaultListings
}

func (o overrideWriter) writer() meetingapp.Overrides {
	return meetingapp.NewOverrides(overrideLedger{overridestore.New(o.data)})
}

func (o overrideWriter) InForce(ctx context.Context) ([]meetingapp.OverrideEntry, error) {
	return o.writer().InForce(ctx)
}

// Assert mints the run the record carries, writes it, rebuilds what it
// touches, and records the run last, failed or completed.
func (o overrideWriter) Assert(ctx context.Context, assertion meetingapp.Assertion) (meetingapp.Recorded, error) {
	vault, err := vaultRoot()
	if o.hosted {
		vault, err = os.Getenv(envVaultDir), nil
	}
	if err != nil {
		return meetingapp.Recorded{}, err
	}
	recorder, err := newRecorder()
	if err != nil {
		return meetingapp.Recorded{}, err
	}
	runID, err := recorder.NewRunID()
	if err != nil {
		return meetingapp.Recorded{}, err
	}
	assertion.RunID = string(runID)
	if reader, known := corpusapp.ReaderFrom(ctx); known {
		assertion.AssertedBy = reader
	}
	rec := runlogapp.Record{
		ID:                runID,
		Tool:              "mario override",
		InvocationSummary: o.via + " " + string(assertion.Kind),
		StartedAt:         time.Now().UTC(),
	}
	// The meetings an exclude hides lose their readers when it is recorded,
	// before the projection hears of it: marked open until it does.
	pending := projectionOpen(ctx, assertion.Anchors, "override")
	recorded, err := o.writer().Assert(ctx, assertion, rec.StartedAt)
	defer projectOrLog(ctx, o.data, nil, nil, pending, "override")
	if err == nil && o.held != nil {
		o.held.wrote(recorded.Override)
	}
	if err == nil {
		rec.Outputs = []runlogapp.Artifact{{
			Ref: artifact.Ref{Kind: "meeting-override", Location: recorded.Location, ContentHash: recorded.Override.Hash, MediaType: "application/json"},
		}}
		var edges meetingEdges
		_, edges, err = rebuildAffected(ctx, o.data, vault, recorded.Affected())
		rec.Inputs = edges.Inputs
		rec.Outputs = append(rec.Outputs, edges.Outputs...)
	}
	rec.FinishedAt = time.Now().UTC()
	// As the verb's: a run that cannot be recorded does not undo the record.
	if err != nil {
		_, _ = recorder.RecordFailed(ctx, rec, runlogdomain.RunError{Code: "override_refused", Message: err.Error()})
	} else {
		_, _ = recorder.RecordCompleted(ctx, rec)
	}
	return recorded, err
}
