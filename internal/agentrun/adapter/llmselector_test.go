package adapter_test

import (
	"context"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrunapp "github.com/morris-frank/cappy/internal/agentrun/app"
)

func TestLLMSelectorSelectsProject(t *testing.T) {
	fake := fakeCompleter{out: []byte(`{"project":"atlas","confidence":0.9,"rationale":"path match"}`)}
	sel := adapter.LLMSelector{Completer: fake}
	projects := []agentrunapp.Project{{Name: "config"}, {Name: "atlas"}}
	got, err := sel.SelectProject(context.Background(), "fix bug in atlas", projects)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Project != "atlas" {
		t.Fatalf("project = %q, want atlas", got.Project)
	}
}

func TestLLMSelectorRejectsUnparseableJSON(t *testing.T) {
	fake := fakeCompleter{out: []byte(`{"confidence": "high"}`)} // confidence must be numeric
	sel := adapter.LLMSelector{Completer: fake}
	if _, err := sel.SelectProject(context.Background(), "x", []agentrunapp.Project{{Name: "a"}}); err == nil {
		t.Fatal("expected a parse error, not a silent zero-value decision")
	}
}

func TestLLMSelectorRejectsProjectOutsideCandidates(t *testing.T) {
	fake := fakeCompleter{out: []byte(`{"project":"nonexistent","confidence":0.9,"rationale":"?"}`)}
	sel := adapter.LLMSelector{Completer: fake}
	if _, err := sel.SelectProject(context.Background(), "x", []agentrunapp.Project{{Name: "a"}}); err == nil {
		t.Fatal("expected an error when the selector names a project outside the candidate list")
	}
}

func TestLLMSelectorWithoutACompleterIsAnErrorNotAGuess(t *testing.T) {
	sel := adapter.LLMSelector{}
	if _, err := sel.SelectProject(context.Background(), "x", []agentrunapp.Project{{Name: "a"}}); err == nil {
		t.Fatal("expected an error when no agent is wired in, so the caller falls back deterministically")
	}
}

func TestLLMSelectorSatisfiesThePort(t *testing.T) {
	var _ agentrunapp.ProjectSelector = adapter.LLMSelector{}
}

// fakeCompleter stands in for the agent context: the selector is
// tested against an answer, never against a subprocess.
type fakeCompleter struct {
	out []byte
	err error
}

func (f fakeCompleter) Complete(context.Context, string, string) ([]byte, error) {
	return f.out, f.err
}
