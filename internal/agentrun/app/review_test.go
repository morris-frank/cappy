package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/app"
)

func reviewFixture() app.PullRequestReview {
	return app.PullRequestReview{
		RepoPath: "/code/acme-example/mario",
		Repo:     "acme-example/mario",
		Number:   221,
		Title:    "Widen the slack capture window",
		URL:      "https://github.com/morris-frank/cappy/pull/221",
	}
}

// A review is an ordinary session launch: the agent runs in the named
// checkout, under the default agent, and it writes the one run every launch
// writes.
func TestReviewPullRequestLaunchesASessionInTheNamedCheckout(t *testing.T) {
	starter, runs := &fakeStarter{}, &fakeRuns{}
	svc := app.Service{Starter: starter, Runs: runs}

	if err := svc.ReviewPullRequest(context.Background(), reviewFixture()); err != nil {
		t.Fatalf("ReviewPullRequest: %v", err)
	}

	if starter.workDir != "/code/acme-example/mario" {
		t.Errorf("ran in %q, want the checkout the caller named", starter.workDir)
	}
	if len(starter.argv) == 0 || starter.argv[0] != app.DefaultReviewAgent {
		t.Errorf("argv is %v, want it to start with %q", starter.argv, app.DefaultReviewAgent)
	}
	if len(runs.runs) != 1 {
		t.Fatalf("wrote %d runs, want exactly 1", len(runs.runs))
	}
}

// The prompt is the review's own words and the argv's last element, so what
// the agent is asked is what a confirming operator was shown.
func TestTheReviewPromptNamesThePullRequestAndBoundsTheWork(t *testing.T) {
	starter, runs := &fakeStarter{}, &fakeRuns{}
	svc := app.Service{Starter: starter, Runs: runs}
	req := reviewFixture()

	if err := svc.ReviewPullRequest(context.Background(), req); err != nil {
		t.Fatalf("ReviewPullRequest: %v", err)
	}

	prompt := starter.prompt
	if prompt != req.Prompt() {
		t.Errorf("the agent was handed %q, want the request's own prompt", prompt)
	}
	for _, want := range []string{"#221", "acme-example/mario", "Widen the slack capture window", req.URL} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt does not name %q:\n%s", want, prompt)
		}
	}
	// The board's whole claim is that it merges nothing and pushes nothing,
	// and the agent it starts is the one thing that could do either.
	for _, want := range []string{"Do not merge it", "do not push"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt does not bound the work with %q:\n%s", want, prompt)
		}
	}
}

// A request that names no pull request, or no checkout to read it from, starts
// nothing: a launch is refused before it becomes a run nobody can explain.
func TestReviewPullRequestRefusesAnUnidentifiedRequest(t *testing.T) {
	for name, req := range map[string]app.PullRequestReview{
		"no number":   {RepoPath: "/code/acme-example/mario"},
		"no checkout": {Number: 221},
	} {
		starter, runs := &fakeStarter{}, &fakeRuns{}
		svc := app.Service{Starter: starter, Runs: runs}

		if err := svc.ReviewPullRequest(context.Background(), req); err == nil {
			t.Errorf("%s: was accepted", name)
		}
		if starter.argv != nil {
			t.Errorf("%s: started %v", name, starter.argv)
		}
		if len(runs.runs) != 0 {
			t.Errorf("%s: wrote %d runs for a launch that never happened", name, len(runs.runs))
		}
	}
}
