package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/runlog/app"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

// fakeReader stands in for internal/runlog/adapter/runstore.Store: Finder
// depends only on the port, never the adapter (dependency law).
type fakeReader struct {
	runs []domain.Run
	err  error
}

func (f *fakeReader) ListRuns(context.Context) ([]domain.Run, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.runs, nil
}

// started is shared with recorder_test.go, which defines it.

func mustRun(t *testing.T, spec domain.RunSpec) domain.Run {
	t.Helper()
	run, err := domain.NewRun(spec)
	if err != nil {
		t.Fatalf("NewRun(%+v) error = %v, want nil", spec, err)
	}
	return run
}

// graph builds the multi-run fixture every test in this file queries: an
// ingest run that takes custody of a recording (recording hash as its Input,
// mirroring cmd/cappy-corpus/ingest.go — ingest never writes bytes, so it never has
// an Output), a transcribe run that reads the same recording and produces a
// transcript (recording hash as Input, transcript hash as Output), and an
// unrelated run sharing neither hash.
func graph(t *testing.T) []domain.Run {
	t.Helper()
	const (
		recordingHash  = "sha256:recording"
		transcriptHash = "sha256:transcript"
		unrelatedHash  = "sha256:unrelated"
	)

	ingest := mustRun(t, domain.RunSpec{
		ID:         "019fe100-0000-7000-8000-000000000001",
		Tool:       "mario ingest",
		Invocation: domain.Invocation{Summary: "mario ingest ./meeting.m4a"},
		StartedAt:  started(),
		FinishedAt: started().Add(time.Second),
		Status:     domain.RunStatusCompleted,
		Inputs: []domain.ArtifactRef{{
			ID: "019fe100-0000-7000-8000-000000000011", Ref: artifact.Ref{Kind: "audio", Location: "./meeting.m4a", ContentHash: recordingHash, MediaType: "audio/mp4"},
		}},
	})

	transcribe := mustRun(t, domain.RunSpec{
		ID:         "019fe100-0000-7000-8000-000000000002",
		Tool:       "mario transcribe",
		Invocation: domain.Invocation{Summary: "mario transcribe ./meeting.m4a"},
		StartedAt:  started().Add(time.Minute),
		FinishedAt: started().Add(2 * time.Minute),
		Status:     domain.RunStatusCompleted,
		Inputs: []domain.ArtifactRef{{
			ID: "019fe100-0000-7000-8000-000000000021", Ref: artifact.Ref{Kind: "audio", Location: "./meeting.m4a", ContentHash: recordingHash, MediaType: "audio/mp4"},
		}},
		Outputs: []domain.ArtifactRef{{
			ID: "019fe100-0000-7000-8000-000000000022", Ref: artifact.Ref{Kind: "transcript", Location: "./meeting.m4a.transcript.md", ContentHash: transcriptHash, MediaType: "text/markdown"},
		}},
	})

	unrelated := mustRun(t, domain.RunSpec{
		ID:         "019fe100-0000-7000-8000-000000000003",
		Tool:       "mario ingest",
		Invocation: domain.Invocation{Summary: "mario ingest ./other.wav"},
		StartedAt:  started().Add(5 * time.Minute),
		FinishedAt: started().Add(5*time.Minute + time.Second),
		Status:     domain.RunStatusCompleted,
		Inputs: []domain.ArtifactRef{{
			ID: "019fe100-0000-7000-8000-000000000031", Ref: artifact.Ref{Kind: "audio", Location: "./other.wav", ContentHash: unrelatedHash, MediaType: "audio/wav"},
		}},
	})

	return []domain.Run{ingest, transcribe, unrelated}
}

// FindConsumers answers "has this been transcribed" (and, for free, "has this
// been spoken", or any other tool): both the ingest run and the transcribe run
// read the recording, so both come back, and the caller narrows by Tool.
func TestFinder_FindConsumers_ReturnsEveryRunThatReadTheHash(t *testing.T) {
	finder := app.NewFinder(&fakeReader{runs: graph(t)})

	consumers, err := finder.FindConsumers(context.Background(), "sha256:recording")
	if err != nil {
		t.Fatalf("FindConsumers() error = %v, want nil", err)
	}
	if len(consumers) != 2 {
		t.Fatalf("FindConsumers() = %d runs, want 2 (ingest and transcribe)", len(consumers))
	}

	var sawTranscribe bool
	for _, run := range consumers {
		if run.Tool == "mario transcribe" {
			sawTranscribe = true
		}
	}
	if !sawTranscribe {
		t.Error("FindConsumers() did not include the transcribe run — \"has this been transcribed\" would report false")
	}
}

