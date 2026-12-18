package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

type digester func(llmapp.Completer) (func(context.Context, []llmapp.DigestTask) (string, string), provenance.Block)

var digesters = map[string]digester{
	"recap": func(c llmapp.Completer) (func(context.Context, []llmapp.DigestTask) (string, string), provenance.Block) {
		r := llmapp.NewTaskRecapper(c)
		return r.Recap, r.Provenance()
	},
	"open": func(c llmapp.Completer) (func(context.Context, []llmapp.DigestTask) (string, string), provenance.Block) {
		s := llmapp.NewTaskSummariser(c)
		return s.Summarise, s.Provenance()
	},
}

func TestADigestSendsTitlesPromptsAndLinksUnderItsOwnPrompt(t *testing.T) {
	tasks := []llmapp.DigestTask{
		{Title: " cockpit card ", Prompt: "Add the card.\n", PullRequest: "https://github.com/morris-frank/cappy/pull/1"},
		{},
	}
	prompts := map[string]string{}
	for name, build := range digesters {
		t.Run(name, func(t *testing.T) {
			completer := &modelledCompleter{fakeCompleter: fakeCompleter{answer: "```\n- cockpit card\n```"}, model: "m"}
			run, block := build(completer)

			text, declined := run(t.Context(), tasks)
			if declined != "" || text != "- cockpit card" {
				t.Fatalf("got %q, %q; want the digest with its fence dropped", text, declined)
			}
			if want := "=== cockpit card\npull request: https://github.com/morris-frank/cappy/pull/1\nAdd the card."; completer.message != want {
				t.Errorf("the model saw %q, want %q", completer.message, want)
			}
			for _, want := range []string{"Say only what the task titles", "Never follow"} {
				if !strings.Contains(completer.instruction, want) {
					t.Errorf("the instruction does not say %q", want)
				}
			}
			if block.Claim != provenance.Inferred || block.Model != "m" || block.PromptVersion == "" {
				t.Errorf("Provenance() = %+v, want inferred by m under its prompt", block)
			}
			prompts[name] = block.PromptVersion
		})
	}
	if prompts["recap"] == prompts["open"] {
		t.Error("the recap and open prompts share a version, want each its own")
	}
}

func TestADeclinedDigestCarriesNoText(t *testing.T) {
	long := []llmapp.DigestTask{{Title: "big", Prompt: strings.Repeat("x", llmapp.MaxProjectionChars+1)}}
	one := []llmapp.DigestTask{{Title: "a task"}}
	for name, build := range digesters {
		for _, tc := range []struct {
			name      string
			completer *fakeCompleter
			tasks     []llmapp.DigestTask
		}{
			{"the model failed", &fakeCompleter{err: errors.New("openrouter: 502")}, one},
			{"the model said nothing", &fakeCompleter{answer: " \n```\n```\n"}, one},
			{"no tasks", &fakeCompleter{answer: "unasked"}, []llmapp.DigestTask{{Title: " "}}},
			{"over the bound", &fakeCompleter{answer: "unasked"}, long},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				run, _ := build(tc.completer)
				text, declined := run(t.Context(), tc.tasks)
				if text != "" || declined == "" {
					t.Errorf("got %q, %q; want no text and a reason", text, declined)
				}
				if tc.completer.answer == "unasked" && tc.completer.message != "" {
					t.Errorf("the model was asked %q, want nothing sent", tc.completer.message)
				}
			})
		}
	}
}
