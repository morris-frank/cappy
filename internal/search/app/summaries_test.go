package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/search/domain"
)

var (
	adaMeeting = domain.Document{Source: "teams", Title: "with ada", Locator: "sha256:aa", Markdown: "ada's meeting"}
	bobMeeting = domain.Document{Source: "teams", Title: "with bob", Locator: "sha256:bb", Markdown: "bob's meeting"}
)

// rosters is the Documents port as MayRead answers it: each reader's own.
type rosters map[string][]domain.Document

func (r rosters) Readable(_ context.Context, reader string) ([]domain.Document, error) {
	return r[reader], nil
}

type fakeModel struct {
	asked    []string
	answer   string
	declined string
}

func (m *fakeModel) Provenance() provenance.Block {
	return provenance.Block{Claim: provenance.Inferred, Model: "anthropic/claude-haiku-4.5", PromptVersion: "sha256:prompt"}
}

func (m *fakeModel) Summarise(_ context.Context, documents string) (string, string) {
	m.asked = append(m.asked, documents)
	return m.answer, m.declined
}

type memoryStore map[string]Record

func (s memoryStore) Load(_ context.Context, reader string) (Record, bool, error) {
	record, ok := s[reader]
	return record, ok, nil
}

func (s memoryStore) Save(_ context.Context, record Record) error {
	s[record.Reader] = record
	return nil
}

func newSummaries(docs rosters, model *fakeModel, store memoryStore) *Summaries {
	s := NewSummaries(docs, store, model)
	s.now = func() time.Time { return time.Date(2026, 10, 3, 6, 0, 0, 0, time.UTC) }
	return s
}

func TestARegeneratedSummaryIsBuiltOnlyOverWhatTheReaderMayRead(t *testing.T) {
	docs := rosters{"ada@acme.example": {adaMeeting}, "bob@acme.example": {bobMeeting}}
	model := &fakeModel{answer: "- ada met."}
	store := memoryStore{}

	outcome, err := newSummaries(docs, model, store).Regenerate(t.Context(), "ada@acme.example")
	if err != nil || !outcome.Written {
		t.Fatalf("Regenerate() = %+v, %v; want a summary written", outcome, err)
	}
	if len(model.asked) != 1 || strings.Contains(model.asked[0], "bob") || !strings.Contains(model.asked[0], "ada's meeting") {
		t.Errorf("the model was sent %q, want ada's meeting and nothing of bob's", model.asked)
	}
	saved := store["ada@acme.example"]
	if !saved.Inferred || saved.Text != "- ada met." || len(saved.Inputs) != 1 || saved.Inputs[0].Locator != adaMeeting.Locator {
		t.Errorf("stored %+v, want an inferred summary citing ada's meeting", saved)
	}

	// Unchanged inputs ask nobody again.
	if outcome, _ := newSummaries(docs, model, store).Regenerate(t.Context(), "ada@acme.example"); !outcome.Unchanged || len(model.asked) != 1 {
		t.Errorf("an unchanged corpus = %+v after %d asks, want unchanged and no second ask", outcome, len(model.asked))
	}
}

func TestADeclinedAnswerLeavesTheLastSummaryInPlace(t *testing.T) {
	last := Record{Summary: domain.Summary{Reader: "ada@acme.example", Inferred: true, Text: "the last one"}}
	store := memoryStore{"ada@acme.example": last}
	model := &fakeModel{declined: "openrouter: 502"}

	outcome, err := newSummaries(rosters{"ada@acme.example": {adaMeeting}}, model, store).Regenerate(t.Context(), "ada@acme.example")
	if err != nil || outcome.Declined != "openrouter: 502" || outcome.Written {
		t.Fatalf("Regenerate() = %+v, %v; want declined, nothing written", outcome, err)
	}
	if store["ada@acme.example"].Text != "the last one" {
		t.Errorf("stored %+v, want the last summary untouched", store["ada@acme.example"])
	}
}

func TestAReaderWithNothingReadableAsksNobody(t *testing.T) {
	model := &fakeModel{answer: "invented"}
	outcome, err := newSummaries(rosters{}, model, memoryStore{}).Regenerate(t.Context(), "eve@acme.example")
	if err != nil || outcome.Written || len(model.asked) != 0 {
		t.Errorf("Regenerate() = %+v, %v after %d asks; want nothing asked or written", outcome, err, len(model.asked))
	}
}

// The acceptance test's rule at the use case: a stored summary is shown only
// while every meeting it cites is one the reader can open now.
func TestAReaderNeverSeesASummaryBuiltOverAMeetingTheyCouldNotOpen(t *testing.T) {
	inputs, _ := domain.Compact([]domain.Document{adaMeeting, bobMeeting})
	store := memoryStore{"ada@acme.example": {Summary: domain.Summary{Reader: "ada@acme.example", Inferred: true, Inputs: inputs, Text: "both met."}}}
	s := NewSummaries(rosters{"ada@acme.example": {adaMeeting}}, store, nil)

	if _, shown, err := s.Show(t.Context(), "ada@acme.example"); err != nil || shown {
		t.Errorf("Show() = %t, %v; want ada's summary over bob's meeting hidden", shown, err)
	}
	if _, shown, _ := s.Show(t.Context(), "bob@acme.example"); shown {
		t.Error("bob is shown a summary that is not his")
	}

	own, _ := domain.Compact([]domain.Document{adaMeeting})
	store["ada@acme.example"] = Record{Summary: domain.Summary{Reader: "ada@acme.example", Inferred: true, Inputs: own, Text: "ada met."}}
	if got, shown, _ := s.Show(t.Context(), "ada@acme.example"); !shown || got.Text != "ada met." {
		t.Errorf("Show() = %+v, %t; want ada's own summary", got, shown)
	}
}

type failingStore struct{ memoryStore }

func (failingStore) Save(context.Context, Record) error { return errors.New("bucket down") }

func TestAStoreThatCannotWriteIsAnError(t *testing.T) {
	s := NewSummaries(rosters{"ada@acme.example": {adaMeeting}}, failingStore{memoryStore{}}, &fakeModel{answer: "x"})
	if _, err := s.Regenerate(t.Context(), "ada@acme.example"); err == nil {
		t.Error("Regenerate() over a failing store = nil, want its error")
	}
}

// A kept summary says which model wrote it under which prompt, over which
// documents' bytes, and which build asked: the inputs are the very hashes it
// cites, so the block and the citations cannot disagree.
func TestARegeneratedSummaryKeepsItsProvenance(t *testing.T) {
	store := memoryStore{}
	if _, err := newSummaries(rosters{"ada@acme.example": {adaMeeting}}, &fakeModel{answer: "- ada met."}, store).Regenerate(t.Context(), "ada@acme.example"); err != nil {
		t.Fatal(err)
	}
	saved := store["ada@acme.example"]
	got := saved.Provenance
	if got.Claim != provenance.Inferred || got.Model != "anthropic/claude-haiku-4.5" || got.PromptVersion != "sha256:prompt" || got.Version == "" {
		t.Errorf("Provenance = %+v, want inferred by the model, under its prompt, by this build", got)
	}
	if len(got.Inputs) != 1 || got.Inputs[0] != saved.Inputs[0].Hash {
		t.Errorf("Provenance.Inputs = %v, want the hashes the summary cites, %+v", got.Inputs, saved.Inputs)
	}
}
