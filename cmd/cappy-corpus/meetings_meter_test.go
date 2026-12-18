package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// meterRecord is one of the meter's log records as a reader sees it, which is
// the only way this can be asserted: the meter writes to the default logger and
// hands nothing back to the command.
type meterRecord struct {
	Msg             string `json:"msg"`
	Severity        string `json:"severity"`
	Phase           string `json:"phase"`
	Source          string `json:"source"`
	Elapsed         string `json:"elapsed"`
	PhaseElapsed    string `json:"phaseElapsed"`
	GraphCalls      int    `json:"graphCalls"`
	ThrottleWait    string `json:"throttleWait"`
	TranscriptBytes int64  `json:"transcriptBytes"`
	RecordingBytes  int64  `json:"recordingBytes"`
}

// The wiring test. Every unit below the meter can be right while the meter is
// attached to nothing: the Graph client counts calls nobody reads, the fetch
// loop wraps a body whose bytes land in a bucket the report never visits. This
// drives a whole sweep and reads what came out of the other end.
//
// Hosted rather than at a workstation, because that is where the numbers are
// legible at all — the workstation logger drops INFO, and this sweep's audience
// is a scheduler.
func TestASweepReportsWhereItsTimeWent(t *testing.T) {
	newHostedTenant(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want 0; stderr = %s", code, stderr.String())
	}

	records := meterRecords(t, stderr.String())

	phases := make(map[string]meterRecord)
	sources := make(map[string]meterRecord)
	var run meterRecord
	for _, record := range records {
		switch record.Msg {
		case "teams sweep phase":
			phases[record.Phase+"/"+record.Source] = record
		case "teams sweep source":
			sources[record.Source] = record
		case "teams sweep":
			run = record
		}
	}

	// Reading the tenant is Graph metadata and nothing else; fetching is bytes
	// and nothing else. A meter that reported one bucket for the whole run
	// could not tell those apart, which is the question it exists to answer.
	tenant, ok := phases[phaseTenant+"/teams"]
	if !ok {
		t.Fatalf("no record for %q; the run reported %+v", phaseTenant, phases)
	}
	if tenant.GraphCalls == 0 {
		t.Errorf("%q made 0 Graph calls; the fixture tenant answers several", phaseTenant)
	}

	// The two fetch waves are two phases, which is the whole of what makes the
	// ordering legible from outside: a single "fetching" bucket could not say
	// when the transcripts — the artifacts a note is made from — were all in.
	transcripts, ok := phases[phaseFetchTranscripts+"/teams"]
	if !ok {
		t.Fatalf("no Teams record for %q; the run reported %+v", phaseFetchTranscripts, phases)
	}
	if transcripts.TranscriptBytes == 0 {
		t.Error("the transcript wave pulled no transcript bytes from Teams")
	}
	if transcripts.RecordingBytes != 0 {
		t.Errorf("the transcript wave pulled %d recording bytes, want 0 — no recording starts "+
			"until every transcript is in", transcripts.RecordingBytes)
	}
	if transcripts.PhaseElapsed == "" {
		t.Errorf("%q reported no elapsed time; that number is the reason the wave exists",
			phaseFetchTranscripts)
	}

	// The recording wave draws on both sources, so a per-phase total alone
	// would leave a slow drive indistinguishable from a slow tenant.
	for _, source := range []string{"teams", "onedrive"} {
		record, ok := phases[phaseFetchRecordings+"/"+source]
		if !ok {
			t.Fatalf("no %s record for %q; the run reported %+v", source, phaseFetchRecordings, phases)
		}
		if record.RecordingBytes == 0 {
			t.Errorf("the recording wave pulled no recording bytes from %s", source)
		}
	}
	for _, source := range []string{"teams", "onedrive"} {
		if _, ok := sources[source]; !ok {
			t.Errorf("no roll-up for %q; the run reported %+v", source, sources)
		}
	}

	// The run total is what an operator comparing two nights reads first, so it
	// has to be the sum and not one phase's number carried forward.
	var calls int
	for _, record := range phases {
		calls += record.GraphCalls
	}
	if run.GraphCalls != calls {
		t.Errorf("the run total is %d Graph calls, want %d — the sum of its phases", run.GraphCalls, calls)
	}
	if run.Severity != "INFO" {
		t.Errorf("severity = %q, want INFO", run.Severity)
	}
	// The run total is also where the whole sweep's wall time lands, which is
	// what two nights' runs are compared on.
	if run.Elapsed == "" {
		t.Error("the run reported no elapsed time")
	}
	if run.ThrottleWait != "0s" {
		t.Errorf("throttleWait = %q, want 0s — the fixture tenant throttles nothing", run.ThrottleWait)
	}
}

func meterRecords(t *testing.T, logged string) []meterRecord {
	t.Helper()

	var records []meterRecord
	for _, line := range strings.Split(logged, "\n") {
		var record meterRecord
		// Progress goes to the same stream and is not JSON. Anything that does
		// not parse is somebody else's line.
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			continue
		}
		if strings.HasPrefix(record.Msg, "teams sweep") {
			records = append(records, record)
		}
	}
	if len(records) == 0 {
		t.Fatalf("the run reported nothing about its own time:\n%s", logged)
	}
	return records
}
