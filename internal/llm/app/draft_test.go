package app_test

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
)

func TestDraftSendsItsOwnPromptAndTheWords(t *testing.T) {
	completer := &fakeCompleter{answer: "```json\n{\"title\": \"Fix the runlog flake\", \"prompt\": \"Find why the runlog test flakes and fix it.\"}\n```"}

	got := llmapp.NewTaskDrafter(completer).Draft(t.Context(), "  the runlog test flakes, fix it  ")

	if got.Title != "Fix the runlog flake" || got.Prompt != "Find why the runlog test flakes and fix it." {
		t.Errorf("draft = %+v, want the model's title and prompt", got)
	}
	if got.Raw != "the runlog test flakes, fix it" || got.Declined != "" {
		t.Errorf("draft = %+v, want the typed words kept and nothing declined", got)
	}
	if completer.message != "the runlog test flakes, fix it" {
		t.Errorf("the model saw %q, want the typed words", completer.message)
	}
	// Its own prompt: a title and a prompt as JSON, and never doing the task.
	for _, want := range []string{`{"title": "...", "prompt": "..."}`, "you never do it", "Do not invent"} {
		if !strings.Contains(completer.instruction, want) {
			t.Errorf("the instruction does not say %q", want)
		}
	}
	// The saved prompt carries the typed words beside the rewrite.
	saved := got.SavedPrompt()
	if !strings.HasPrefix(saved, got.Prompt) || !strings.HasSuffix(saved, "As typed:\n"+got.Raw) {
		t.Errorf("SavedPrompt = %q, want the draft then the typed words", saved)
	}
}

func TestADeclinedDraftFallsBackToTheWordsAndSaysWhy(t *testing.T) {
	words := "look at why the nightly audit keeps timing out on the weekend runs and fix the cap\nsecond line"
	for _, tc := range []struct {
		name      string
		completer *fakeCompleter
		want      string
	}{
		{"the model failed", &fakeCompleter{err: errors.New("openrouter: 502")}, "502"},
		{"the model refused", &fakeCompleter{answer: "I can't help with that."}, "not a title and a prompt"},
		{"the answer had no prompt", &fakeCompleter{answer: `{"title": "Fix it"}`}, "not a title and a prompt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := llmapp.NewTaskDrafter(tc.completer).Draft(t.Context(), words)

			if !strings.Contains(got.Declined, tc.want) {
				t.Errorf("Declined = %q, want it to name %q", got.Declined, tc.want)
			}
			if got.Prompt != words || got.SavedPrompt() != words {
				t.Errorf("Prompt = %q, SavedPrompt = %q, want the words as typed", got.Prompt, got.SavedPrompt())
			}
			if !strings.HasPrefix(got.Title, "look at why the nightly") || !strings.HasSuffix(got.Title, "…") || utf8.RuneCountInString(got.Title) > 60 {
				t.Errorf("Title = %q, want the first line cut to a board line", got.Title)
			}
		})
	}
}

func TestNoKeyIsADeclinedDraftOfTheWords(t *testing.T) {
	got := llmapp.DeclinedDraft("  fix the flake  ", "no OpenRouter key")

	if got.Title != "fix the flake" || got.Prompt != "fix the flake" || got.Declined != "no OpenRouter key" {
		t.Errorf("draft = %+v, want the words as title and prompt and the reason", got)
	}
}

func TestWordsOverTheLimitAreNeverSent(t *testing.T) {
	completer := &fakeCompleter{answer: `{"title": "t", "prompt": "p"}`}

	got := llmapp.NewTaskDrafter(completer).Draft(t.Context(), strings.Repeat("a", llmapp.MaxTaskChars+1))

	if completer.message != "" || !strings.Contains(got.Declined, "limit") {
		t.Errorf("sent %d characters, Declined = %q; want nothing sent and the limit named", len(completer.message), got.Declined)
	}
}

func TestDraftTasksDraftsTheSetInOneCallOnePerLine(t *testing.T) {
	completer := &fakeCompleter{answer: `[{"title": "Fix the runlog flake", "prompt": "Find why the runlog test flakes."}, {"title": "Cap the nightly audit", "prompt": "Bound the audit's runtime."}]`}

	got := llmapp.NewTaskDrafter(completer).DraftTasks(t.Context(), []string{"the runlog test flakes", "  ", "cap the nightly audit"})

	if len(got) != 2 {
		t.Fatalf("drafts = %+v, want one per non-empty line", got)
	}
	if got[0].Title != "Fix the runlog flake" || got[1].Prompt != "Bound the audit's runtime." || got[1].Raw != "cap the nightly audit" {
		t.Errorf("drafts = %+v, want the model's drafts in the lines' order", got)
	}
	// One call, seeing every line, under its own prompt.
	if completer.message != "1. the runlog test flakes\n2. cap the nightly audit" {
		t.Errorf("the model saw %q, want every line numbered in one message", completer.message)
	}
	if !strings.Contains(completer.instruction, "do not overlap") {
		t.Errorf("the instruction does not ask for drafts that do not overlap")
	}
}

func TestADeclinedSetFallsBackToEachLineAsTyped(t *testing.T) {
	lines := []string{"the runlog test flakes", "cap the nightly audit"}
	for _, tc := range []struct {
		name      string
		completer *fakeCompleter
		want      string
	}{
		{"the model failed", &fakeCompleter{err: errors.New("openrouter: 502")}, "502"},
		{"the answer was one task short", &fakeCompleter{answer: `[{"title": "Fix it", "prompt": "Fix it."}]`}, "not 2 titles"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := llmapp.NewTaskDrafter(tc.completer).DraftTasks(t.Context(), lines)

			if len(got) != 2 {
				t.Fatalf("drafts = %+v, want one per line", got)
			}
			for i, d := range got {
				if !strings.Contains(d.Declined, tc.want) || d.SavedPrompt() != lines[i] || d.Title != lines[i] {
					t.Errorf("draft %d = %+v, want line %q as typed and a Declined naming %q", i, d, lines[i], tc.want)
				}
			}
		})
	}
}
