package app_test

import (
	"errors"
	"strings"
	"testing"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
)

func TestExplainSendsItsOwnPromptAndTheText(t *testing.T) {
	completer := &fakeCompleter{answer: "```\nThis document is about soil.\n```"}

	got, err := llmapp.NewExplainer(completer).Explain(t.Context(), "  # Soil\n\nIt is brown.\n")
	if err != nil {
		t.Fatalf("Explain: %v", err)
	}
	if got != "This document is about soil." {
		t.Errorf("Explain() = %q, want the script with its fence dropped", got)
	}
	if completer.message != "# Soil\n\nIt is brown." {
		t.Errorf("the model saw %q, want the text trimmed", completer.message)
	}
	// Its own prompt: a spoken script, and one that invents nothing, because
	// the listener never sees the page it came from. It is also the voice
	// brief: headlines first, several documents fused, a hedge kept a hedge.
	for _, want := range []string{"spoken script", "Do not invent", "headline", "several documents", "as interpretation", "Focus:", "Architect:", "Builder:"} {
		if !strings.Contains(completer.instruction, want) {
			t.Errorf("the instruction does not say %q", want)
		}
	}
}

func TestADeclinedExplanationIsAnErrorAndNeverTheText(t *testing.T) {
	for _, tc := range []struct {
		name      string
		completer *fakeCompleter
	}{
		{"the model failed", &fakeCompleter{err: errors.New("openrouter: 502")}},
		{"the model said nothing", &fakeCompleter{answer: " \n```\n```\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := llmapp.NewExplainer(tc.completer).Explain(t.Context(), "a document")
			if err == nil {
				t.Fatal("Explain() error = nil; speaking the raw document is not an explanation")
			}
			if got != "" {
				t.Errorf("Explain() = %q, want nothing to speak", got)
			}
		})
	}
}

func TestExplainRefusesBeforeSpendingOnAnEmptyOrOversizedText(t *testing.T) {
	for name, text := range map[string]string{
		"empty":     " \n ",
		"oversized": strings.Repeat("x", llmapp.MaxExplainChars+1),
	} {
		t.Run(name, func(t *testing.T) {
			completer := &fakeCompleter{answer: "unused"}
			if _, err := llmapp.NewExplainer(completer).Explain(t.Context(), text); err == nil {
				t.Fatal("Explain() error = nil")
			}
			if completer.message != "" {
				t.Error("the completer was called; the refusal must come before the spend")
			}
		})
	}
}
