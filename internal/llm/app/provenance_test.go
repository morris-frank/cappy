package app_test

import (
	"testing"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// modelledCompleter is a completer that names its model, as OpenRouter's does.
type modelledCompleter struct {
	fakeCompleter
	model string
}

func (m *modelledCompleter) Model() string { return m.model }

func TestACleaningNamesTheModelAndPromptThatWroteIt(t *testing.T) {
	completer := &modelledCompleter{fakeCompleter: fakeCompleter{answer: cleanedProjection}, model: "anthropic/claude-haiku-4.5"}

	got := llmapp.NewCleaner(completer).Clean(t.Context(), rawProjection).Provenance()

	if got.Claim != provenance.Derived || got.Model != "anthropic/claude-haiku-4.5" || got.PromptVersion == "" || got.Declined != "" {
		t.Errorf("Provenance() = %+v, want derived by the model under its prompt", got)
	}
}

// A declined cleaning kept nothing a model wrote, so it names no model: what
// it says instead is why.
func TestADeclinedCleaningNamesNoModel(t *testing.T) {
	completer := &modelledCompleter{fakeCompleter: fakeCompleter{answer: "Entirely invented prose about something else altogether."}, model: "m"}

	got := llmapp.NewCleaner(completer).Clean(t.Context(), rawProjection).Provenance()

	if got.Model != "" || got.PromptVersion != "" || got.Declined == "" || got.Claim != provenance.Derived {
		t.Errorf("Provenance() = %+v, want the reason and no model", got)
	}
}

func TestASummaryIsInferredByTheModelUnderItsPrompt(t *testing.T) {
	got := llmapp.NewSummariser(&modelledCompleter{model: "m"}).Provenance()

	if got.Claim != provenance.Inferred || got.Model != "m" || got.PromptVersion == "" {
		t.Errorf("Provenance() = %+v, want inferred by m under the summary prompt", got)
	}
	if other := llmapp.NewCleaner(&modelledCompleter{fakeCompleter: fakeCompleter{answer: cleanedProjection}, model: "m"}).Clean(t.Context(), rawProjection).Provenance(); other.PromptVersion == got.PromptVersion {
		t.Error("the summary and cleaning prompts share a version, want each its own")
	}
}

// A completer that cannot say which model it is records none, rather than a guess.
func TestACompleterThatNamesNoModelRecordsNone(t *testing.T) {
	if got := llmapp.NewSummariser(&fakeCompleter{}).Provenance(); got.Model != "" {
		t.Errorf("Model = %q, want none", got.Model)
	}
}

func TestAProposerNamesTheModelItAsks(t *testing.T) {
	if got := llmapp.NewTranscriptProposer(&modelledCompleter{model: "m"}).Model(); got != "m" {
		t.Errorf("Model() = %q, want m", got)
	}
}
