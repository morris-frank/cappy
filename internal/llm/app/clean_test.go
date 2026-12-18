package app_test

import (
	"errors"
	"strings"
	"testing"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
)

const rawProjection = "Journal of Soil Biology 12 (2026)\n\n# Rhizosphere assembly\n\nThe inocu-\nlant changed the rhizosphere community.\n\n| | |\n|---|---|\n\nJournal of Soil Biology 12 (2026)\n\nPage 2\n\nIt persisted for two seasons.\n"

const cleanedProjection = "# Rhizosphere assembly\n\nThe inoculant changed the rhizosphere community.\n\nIt persisted for two seasons.\n"

func TestCleanSendsItsOwnPromptAndTheRawProjection(t *testing.T) {
	completer := &fakeCompleter{answer: cleanedProjection}

	got := llmapp.NewCleaner(completer).Clean(t.Context(), rawProjection)

	if got.Cleaned != cleanedProjection || got.Declined != "" {
		t.Errorf("Clean() = %+v, want the model's answer", got)
	}
	// The raw projection survives the pass verbatim: it is what docling
	// measured, and the cleaned one is derived from it.
	if got.Raw != rawProjection {
		t.Errorf("Raw = %q, want the projection as it arrived", got.Raw)
	}
	if completer.message != rawProjection {
		t.Errorf("the model saw %q, want the raw projection", completer.message)
	}
	for _, want := range []string{"headers and footers", "hyphenation", "table", "Never add"} {
		if !strings.Contains(completer.instruction, want) {
			t.Errorf("the instruction does not mention %q", want)
		}
	}
}

func TestADeclinedCleaningSaysWhyAndKeepsTheRawProjection(t *testing.T) {
	for _, tc := range []struct {
		name      string
		completer *fakeCompleter
		raw       string
		want      string
	}{
		{"the model failed", &fakeCompleter{err: errors.New("openrouter: 502")}, rawProjection, "502"},
		{"the model said nothing", &fakeCompleter{answer: " \n"}, rawProjection, "nothing"},
		{"the model added content", &fakeCompleter{answer: cleanedProjection + "\nThe effect was caused by nitrogen fixation, which confirms the hypothesis.\n"}, rawProjection, "added"},
		{"the model dropped content", &fakeCompleter{answer: "# Rhizosphere assembly\n"}, rawProjection, "dropped"},
		{"the projection is too long", &fakeCompleter{answer: "x"}, strings.Repeat("word ", llmapp.MaxProjectionChars), "limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := llmapp.NewCleaner(tc.completer).Clean(t.Context(), tc.raw)

			if got.Cleaned != "" {
				t.Errorf("Cleaned = %q, want none", got.Cleaned)
			}
			if !strings.Contains(got.Declined, tc.want) {
				t.Errorf("Declined = %q, want it to name %q", got.Declined, tc.want)
			}
			if got.Markdown() != tc.raw {
				t.Errorf("Markdown() is not the raw projection")
			}
		})
	}
}

func TestDeclinedCleaningIsACleaningThatNeverRan(t *testing.T) {
	got := llmapp.DeclinedCleaning("# raw\n", "no OpenRouter key configured")

	if got.Markdown() != "# raw\n" || got.Declined != "no OpenRouter key configured" {
		t.Errorf("DeclinedCleaning() = %+v, want the raw projection and the reason", got)
	}
}
