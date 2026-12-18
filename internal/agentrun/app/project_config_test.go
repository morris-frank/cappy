package app_test

import (
	"context"
	"testing"

	agentrunapp "github.com/morris-frank/cappy/internal/agentrun/app"
)

func TestResolveProjectAndHarnessPicksFirstEnabledHarness(t *testing.T) {
	projects := []agentrunapp.ProjectConfig{{Name: "atlas", Folders: []string{"/atlas"}, EnabledHarnesses: []string{"codex", "claude"}}}
	got, err := agentrunapp.ResolveProjectAndHarness(context.Background(), agentrunapp.ProjectInference{}, "", "", "anything", projects, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Harness != "codex" {
		t.Fatalf("harness = %q, want the project's first enabled harness", got.Harness)
	}
}

func TestResolveProjectAndHarnessDefaultsToClaudeWithNoEnabledHarnesses(t *testing.T) {
	projects := []agentrunapp.ProjectConfig{{Name: "atlas", Folders: []string{"/atlas"}}}
	got, err := agentrunapp.ResolveProjectAndHarness(context.Background(), agentrunapp.ProjectInference{}, "", "", "anything", projects, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Harness != "claude" {
		t.Fatalf("harness = %q, want the claude default", got.Harness)
	}
}

func TestResolveProjectAndHarnessEndpointPinWins(t *testing.T) {
	projects := []agentrunapp.ProjectConfig{{Name: "atlas", Folders: []string{"/atlas"}, EnabledHarnesses: []string{"codex"}}}
	got, err := agentrunapp.ResolveProjectAndHarness(context.Background(), agentrunapp.ProjectInference{}, "", "cursor", "anything", projects, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Harness != "cursor" {
		t.Fatalf("harness = %q, want the @endpoint pin to win over configured harnesses", got.Harness)
	}
}

func TestResolveProjectAndHarnessReportsAmbiguousOnlyOnATie(t *testing.T) {
	projects := []agentrunapp.ProjectConfig{{Name: "a", Folders: []string{"/a"}}, {Name: "b", Folders: []string{"/b"}}}
	got, err := agentrunapp.ResolveProjectAndHarness(context.Background(), agentrunapp.ProjectInference{}, "", "", "touch /a and /b", projects, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !got.Ambiguous || got.Project.Name != "" || got.GlobalWorkspace {
		t.Fatalf("got %+v, want Ambiguous=true and no guessed project", got)
	}
	if len(got.Candidates) != 2 {
		t.Fatalf("candidates = %+v, want both projects that genuinely fit", got.Candidates)
	}
}

func TestResolveProjectAndHarnessFallsBackToTheGlobalWorkspace(t *testing.T) {
	// The outcome the loop below could not express before: no configured
	// project matched and nothing is a tie, so a caller with nobody to ask
	// still gets something it can launch — at the workspace root, which the
	// composition root supplies.
	projects := []agentrunapp.ProjectConfig{{Name: "a", Folders: []string{"/a"}}, {Name: "b", Folders: []string{"/b"}}}
	got, err := agentrunapp.ResolveProjectAndHarness(context.Background(), agentrunapp.ProjectInference{}, "", "", "no path here", projects, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !got.GlobalWorkspace || got.Ambiguous || got.Project.Name != "" || len(got.Project.Folders) != 0 {
		t.Fatalf("got %+v, want the global workspace and no configured project", got)
	}
	if got.Harness != "claude" {
		t.Fatalf("harness = %q, want the default: a harness is decided even with no project", got.Harness)
	}
}

func TestResolveProjectAndHarnessHonoursTheEndpointPinOnTheGlobalWorkspace(t *testing.T) {
	projects := []agentrunapp.ProjectConfig{{Name: "a", Folders: []string{"/a"}}, {Name: "b", Folders: []string{"/b"}}}
	got, err := agentrunapp.ResolveProjectAndHarness(context.Background(), agentrunapp.ProjectInference{}, "", "cursor", "no path here", projects, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !got.GlobalWorkspace || got.Harness != "cursor" {
		t.Fatalf("got %+v, want the pin honoured with no configured project to read a harness from", got)
	}
}

func TestResolveProjectAndHarnessErrorsWhenExplicitProjectIsUnconfigured(t *testing.T) {
	projects := []agentrunapp.ProjectConfig{{Name: "atlas", Folders: []string{"/atlas"}}}
	_, err := agentrunapp.ResolveProjectAndHarness(context.Background(), agentrunapp.ProjectInference{}, "not-configured", "", "anything", projects, nil)
	if err == nil {
		t.Fatal("expected an error for an explicit project name that matches nothing configured")
	}
}

func TestTheScopeIsTheLaunchableMembersAndConfigOnlyOverridesThem(t *testing.T) {
	members := []agentrunapp.ScopeMember{
		{Name: "morris-frank/cappy", Path: "/ws/morris-frank/cappy"},
		{Name: "acme/loam", Path: "/ws/acme/loam"},
	}
	overrides := []agentrunapp.ProjectConfig{
		{Name: "mario", Folders: []string{"/ws/morris-frank/cappy/", "/ws/docs"}, PrimaryBranch: "main", EnabledHarnesses: []string{"codex"}},
		{Name: "gone", Folders: []string{"/elsewhere"}},
	}
	scope := agentrunapp.ScopeProjects(members, overrides)
	if len(scope) != 2 {
		t.Fatalf("scope = %+v, want the two members and no project the walk did not find", scope)
	}
	mario := scope[0]
	if mario.Name != "morris-frank/cappy" || mario.PrimaryBranch != "main" || len(mario.Folders) != 2 || mario.EnabledHarnesses[0] != "codex" {
		t.Errorf("mario = %+v, want the override's folders, branch and harnesses under the walk's name", mario)
	}
	if loam := scope[1]; loam.Name != "acme/loam" || len(loam.Folders) != 1 || loam.Folders[0] != "/ws/acme/loam" {
		t.Errorf("loam = %+v, want the member as the walk found it", loam)
	}
}
