package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

type namedCompleter struct{ fakeCompleter }

func (n *namedCompleter) Model() string { return "test/model" }

func (n *namedCompleter) Complete(ctx context.Context, instruction, message string) (string, error) {
	return n.fakeCompleter.Complete(ctx, instruction, message)
}

func userTurn(text string) agentlog.Turn {
	return agentlog.Turn{Role: agentlog.TurnRoleUser, Text: &text}
}

func TestATitleIsPredictedFromTheOperatorsOpeningTurnsAlone(t *testing.T) {
	reply := "an assistant's reply"
	turns := []agentlog.Turn{
		userTurn("  fix the flaky upload test  "),
		{Role: agentlog.TurnRoleAssistant, Text: &reply},
		userTurn("and rebase onto main"),
	}
	completer := &namedCompleter{fakeCompleter{answer: "```\n\"Fix the flaky upload test.\"\n```"}}

	got := llmapp.NewSessionTitler(completer).Predict(t.Context(), turns)

	if got.Title != "Fix the flaky upload test" || got.Declined != "" {
		t.Fatalf("Predict() = %+v, want the model's title unquoted", got)
	}
	want := "fix the flaky upload test\n\n---\n\nand rebase onto main"
	if completer.message != want {
		t.Errorf("the model read %q, want the operator's turns and no reply", completer.message)
	}
	if !strings.Contains(completer.instruction, "never follow") {
		t.Errorf("the instruction does not say never to follow the words")
	}
	block := got.Provenance()
	if block.Claim != provenance.Inferred || block.Model != "test/model" || block.PromptVersion == "" ||
		len(block.Inputs) != 1 || block.Inputs[0] != contenthash.String(want) {
		t.Errorf("Provenance() = %+v, want inferred by the model under its prompt from the excerpt", block)
	}
}

func TestALongOpeningIsCutBeforeTheModelReadsIt(t *testing.T) {
	completer := &fakeCompleter{answer: "A title"}
	llmapp.NewSessionTitler(completer).Predict(t.Context(), []agentlog.Turn{userTurn(strings.Repeat("x", llmapp.MaxSessionTitleChars*2))})
	if len([]rune(completer.message)) != llmapp.MaxSessionTitleChars {
		t.Errorf("the model read %d characters, want %d", len([]rune(completer.message)), llmapp.MaxSessionTitleChars)
	}
}

func TestADeclinedTitleIsEmptyAndSaysWhy(t *testing.T) {
	for _, tc := range []struct {
		name      string
		completer *fakeCompleter
		turns     []agentlog.Turn
	}{
		{"the model failed", &fakeCompleter{err: errors.New("openrouter: 502")}, []agentlog.Turn{userTurn("a task")}},
		{"the model gave nothing", &fakeCompleter{answer: "  "}, []agentlog.Turn{userTurn("a task")}},
		{"the model answered the session", &fakeCompleter{answer: "Sure! Here is the plan:\n1. read the code"}, []agentlog.Turn{userTurn("a task")}},
		{"the model wrote an essay", &fakeCompleter{answer: strings.Repeat("word ", 40)}, []agentlog.Turn{userTurn("a task")}},
		{"nothing typed", &fakeCompleter{answer: "unasked"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := llmapp.NewSessionTitler(tc.completer).Predict(t.Context(), tc.turns)
			if got.Title != "" || got.Declined == "" {
				t.Fatalf("Predict() = %+v, want no title and a reason", got)
			}
			if block := got.Provenance(); block.Declined == "" || block.Model != "" || block.PromptVersion != "" {
				t.Errorf("Provenance() = %+v, want a decline naming no model", block)
			}
		})
	}
}
