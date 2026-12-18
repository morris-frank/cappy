package app_test

import (
	"context"
	"testing"

	agentrunapp "github.com/morris-frank/cappy/internal/agentrun/app"
)

func TestExplicitProjectWinsOutright(t *testing.T) {
	inf := agentrunapp.ProjectInference{}
	got, err := agentrunapp.ResolveProject(context.Background(), inf, "config", "anything", nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Project != "config" || got.Ambiguous || got.GlobalWorkspace {
		t.Fatalf("got %+v, want explicit project honoured", got)
	}
}

func TestSingleProjectResolvesWithoutAsking(t *testing.T) {
	inf := agentrunapp.ProjectInference{}
	projects := []agentrunapp.Project{{Name: "config"}}
	got, err := agentrunapp.ResolveProject(context.Background(), inf, "", "anything", projects, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Project != "config" || got.Ambiguous || got.GlobalWorkspace {
		t.Fatalf("got %+v, want config resolved without asking", got)
	}
}

// The four cases below are the whole of what "ambiguous" used to cover, and
// only the first is worth a question. The other three differ in how they
// arrive and not in what they mean, so all three resolve the same way.

func TestATieIsTheOnlyAmbiguity(t *testing.T) {
	inf := agentrunapp.ProjectInference{}
	projects := []agentrunapp.Project{{Name: "a", Folders: []string{"/a"}}, {Name: "b", Folders: []string{"/b"}}}
	got, err := agentrunapp.ResolveProject(context.Background(), inf, "", "touch /a and /b", projects, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !got.Ambiguous || got.Project != "" || got.GlobalWorkspace {
		t.Fatalf("got %+v, want Ambiguous=true and no guessed project", got)
	}
	if len(got.Candidates) != 2 {
		t.Fatalf("candidates = %+v, want the two projects that genuinely fit", got.Candidates)
	}
}

func TestATieWithAnAskerIsAsked(t *testing.T) {
	inf := agentrunapp.ProjectInference{}
	projects := []agentrunapp.Project{{Name: "a", Folders: []string{"/a"}}, {Name: "b", Folders: []string{"/b"}}}
	asker := &recordingAsker{choice: "b"}
	got, err := agentrunapp.ResolveProject(context.Background(), inf, "", "touch /a and /b", projects, asker)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Project != "b" || got.Ambiguous || got.GlobalWorkspace {
		t.Fatalf("got %+v, want asker's choice honoured", got)
	}
	if asker.calls != 1 || len(asker.candidates) != 2 {
		t.Fatalf("asked %d times about %+v, want one question over the two projects that fit", asker.calls, asker.candidates)
	}
}

func TestUnclearInferenceIsTheGlobalWorkspace(t *testing.T) {
	// Several projects configured, none of them named in the request: there
	// is no question here whose answer list is the configured projects.
	inf := agentrunapp.ProjectInference{}
	projects := []agentrunapp.Project{{Name: "a", Folders: []string{"/a"}}, {Name: "b", Folders: []string{"/b"}}}
	got, err := agentrunapp.ResolveProject(context.Background(), inf, "", "no path here", projects, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !got.GlobalWorkspace || got.Ambiguous || got.Project != "" {
		t.Fatalf("got %+v, want the global workspace and no project", got)
	}
}

func TestNothingConfiguredIsTheGlobalWorkspace(t *testing.T) {
	// No projects at all. The threshold is 0 here, so inference's empty
	// answer clears it — this is the case that used to travel on as a
	// project named "" and fail at the caller.
	inf := agentrunapp.ProjectInference{}
	got, err := agentrunapp.ResolveProject(context.Background(), inf, "", "anything", nil, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !got.GlobalWorkspace || got.Ambiguous || got.Project != "" {
		t.Fatalf("got %+v, want the global workspace and no project", got)
	}
}

func TestOneWeakMatchIsTheGlobalWorkspace(t *testing.T) {
	// The selector named one project and was not confident. One thing fitting
	// weakly is not a tie: there is nothing to put to a human, and guessing
	// it anyway is the line ResolveProject must not cross.
	inf := agentrunapp.ProjectInference{Selector: weakSelector{project: "a", confidence: 0.4}}
	projects := []agentrunapp.Project{{Name: "a", Folders: []string{"/a"}}, {Name: "b", Folders: []string{"/b"}}}
	got, err := agentrunapp.ResolveProject(context.Background(), inf, "", "maybe a", projects, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !got.GlobalWorkspace || got.Ambiguous || got.Project != "" {
		t.Fatalf("got %+v, want the global workspace rather than the weak match", got)
	}
}

func TestAnAskerIsNotConsultedWithoutATie(t *testing.T) {
	// The mirror of the three cases above: a synchronous asker does not turn
	// "unclear" back into a question, or a caller with a terminal would be
	// asked something a caller without one never is.
	inf := agentrunapp.ProjectInference{}
	projects := []agentrunapp.Project{{Name: "a", Folders: []string{"/a"}}, {Name: "b", Folders: []string{"/b"}}}
	asker := &recordingAsker{choice: "a"}
	got, err := agentrunapp.ResolveProject(context.Background(), inf, "", "no path here", projects, asker)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !got.GlobalWorkspace || asker.calls != 0 {
		t.Fatalf("got %+v after %d asks, want the global workspace and no question", got, asker.calls)
	}
}

// recordingAsker answers, and remembers what it was asked — which candidates
// reach a human is half of what these tests are about.
type recordingAsker struct {
	choice     string
	calls      int
	candidates []string
}

func (r *recordingAsker) AskProject(_ context.Context, _ string, candidates []string) (string, error) {
	r.calls++
	r.candidates = candidates
	return r.choice, nil
}

// weakSelector stands in for an LLM that named one project and was not sure.
type weakSelector struct {
	project    string
	confidence float64
}

func (w weakSelector) SelectProject(context.Context, string, []agentrunapp.Project) (agentrunapp.ProjectDecision, error) {
	return agentrunapp.ProjectDecision{Project: w.project, Confidence: w.confidence, Rationale: "not sure"}, nil
}

func TestTheConfidenceFloorIsTheReferenceImplementations(t *testing.T) {
	// routing.py: "If root is unclear, set confidence below 0.65." A selector
	// at exactly 0.65 is confident enough to act on; just below it is not.
	projects := []agentrunapp.Project{{Name: "a", Folders: []string{"/a"}}, {Name: "b", Folders: []string{"/b"}}}
	for _, tc := range []struct {
		confidence float64
		want       string
	}{{0.65, "a"}, {0.6499, ""}} {
		inf := agentrunapp.ProjectInference{Selector: weakSelector{project: "a", confidence: tc.confidence}}
		got, err := agentrunapp.ResolveProject(context.Background(), inf, "", "maybe a", projects, nil)
		if err != nil {
			t.Fatalf("confidence %v: unexpected error: %v", tc.confidence, err)
		}
		if got.Project != tc.want {
			t.Fatalf("confidence %v: got %+v, want project %q", tc.confidence, got, tc.want)
		}
	}
}
