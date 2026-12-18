package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/console"
)

type fakeStatus struct {
	record   SweepRecord
	found    bool
	err      error
	meetings int
	unread   error
	backlog  OutboxBacklog
	outbox   bool
	queued   error
}

func (f fakeStatus) SweepSources() []string { return []string{"teams", "slack", "hubspot"} }

func (f fakeStatus) LastSweep(context.Context) (SweepRecord, bool, error) {
	return f.record, f.found, f.err
}

func (f fakeStatus) Meetings(context.Context) (int, error) { return f.meetings, f.unread }

func (f fakeStatus) Outbox(context.Context) (OutboxBacklog, bool, error) {
	return f.backlog, f.outbox, f.queued
}

func routeStatus(t *testing.T, status Status) map[string]any {
	t.Helper()
	answers := NewAnswers(&fakeCorpus{}, nil)
	if status != nil {
		answers.WithStatus(status)
	}
	endpoint, err := New(console.Default(), answers, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	code, body := get(t, endpoint.Handler(), http.MethodGet, "/v1/status")
	if code != http.StatusOK || body["operation"] != "corpus-status" {
		t.Fatalf("status %d, body %v", code, body)
	}
	data, _ := body["data"].(map[string]any)
	return data
}

func states(data map[string]any) map[string]any {
	out := map[string]any{}
	for _, row := range data["sources"].([]any) {
		source := row.(map[string]any)
		out[source["source"].(string)] = source["state"]
	}
	return out
}

// Each source the sweep consults is drawn from its last record: ok and failed
// as swept, off where it was not consulted or the record does not name it.
func TestAStatusDrawsEverySourceFromTheLastSweep(t *testing.T) {
	finished := time.Date(2026, 10, 16, 6, 0, 0, 0, time.UTC)
	data := routeStatus(t, fakeStatus{found: true, meetings: 3, record: SweepRecord{
		FinishedAt: finished,
		Sources:    []SweptSource{{Source: "teams", Outcome: SweepOK}, {Source: "slack", Outcome: SweepFailed}},
	}})
	if data["swept"] != true || data["sweptAt"] != finished.Format(time.RFC3339) || data["meetings"] != 3.0 {
		t.Errorf("data = %v, want swept at %s with 3 meetings", data, finished)
	}
	want := map[string]any{"teams": SourceOK, "slack": SourceFailed, "hubspot": SourceOff}
	if got := states(data); len(got) != len(want) || got["teams"] != want["teams"] || got["slack"] != want["slack"] || got["hubspot"] != want["hubspot"] {
		t.Errorf("sources = %v, want %v", got, want)
	}

	data = routeStatus(t, fakeStatus{found: true, record: SweepRecord{FinishedAt: finished, Sources: []SweptSource{{Source: "hubspot", Outcome: SweepNotConsulted}}}})
	if states(data)["hubspot"] != SourceOff {
		t.Errorf("a source not consulted: %v, want off", states(data))
	}
}

// A sweep nobody read, or none recorded, is unknown — no time, every source
// unknown and still listed — and a meeting count not read is null, never 0.
func TestAnUnreadSweepIsUnknownAndNeverZero(t *testing.T) {
	for name, status := range map[string]Status{
		"no status bound":   nil,
		"an unread record":  fakeStatus{err: errors.New("bucket refused"), unread: errors.New("bucket refused")},
		"no record written": fakeStatus{unread: errors.New("bucket refused")},
	} {
		data := routeStatus(t, status)
		if data["swept"] != false || data["sweptAt"] != nil || data["meetings"] != nil || data["reason"] == "" {
			t.Errorf("%s: data = %v, want swept false, a reason, and sweptAt and meetings null", name, data)
		}
		for source, state := range states(data) {
			if state != SourceUnknown {
				t.Errorf("%s: %s is %v, want unknown", name, source, state)
			}
		}
		if status != nil && len(states(data)) != 3 {
			t.Errorf("%s: sources = %v, want all three listed", name, data["sources"])
		}
	}
	if data := routeStatus(t, fakeStatus{}); data["meetings"] != 0.0 {
		t.Errorf("a read count of none: meetings = %v, want 0", data["meetings"])
	}
}

// The search outbox's depth and oldest entry are drawn where read; one not
// configured or not read is null, never an empty outbox.
func TestAStatusDrawsTheSearchOutbox(t *testing.T) {
	oldest := time.Date(2026, 12, 3, 16, 0, 0, 0, time.UTC)
	data := routeStatus(t, fakeStatus{outbox: true, backlog: OutboxBacklog{Depth: 42, Oldest: oldest}})
	outbox, _ := data["searchOutbox"].(map[string]any)
	if outbox["depth"] != 42.0 || outbox["oldest"] != oldest.Format(time.RFC3339) {
		t.Errorf("searchOutbox = %v, want 42 since %s", data["searchOutbox"], oldest)
	}
	data = routeStatus(t, fakeStatus{outbox: true})
	if outbox, _ := data["searchOutbox"].(map[string]any); outbox["depth"] != 0.0 || outbox["oldest"] != nil {
		t.Errorf("an empty outbox: %v, want depth 0 and no oldest", data["searchOutbox"])
	}
	for name, status := range map[string]Status{
		"no status bound":  nil,
		"no projection":    fakeStatus{},
		"an unread outbox": fakeStatus{outbox: true, queued: errors.New("database refused")},
	} {
		if data := routeStatus(t, status); data["searchOutbox"] != nil {
			t.Errorf("%s: searchOutbox = %v, want null", name, data["searchOutbox"])
		}
	}
}
