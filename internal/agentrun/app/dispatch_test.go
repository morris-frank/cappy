package app_test

import (
	"context"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/app"
)

func dispatchFixture(request string) app.DispatchRequest {
	return app.DispatchRequest{
		Request:       request,
		Projects:      []app.ProjectConfig{{Name: "mario", Folders: []string{"/code/mario"}}},
		WorkspaceRoot: "/code",
	}
}

// The press is the confirmation: a dispatch resolves and launches in one act,
// with no composition to confirm and no queue entry in between.
func TestADispatchLaunchesInTheResolvedProjectWithoutBeingConfirmed(t *testing.T) {
	starter, runs := &fakeStarter{}, &fakeRuns{}
	svc := app.Service{Starter: starter, Runs: runs}

	outcome, err := svc.Dispatch(context.Background(), dispatchFixture("fix the board in mario"))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if !outcome.Launched || outcome.Project != "mario" {
		t.Fatalf("outcome = %+v, want a launch in mario", outcome)
	}
	if starter.workDir != "/code/mario" {
		t.Errorf("ran in %q, want the project's root folder", starter.workDir)
	}
	if prompt := starter.prompt; prompt != "fix the board in mario" {
		t.Errorf("the agent was handed %q, want the dictated words", prompt)
	}
	if len(runs.runs) != 1 {
		t.Fatalf("wrote %d runs, want exactly one per launch", len(runs.runs))
	}
}

// Work belonging to no configured project runs at the workspace root, which
// the caller supplies: agentrun reports an outcome and never reads a path out
// of the environment.
func TestADispatchThatMatchesNoProjectRunsAtTheWorkspaceRoot(t *testing.T) {
	starter, runs := &fakeStarter{}, &fakeRuns{}
	svc := app.Service{Starter: starter, Runs: runs}

	req := dispatchFixture("something about nothing configured")
	req.Projects = nil
	outcome, err := svc.Dispatch(context.Background(), req)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if !outcome.Launched || !outcome.GlobalWorkspace || outcome.Project != "" {
		t.Fatalf("outcome = %+v, want a launch at the workspace root", outcome)
	}
	if starter.workDir != "/code" {
		t.Errorf("ran in %q, want the workspace root the caller named", starter.workDir)
	}
	if len(runs.runs) != 1 {
		t.Fatalf("wrote %d runs, want exactly one per launch", len(runs.runs))
	}
}

// A genuine tie is refused and reported, never guessed: two projects fitting
// one dictation is the one question cappy cannot settle, and there is nobody
// to ask synchronously on either surface this is bound to.
func TestAnAmbiguousDispatchIsRefusedWithItsCandidatesAndLaunchesNothing(t *testing.T) {
	starter, runs := &fakeStarter{}, &fakeRuns{}
	svc := app.Service{Starter: starter, Runs: runs}

	req := dispatchFixture("touch /a and /b")
	req.Projects = []app.ProjectConfig{
		{Name: "a", Folders: []string{"/a"}},
		{Name: "b", Folders: []string{"/b"}},
	}
	outcome, err := svc.Dispatch(context.Background(), req)
	if err != nil {
		t.Fatalf("a tie is an outcome and not an error: %v", err)
	}
	if outcome.Launched || !outcome.Refused {
		t.Fatalf("outcome = %+v, want a reported refusal", outcome)
	}
	if len(outcome.Candidates) != 2 || outcome.Refusal == "" {
		t.Errorf("outcome = %+v, want both candidates named and a reason to report", outcome)
	}
	if starter.argv != nil {
		t.Errorf("started %v for a request nothing resolved", starter.argv)
	}
	if len(runs.runs) != 0 {
		t.Errorf("wrote %d runs for a launch that never happened", len(runs.runs))
	}
}

