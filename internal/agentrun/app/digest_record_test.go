package app_test

import (
	"context"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

type memoryDigests struct {
	record *agentrun.DigestRecord
	writes int
}

func (m *memoryDigests) Read() (agentrun.DigestRecord, bool, error) {
	if m.record == nil {
		return agentrun.DigestRecord{}, false, nil
	}
	return *m.record, true, nil
}

func (m *memoryDigests) Write(r agentrun.DigestRecord) error {
	m.record, m.writes = &r, m.writes+1
	return nil
}

type fakeDigestModel struct {
	asked   int
	decline string
}

func (f *fakeDigestModel) Recap(context.Context, []agentrun.FinishedTask) (string, string, provenance.Block) {
	f.asked++
	if f.decline != "" {
		return "", f.decline, provenance.Block{}
	}
	return "- recapped", "", provenance.Block{Claim: provenance.Inferred, Model: "m", PromptVersion: "p"}
}

func (f *fakeDigestModel) Summarise(context.Context, []domain.SavedTask) (string, string, provenance.Block) {
	f.asked++
	return "- summarised", "", provenance.Block{Claim: provenance.Inferred, Model: "m", PromptVersion: "q"}
}

func TestComposeDigestAsksOnlyWhenTheSelectionChanged(t *testing.T) {
	ctx, now := context.Background(), time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	store, model := &memoryDigests{}, &fakeDigestModel{}
	digest := agentrun.Digest{
		Finished: []agentrun.FinishedTask{{Task: domain.SavedTask{ID: "a", Title: "A", PullRequest: "https://x/pull/1"}, FinishedAt: now}},
		Open:     []domain.SavedTask{{ID: "b", Title: "B", Prompt: "do b"}},
	}

	if composed, declined, err := agentrun.ComposeDigest(ctx, store, model, digest, now); err != nil || declined != "" || !composed {
		t.Fatalf("first pass = %v, %q, %v; want composed", composed, declined, err)
	}
	got := *store.record
	if got.Finished.Text != "- recapped" || got.Open.Text != "- summarised" || got.Finished.Tasks != 1 {
		t.Errorf("record = %+v", got)
	}
	if p := got.Open.Provenance; p.Claim != provenance.Inferred || p.Model != "m" || p.PromptVersion != "q" || len(p.Inputs) != 1 {
		t.Errorf("open provenance = %+v, want inferred by m under q over one input", p)
	}

	if composed, _, _ := agentrun.ComposeDigest(ctx, store, model, digest, now.Add(time.Minute)); composed || model.asked != 2 || store.writes != 1 {
		t.Errorf("an unchanged selection: composed %v, asked %d, writes %d; want nothing asked or written", composed, model.asked, store.writes)
	}

	digest.Open[0].Prompt = "do b differently"
	if composed, _, _ := agentrun.ComposeDigest(ctx, store, model, digest, now); !composed || model.asked != 4 {
		t.Errorf("a changed prompt: composed %v, asked %d; want both asked again", composed, model.asked)
	}
}

func TestComposeDigestKeepsTheLastRecordOnADecline(t *testing.T) {
	ctx, now := context.Background(), time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	store, model := &memoryDigests{}, &fakeDigestModel{}
	digest := agentrun.Digest{Finished: []agentrun.FinishedTask{{Task: domain.SavedTask{ID: "a", Title: "A"}}}}
	if _, _, err := agentrun.ComposeDigest(ctx, store, model, digest, now); err != nil {
		t.Fatal(err)
	}
	last := *store.record

	model.decline = "no key"
	digest.Finished[0].Task.Title = "A, renamed"
	composed, declined, err := agentrun.ComposeDigest(ctx, store, model, digest, now.Add(time.Hour))
	if err != nil || composed || declined != "the recap declined: no key" {
		t.Errorf("declined pass = %v, %q, %v; want kept, with the reason", composed, declined, err)
	}
	if store.writes != 1 || store.record.InputHash != last.InputHash || store.record.Finished.Text != last.Finished.Text {
		t.Errorf("record after a decline = %+v; want the last one kept", *store.record)
	}
}
