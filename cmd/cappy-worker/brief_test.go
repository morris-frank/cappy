package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// fakeCompleter answers without a network or a key, so brief() can be driven
// end to end.
type fakeCompleter struct {
	message string
	answer  string
}

func (f *fakeCompleter) Complete(_ context.Context, _, message string) (string, error) {
	f.message = message
	return f.answer, nil
}

// withCompleter substitutes the port for one test and restores it afterwards.
func withCompleter(t *testing.T, completer llmapp.Completer) {
	t.Helper()

	original := newCompleter
	newCompleter = func(string) llmapp.Completer { return completer }
	t.Cleanup(func() { newCompleter = original })
}

// fixedDecider answers every choice question with one choice at one
// confidence, and records the words it was asked about.
type fixedDecider struct {
	choice     string
	confidence float64
	saw        string
}

func (f *fixedDecider) Decide(_ context.Context, _, words string, _ map[string]string) (string, float64, error) {
	f.saw = words
	return f.choice, f.confidence, nil
}

// withDecider substitutes the decision port for one test, as withCompleter
// does the completion one.
func withDecider(t *testing.T, decider llmapp.Decider) {
	t.Helper()

	original := newDecider
	newDecider = func(string) llmapp.Decider { return decider }
	t.Cleanup(func() { newDecider = original })
}

func TestBriefWritesTheRewriteToStdout(t *testing.T) {
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "key")
	completer := &fakeCompleter{answer: "the llm client - done"}
	withCompleter(t, completer)

	var stdout bytes.Buffer
	if err := brief(t.Context(), strings.NewReader("a long agent summary\n"), &stdout); err != nil {
		t.Fatalf("brief: %v", err)
	}

	if got := stdout.String(); got != "the llm client - done\n" {
		t.Errorf("stdout = %q, want the brief and nothing else", got)
	}
	if completer.message != "a long agent summary" {
		t.Errorf("the model saw %q, want the message from stdin", completer.message)
	}
}

func TestBriefNamesNoLaneOrItemLabel(t *testing.T) {
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "key")
	withCompleter(t, &fakeCompleter{answer: "Dz8 the llm client - done"})

	var stdout bytes.Buffer
	if err := brief(t.Context(), strings.NewReader("Dz8 merged\n"), &stdout); err != nil {
		t.Fatalf("brief: %v", err)
	}
	if got := stdout.String(); got != "the llm client - done\n" {
		t.Errorf("stdout = %q, want the brief without its label", got)
	}
}

func TestBriefRefusesAnEmptyStdinAsAnInvalidInvocation(t *testing.T) {
	// A caller that piped nothing in is a caller that made a mistake; an empty
	// brief would read as a wave that did nothing.
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "key")
	withCompleter(t, &fakeCompleter{answer: "unused"})

	err := brief(t.Context(), strings.NewReader(" \n"), &bytes.Buffer{})
	var exit *cli.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("brief() error = %v, want an error carrying an exit code", err)
	}
	if exit.Code() != exitInvalidInvocation {
		t.Errorf("exit code = %d, want %d", exit.Code(), exitInvalidInvocation)
	}
}

func TestBriefWithNoKeyIsADependencyFailureAndPrintsNothing(t *testing.T) {
	// The whole of what lets `.claude/work-loop.sh notify` fall back to the
	// agent's own words: no key is exit 4 with empty stdout, so the caller can
	// tell "could not rewrite" from "rewrote it to nothing".
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("HOME", t.TempDir())

	var stdout bytes.Buffer
	err := brief(t.Context(), strings.NewReader("a long agent summary"), &stdout)
	// Reported as secrets.ErrNotFound rather than with an exit code of its
	// own, because that is what internal/platform/cli classifies as exit 4 —
	// the one place the table lives.
	if !errors.Is(err, secrets.ErrNotFound) {
		t.Fatalf("brief() error = %v, want secrets.ErrNotFound so the contract reports exit %d", err, exitDependencyUnavailable)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing written", stdout.String())
	}
}

func TestBriefWaveRendersNOTIFYWithNoKeyAndNoModel(t *testing.T) {
	// The wave is parsed, not rewritten: no key, and the model is never asked.
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("HOME", t.TempDir())
	completer := &fakeCompleter{answer: "unused"}
	withCompleter(t, completer)

	var stdout bytes.Buffer
	if err := briefWave(strings.NewReader("the <b> escaper - done\n"), &stdout); err != nil {
		t.Fatalf("briefWave: %v", err)
	}
	want := "🌊 *Wave* · 1 lane · 1 ✅\n\n> ✅ 1 merged\n> the &lt;b&gt; escaper\n"
	if got := stdout.String(); got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
	if completer.message != "" {
		t.Errorf("the model was asked about %q", completer.message)
	}
}