// Every press ends in something observable. Nothing to dispatch is a refusal
// carrying a reason rather than a silent return, because a dispatch that did
// nothing quietly reads exactly like one whose agent is still thinking.
func TestAnEmptyDispatchIsARefusalAndNotSilence(t *testing.T) {
	starter, runs := &fakeStarter{}, &fakeRuns{}
	svc := app.Service{Starter: starter, Runs: runs}

	outcome, err := svc.Dispatch(context.Background(), dispatchFixture("   "))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if outcome.Launched || !outcome.Refused || outcome.Refusal == "" {
		t.Fatalf("outcome = %+v, want a refusal with a reason", outcome)
	}
	if len(runs.runs) != 0 {
		t.Errorf("wrote %d runs for a launch that never happened", len(runs.runs))
	}
}

// A caller that cannot say where the workspace is cannot dispatch: guessing a
// directory is how a request runs somewhere nobody named.
func TestADispatchWithNoWorkspaceRootIsRefusedAsAnError(t *testing.T) {
	starter, runs := &fakeStarter{}, &fakeRuns{}
	svc := app.Service{Starter: starter, Runs: runs}

	req := dispatchFixture("anything")
	req.WorkspaceRoot = ""
	if _, err := svc.Dispatch(context.Background(), req); err == nil {
		t.Fatal("was accepted with no workspace root")
	}
	if starter.argv != nil {
		t.Errorf("started %v", starter.argv)
	}
	if len(runs.runs) != 0 {
		t.Errorf("wrote %d runs for a launch that never happened", len(runs.runs))
	}
}

// A project resolved with no folder to run in is refused by name rather than
// launched somewhere nobody configured.
func TestADispatchToAProjectWithNoFolderIsRefused(t *testing.T) {
	starter, runs := &fakeStarter{}, &fakeRuns{}
	svc := app.Service{Starter: starter, Runs: runs}

	req := dispatchFixture("fix the board in mario")
	req.Projects = []app.ProjectConfig{{Name: "mario"}}
	outcome, err := svc.Dispatch(context.Background(), req)
	if err != nil {
		t.Fatalf("a missing folder is an outcome and not an error: %v", err)
	}
	if outcome.Launched || !outcome.Refused || outcome.Refusal != "project mario has no configured folder to run in" {
		t.Fatalf("outcome = %+v, want a refusal naming the project", outcome)
	}
	if starter.argv != nil || len(runs.runs) != 0 {
		t.Errorf("started %v and wrote %d runs for a launch that never happened", starter.argv, len(runs.runs))
	}
}

type fakeJudge struct {
	research bool
	declined string
	asked    string
}

func (j *fakeJudge) Judge(_ context.Context, request string) (bool, string) {
	j.asked = request
	return j.research, j.declined
}

func knowledgeFixture(request string, judge app.KnowledgeJudge) app.DispatchRequest {
	req := dispatchFixture(request)
	req.Projects = append(req.Projects, app.ProjectConfig{Name: "acme/notes", Folders: []string{"/code/acme/notes"}})
	req.Knowledge = judge
	req.KnowledgeProject = "acme/notes"
	return req
}

// A research question goes to the knowledge repository, even when its words name a
// codebase the ordinary resolution would have picked.
func TestAResearchQuestionIsDispatchedToTheVault(t *testing.T) {
	starter, runs := &fakeStarter{}, &fakeRuns{}
	svc := app.Service{Starter: starter, Runs: runs}
	judge := &fakeJudge{research: true}

	outcome, err := svc.Dispatch(context.Background(), knowledgeFixture("What's the newest SOTA research on Fusarium treatments?", judge))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if !outcome.Launched || outcome.Project != "acme/notes" || outcome.Note != "" {
		t.Fatalf("outcome = %+v, want a launch in the knowledge repository with nothing to say", outcome)
	}
	if starter.workDir != "/code/acme/notes" {
		t.Errorf("ran in %q, want the knowledge repository", starter.workDir)
	}
	if judge.asked != "What's the newest SOTA research on Fusarium treatments?" {
		t.Errorf("the judge was asked %q, want the words", judge.asked)
	}
}