// FindProducers answers "where did this come from": only the transcribe run
// wrote the transcript's bytes.
func TestFinder_FindProducers_ReturnsTheRunThatWroteTheHash(t *testing.T) {
	finder := app.NewFinder(&fakeReader{runs: graph(t)})

	producers, err := finder.FindProducers(context.Background(), "sha256:transcript")
	if err != nil {
		t.Fatalf("FindProducers() error = %v, want nil", err)
	}
	if len(producers) != 1 || producers[0].Tool != "mario transcribe" {
		t.Errorf("FindProducers() = %+v, want exactly the transcribe run", producers)
	}
}

// The recording itself was never anyone's Output — ingest only ever takes
// custody (custody is not creation) — so its provenance query comes
// back empty rather than pointing at ingest.
func TestFinder_FindProducers_RecordingHasNoProducerInThisGraph(t *testing.T) {
	finder := app.NewFinder(&fakeReader{runs: graph(t)})

	producers, err := finder.FindProducers(context.Background(), "sha256:recording")
	if err != nil {
		t.Fatalf("FindProducers() error = %v, want nil", err)
	}
	if len(producers) != 0 {
		t.Errorf("FindProducers() = %+v, want none", producers)
	}
}

// A hash nothing in the store ever touched answers both questions with "no".
func TestFinder_NoMatch(t *testing.T) {
	finder := app.NewFinder(&fakeReader{runs: graph(t)})

	consumers, err := finder.FindConsumers(context.Background(), "sha256:never-seen")
	if err != nil {
		t.Fatalf("FindConsumers() error = %v, want nil", err)
	}
	if len(consumers) != 0 {
		t.Errorf("FindConsumers() = %+v, want none", consumers)
	}

	producers, err := finder.FindProducers(context.Background(), "sha256:never-seen")
	if err != nil {
		t.Fatalf("FindProducers() error = %v, want nil", err)
	}
	if len(producers) != 0 {
		t.Errorf("FindProducers() = %+v, want none", producers)
	}
}

// An empty store — nothing recorded yet — answers "no" rather than erroring.
func TestFinder_EmptyStore(t *testing.T) {
	finder := app.NewFinder(&fakeReader{})

	consumers, err := finder.FindConsumers(context.Background(), "sha256:anything")
	if err != nil || len(consumers) != 0 {
		t.Errorf("FindConsumers() = (%+v, %v), want (nil, nil)", consumers, err)
	}
}

func TestFinder_PropagatesReaderError(t *testing.T) {
	wantErr := errors.New("store unavailable")
	finder := app.NewFinder(&fakeReader{err: wantErr})

	if _, err := finder.FindConsumers(context.Background(), "sha256:anything"); !errors.Is(err, wantErr) {
		t.Errorf("FindConsumers() error = %v, want it to wrap %v", err, wantErr)
	}
	if _, err := finder.FindProducers(context.Background(), "sha256:anything"); !errors.Is(err, wantErr) {
		t.Errorf("FindProducers() error = %v, want it to wrap %v", err, wantErr)
	}
}

// launches is the graph ConsumedBy is asked about: two agent launches over the
// same claim file, one of them carrying byte-identical bytes to a second task's
// claim, which is the case a hash-only answer gets wrong.
func launches(t *testing.T) []domain.Run {
	t.Helper()
	const (
		claimed = "/data/queue/started/2026-08-21 tg-18.md"
		other   = "/data/queue/started/2026-08-22 tg-19.md"
		hash    = "sha256:the-same-prompt"
	)

	launch := mustRun(t, domain.RunSpec{
		ID:         "019fe200-0000-7000-8000-000000000001",
		Tool:       "mario agent",
		Invocation: domain.Invocation{Summary: "claude, task tg-18"},
		StartedAt:  started(),
		FinishedAt: started().Add(time.Minute),
		Status:     domain.RunStatusCompleted,
		Inputs: []domain.ArtifactRef{{
			ID: "019fe200-0000-7000-8000-000000000011", Ref: artifact.Ref{Kind: "task", Location: claimed, ContentHash: hash, MediaType: "text/markdown"},
		}},
		GitRefs: []domain.GitRef{{RepoPath: "/srv/agent/projects/tasks-tg-18", Branch: "tasks-tg-18", Commit: "9f86d081"}},
	})

	// The same bytes, read by something that is not an agent launch. Tool is
	// what keeps this out of the answer.
	notALaunch := mustRun(t, domain.RunSpec{
		ID:         "019fe200-0000-7000-8000-000000000002",
		Tool:       "mario transcribe",
		Invocation: domain.Invocation{Summary: "mario transcribe the claim"},
		StartedAt:  started(),
		FinishedAt: started().Add(time.Minute),
		Status:     domain.RunStatusCompleted,
		Inputs: []domain.ArtifactRef{{
			ID: "019fe200-0000-7000-8000-000000000021", Ref: artifact.Ref{Kind: "task", Location: other, ContentHash: hash, MediaType: "text/markdown"},
		}},
	})

	return []domain.Run{launch, notALaunch}
}

