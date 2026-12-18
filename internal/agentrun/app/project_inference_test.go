package app_test

import (
	"context"
	"errors"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/app"
)

func TestInferSingleProjectIsUnambiguous(t *testing.T) {
	inf := app.ProjectInference{}
	got := inf.Infer(context.Background(), "do something", []app.Project{{Name: "config"}})
	if got.Project != "config" || got.Confidence != 1 {
		t.Fatalf("got %+v, want project=config confidence=1", got)
	}
}

func TestInferFallsBackToDeterministicWhenSelectorErrors(t *testing.T) {
	inf := app.ProjectInference{Selector: failingSelector{}}
	projects := []app.Project{
		{Name: "config", Folders: []string{"/home/user/code/config"}},
		{Name: "atlas", Folders: []string{"/home/user/code/atlas"}},
	}
	got := inf.Infer(context.Background(), "fix bug in /home/user/code/atlas/main.go", projects)
	if got.Project != "atlas" {
		t.Fatalf("project = %q, want atlas", got.Project)
	}
}

func TestInferAmbiguousFallbackAsksRatherThanGuesses(t *testing.T) {
	inf := app.ProjectInference{}
	projects := []app.Project{{Name: "a", Folders: []string{"/x"}}, {Name: "b", Folders: []string{"/y"}}}
	got := inf.Infer(context.Background(), "no path mentioned here", projects)
	if got.Confidence != 0 {
		t.Fatalf("confidence = %v, want 0 (ask, never guess)", got.Confidence)
	}
	if len(got.Candidates) != 0 {
		t.Fatalf("candidates = %+v, want none: nothing fitting is not several things fitting", got.Candidates)
	}
}

func TestInferReportsTheCandidatesWhenSeveralProjectsFit(t *testing.T) {
	// A tie is the one low-confidence answer with something to ask about, so
	// it is the one that names who is tied. A caller cannot recompute this
	// without reimplementing inference, which is the thing it must not do.
	inf := app.ProjectInference{}
	projects := []app.Project{
		{Name: "a", Folders: []string{"/x"}},
		{Name: "b", Folders: []string{"/y"}},
		{Name: "c", Folders: []string{"/z"}},
	}
	got := inf.Infer(context.Background(), "move /x/one to /y/two", projects)
	if got.Confidence != 0 || got.Project != "" {
		t.Fatalf("got %+v, want confidence 0 and no project picked out of a tie", got)
	}
	if len(got.Candidates) != 2 || got.Candidates[0] != "a" || got.Candidates[1] != "b" {
		t.Fatalf("candidates = %+v, want exactly the two projects whose folders appear", got.Candidates)
	}
}

type failingSelector struct{}

func (failingSelector) SelectProject(context.Context, string, []app.Project) (app.ProjectDecision, error) {
	return app.ProjectDecision{}, errors.New("selector unavailable")
}
