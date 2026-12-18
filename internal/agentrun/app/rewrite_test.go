package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/app"
)

type stubRewriter struct {
	out []byte
	err error
}

func (s stubRewriter) Complete(context.Context, string, string) ([]byte, error) { return s.out, s.err }

func TestRewritePromptReturnsTheFullerBriefAndKeepsTheOriginal(t *testing.T) {
	original := "fix the flaky test"
	rewriter := stubRewriter{out: []byte("  Fix the flaky launch test so it passes on CI ten runs in a row.  \n")}
	got := app.RewritePrompt(context.Background(), rewriter, app.RewriteRequest{Prompt: original, Project: "atlas"})
	if !got.Rewritten {
		t.Fatalf("Rewritten = false, want true (note %q)", got.Note)
	}
	if got.Prompt != "Fix the flaky launch test so it passes on CI ten runs in a row." {
		t.Fatalf("prompt = %q, want the trimmed rewrite", got.Prompt)
	}
	if got.Original != original {
		t.Fatalf("Original = %q, want the request kept alongside its rewrite", got.Original)
	}
}

func TestAFailedRewriteNeverLosesTheSubmission(t *testing.T) {
	for name, rewriter := range map[string]app.PromptRewriter{
		"agent unavailable": stubRewriter{err: errors.New("llm: exit status 1")},
		"empty answer":      stubRewriter{out: []byte("   ")},
		"shorter answer":    stubRewriter{out: []byte("fix it")},
		"no rewriter":       nil,
	} {
		got := app.RewritePrompt(context.Background(), rewriter, app.RewriteRequest{Prompt: "fix the flaky test"})
		if got.Rewritten {
			t.Fatalf("%s: Rewritten = true, want the original kept", name)
		}
		if got.Prompt != "fix the flaky test" {
			t.Fatalf("%s: prompt = %q, want the original", name, got.Prompt)
		}
		if got.Note == "" {
			t.Fatalf("%s: want a note saying why the request went as written", name)
		}
	}
}

func TestTheRewriterIsToldNotToInventAnything(t *testing.T) {
	var seen string
	captured := funcRewriter(func(prompt string) ([]byte, error) { seen = prompt; return []byte(prompt), nil })
	app.RewritePrompt(context.Background(), captured, app.RewriteRequest{Prompt: "x", Project: "atlas", Folders: []string{"/src/atlas"}})
	for _, want := range []string{"Invent no facts", "/src/atlas", "atlas", "Request:\nx"} {
		if !strings.Contains(seen, want) {
			t.Fatalf("rewrite instruction missing %q; got:\n%s", want, seen)
		}
	}
}

type funcRewriter func(prompt string) ([]byte, error)

func (f funcRewriter) Complete(_ context.Context, prompt, _ string) ([]byte, error) { return f(prompt) }