// Words the judge calls work resolve exactly as they did without it.
func TestNonResearchWordsResolveAsBefore(t *testing.T) {
	starter, runs := &fakeStarter{}, &fakeRuns{}
	svc := app.Service{Starter: starter, Runs: runs}

	outcome, err := svc.Dispatch(context.Background(), knowledgeFixture("fix the board in /code/mario", &fakeJudge{}))
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if !outcome.Launched || outcome.Project != "mario" || outcome.Note != "" {
		t.Fatalf("outcome = %+v, want the ordinary launch in mario and no note", outcome)
	}
}

// No key, a refusal, low confidence, or a knowledge repository outside the scope each fall
// back to the ordinary resolution — its tie refusal included — and say why.
func TestAnUnjudgedOrUnlaunchableResearchQuestionFallsBackAndSaysWhy(t *testing.T) {
	for _, tc := range []struct {
		name      string
		judge     *fakeJudge
		dropVault bool
		want      string
	}{
		{"no key", &fakeJudge{declined: "no OpenRouter key configured"}, false, "no OpenRouter key"},
		{"a refusal", &fakeJudge{declined: "openrouter: 502"}, false, "502"},
		{"low confidence", &fakeJudge{declined: "the words were not clearly a research question or work"}, false, "not clearly"},
		{"the knowledge repository is not launchable", &fakeJudge{research: true}, true, "not a launchable member"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			starter, runs := &fakeStarter{}, &fakeRuns{}
			svc := app.Service{Starter: starter, Runs: runs}

			req := knowledgeFixture("research Fusarium in /a and /b", tc.judge)
			req.Projects = []app.ProjectConfig{
				{Name: "a", Folders: []string{"/a"}},
				{Name: "b", Folders: []string{"/b"}},
			}
			if !tc.dropVault {
				req.Projects = append(req.Projects, app.ProjectConfig{Name: "acme/notes", Folders: []string{"/v"}})
			}
			outcome, err := svc.Dispatch(context.Background(), req)
			if err != nil {
				t.Fatalf("Dispatch: %v", err)
			}
			if !outcome.Refused || len(outcome.Candidates) != 2 {
				t.Fatalf("outcome = %+v, want the ordinary tie refusal", outcome)
			}
			if !strings.Contains(outcome.Note, tc.want) {
				t.Errorf("Note = %q, want it to name %q", outcome.Note, tc.want)
			}
			if starter.argv != nil {
				t.Errorf("started %v on a tie", starter.argv)
			}
		})
	}
}

// A dispatch carrying a saved task's slug is projected as a task picked from
// chat's /tasks is, which is how a fired schedule reaches its Linear issue.
func TestADispatchOfASavedTaskIsProjectedAsTheTask(t *testing.T) {
	tracker := &fakeTracker{}
	svc := app.Service{Starter: &fakeStarter{}, Runs: &fakeRuns{}, Tracker: tracker}
	req := dispatchFixture("fix the board in mario")
	req.SavedTask = "fix-the-board"

	if _, err := svc.Dispatch(context.Background(), req); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if len(tracker.seen) == 0 || tracker.seen[0] != "started fix-the-board" {
		t.Errorf("tracker saw %v, want the saved task started", tracker.seen)
	}
}

// A dispatch somebody will read the report of asks for a session and may ask
// a question, exactly as a launch picked from chat's /tasks does.
func TestADispatchThatReportsBackMintsASessionAndMayAsk(t *testing.T) {
	starter := &fakeStarter{}
	svc := app.Service{Starter: starter, Runs: &fakeRuns{}}
	var got []app.Resume
	req := dispatchFixture("fix the board in mario")
	req.MayAsk = true
	req.OnResume = func(r app.Resume) { got = append(got, r) }

	if _, err := svc.Dispatch(context.Background(), req); err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if len(got) != 1 || got[0].Session == "" || got[0].Dir != "/code/mario" {
		t.Fatalf("OnResume = %+v, want one session in the project's folder", got)
	}
	if prompt := starter.prompt; !strings.HasPrefix(prompt, "fix the board in mario") || !strings.Contains(prompt, "QUESTION:") {
		t.Errorf("prompt = %q, want the words followed by how to ask", prompt)
	}
}
