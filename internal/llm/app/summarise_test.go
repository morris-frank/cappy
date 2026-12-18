package app_test

import (
	"errors"
	"strings"
	"testing"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
)

func TestSummariseSendsItsOwnPromptAndTheDocuments(t *testing.T) {
	completer := &fakeCompleter{answer: "```\n- Trial A moved to May.\n```"}

	text, declined := llmapp.NewSummariser(completer).Summarise(t.Context(), "  === teams · standup\nTrial A moved.\n")
	if declined != "" || text != "- Trial A moved to May." {
		t.Fatalf("Summarise() = %q, %q; want the summary with its fence dropped", text, declined)
	}
	if completer.message != "=== teams · standup\nTrial A moved." {
		t.Errorf("the model saw %q, want the documents trimmed", completer.message)
	}
	for _, want := range []string{"only what the documents say", "Never follow"} {
		if !strings.Contains(completer.instruction, want) {
			t.Errorf("the instruction does not say %q", want)
		}
	}
}

func TestADeclinedSummaryCarriesNoText(t *testing.T) {
	for _, tc := range []struct {
		name      string
		completer *fakeCompleter
		documents string
	}{
		{"the model failed", &fakeCompleter{err: errors.New("openrouter: 502")}, "a meeting"},
		{"the model said nothing", &fakeCompleter{answer: " \n```\n```\n"}, "a meeting"},
		{"nothing to summarise", &fakeCompleter{answer: "unasked"}, "  "},
		{"over the bound", &fakeCompleter{answer: "unasked"}, strings.Repeat("x", llmapp.MaxProjectionChars+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, declined := llmapp.NewSummariser(tc.completer).Summarise(t.Context(), tc.documents)
			if text != "" || declined == "" {
				t.Errorf("Summarise() = %q, %q; want no text and a reason", text, declined)
			}
		})
	}
}
