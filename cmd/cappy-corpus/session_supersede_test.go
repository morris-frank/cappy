package main

import (
	"bytes"
	"io"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

// Captures held before the one-capture rule go at the hosted pass: each
// session keeps its latest capture by capturedAt, and a session held once
// is untouched.
func TestThePassKeepsEachSessionsLatestCaptureAlone(t *testing.T) {
	data := localfs.New(t.TempDir())
	store := artifactstore.New(data, nil)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	put := func(locator, body string, captured time.Time, id string) string {
		t.Helper()
		result, err := store.Put(t.Context(), artifactstore.Request{
			IntakeID:     intakedomain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715f8" + id),
			RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
			Source:       intakedomain.Source{Kind: intakedomain.SourceKindSessions, Locator: locator},
			ArtifactKind: "claude-code",
			MediaType:    sessionMediaType,
			CapturedAt:   captured,
			OnChanged:    artifactstore.OnChangedCapture,
			Body:         bytes.NewReader([]byte(body)),
			AgentSession: []byte("{}\n"),
		})
		if err != nil {
			t.Fatal(err)
		}
		return result.Key
	}
	put("claude-code/a", "one\n", at, "a1")
	latest := put("claude-code/a", "one\ntwo\nthree\n", at.Add(2*time.Hour), "a2")
	put("claude-code/a", "one\ntwo\n", at.Add(time.Hour), "a3")
	alone := put("claude-code/b", "one\n", at, "b1")

	if err := pruneSupersededSessions(t.Context(), data, io.Discard); err != nil {
		t.Fatal(err)
	}
	held, err := store.List(t.Context(), intakedomain.SourceKindSessions)
	if err != nil || len(held) != 2 || (held[0] != latest && held[1] != latest) || (held[0] != alone && held[1] != alone) {
		t.Errorf("held after the pass = %v, %v; want %s and %s", held, err, latest, alone)
	}
}