// The queue's question: is this claim's launch over. Both narrowings have to
// hold, and each is proved by the case that fails only it.
func TestFinder_ConsumedBy(t *testing.T) {
	const (
		claimed = "/data/queue/started/2026-08-21 tg-18.md"
		other   = "/data/queue/started/2026-08-22 tg-19.md"
		hash    = "sha256:the-same-prompt"
	)
	finder := app.NewFinder(&fakeReader{runs: launches(t)})

	cases := []struct {
		name     string
		tool     string
		location string
		hash     string
		want     bool
	}{
		{"the claim's own launch", "mario agent", claimed, hash, true},
		{
			// A second task whose prompt is byte-identical — "run the tests" is
			// the same bytes every time. Hash alone would call this finished.
			name: "a different claim with the same bytes", tool: "mario agent",
			location: "/data/queue/started/2026-08-23 tg-20.md", hash: hash, want: false,
		},
		{
			// Location alone would call this finished: something read the file,
			// but not an agent launch.
			name: "the same file read by another capability", tool: "mario agent",
			location: other, hash: hash, want: false,
		},
		{"edited after the claim", "mario agent", claimed, "sha256:edited", false},
		{"a tool nothing recorded", "mario speak", claimed, hash, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := finder.ConsumedBy(context.Background(), tc.tool, tc.location, tc.hash)
			if err != nil {
				t.Fatalf("ConsumedBy() error = %v, want nil", err)
			}
			if got != tc.want {
				t.Errorf("ConsumedBy(%q, %q, %q) = %v, want %v", tc.tool, tc.location, tc.hash, got, tc.want)
			}
		})
	}
}

// An unreadable store is not an empty one. The queue drains on a true answer,
// so a store failure reported as false would delete a claim.
func TestFinder_ConsumedBy_ReportsAReadFailure(t *testing.T) {
	finder := app.NewFinder(&fakeReader{err: errors.New("store unreadable")})
	if _, err := finder.ConsumedBy(context.Background(), "mario agent", "/x", "sha256:y"); err == nil {
		t.Fatal("ConsumedBy() error = nil, want the read failure")
	}
}

// The sessions runs launched, each once, and nothing for a run that recorded
// none: the run log's whole word on who launched a session.
func TestFinder_LaunchedSessions(t *testing.T) {
	session := agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "01a19cd9-1312-76a1-9fdd-ce2a436439ac"}
	run := func(id domain.RunID, s agentlog.Identity) domain.Run {
		return mustRun(t, domain.RunSpec{
			ID: id, Tool: "mario agent", Invocation: domain.Invocation{Summary: "claude"},
			StartedAt: started(), FinishedAt: started(), Status: domain.RunStatusCompleted,
			Session: s, Launch: &domain.Launch{Agent: "claude"},
		})
	}
	finder := app.NewFinder(&fakeReader{runs: []domain.Run{
		run("019fe200-0000-7000-8000-000000000031", session),
		run("019fe200-0000-7000-8000-000000000032", agentlog.Identity{}),
		run("019fe200-0000-7000-8000-000000000033", session),
	}})
	got, err := finder.LaunchedSessions(t.Context())
	if err != nil || len(got) != 1 || got[0] != session {
		t.Fatalf("LaunchedSessions() = %v, %v; want the one session, once", got, err)
	}
	if _, err := app.NewFinder(&fakeReader{err: errors.New("store unreadable")}).LaunchedSessions(t.Context()); err == nil {
		t.Error("an unreadable store named no sessions, want its error")
	}
}
