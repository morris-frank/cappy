package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	agentrunapp "github.com/morris-frank/cappy/internal/agentrun/app"
)

// LLMSelector is the advisory, LLM-backed implementation of
// app.ProjectSelector. It composes the prompt and validates the answer
// against the candidate list; it does not know which agent answers or how
// that agent is invoked — it asks through app.TextCompleter.
//
// It is advisory only: a completion, parse, or out-of-candidate error is
// returned to the caller, which already falls back to deterministic
// selection (app.ProjectInference.Infer) — this type adds no fallback logic
// of its own.
type LLMSelector struct {
	Completer agentrunapp.TextCompleter
}

func (s LLMSelector) run(ctx context.Context, schema, prompt string) ([]byte, error) {
	if s.Completer == nil {
		return nil, fmt.Errorf("llm selector: no completer configured")
	}
	return s.Completer.Complete(ctx, prompt, schema)
}

// SelectProject asks the LLM to pick one of projects for request, falling
// through to a parse error (never a guess) when the response cannot be
// unmarshalled or names a project outside the candidate list.
func (s LLMSelector) SelectProject(ctx context.Context, request string, projects []agentrunapp.Project) (agentrunapp.ProjectDecision, error) {
	var names strings.Builder
	for i, p := range projects {
		if i > 0 {
			names.WriteString(", ")
		}
		fmt.Fprintf(&names, "%s (%s)", p.Name, strings.Join(p.Folders, ", "))
	}
	prompt := fmt.Sprintf(
		"Pick exactly one project for this request. Request: %q. Available projects: %s.",
		request, names.String(),
	)
	out, err := s.run(ctx, "project string, confidence number, rationale string", prompt)
	if err != nil {
		return agentrunapp.ProjectDecision{}, fmt.Errorf("llm selector: select project: %w", err)
	}
	var decision agentrunapp.ProjectDecision
	if err := json.Unmarshal(out, &decision); err != nil {
		return agentrunapp.ProjectDecision{}, fmt.Errorf("llm selector: parse project decision: %w", err)
	}
	if !projectNamed(projects, decision.Project) {
		return agentrunapp.ProjectDecision{}, fmt.Errorf("llm selector: project %q is not among the candidates", decision.Project)
	}
	return decision, nil
}

func projectNamed(projects []agentrunapp.Project, name string) bool {
	for _, p := range projects {
		if p.Name == name {
			return true
		}
	}
	return false
}
