package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	linearapp "github.com/morris-frank/cappy/internal/linear/app"
)

// The whole of what an absent credential means: no projector, no error, and
// therefore a save that still happens.
func TestNoCredentialIsNoProjectorRatherThanAFailure(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // so no ~/.env on this machine answers instead
	t.Setenv("CAPPY_LINEAR_API_KEY", "")
	t.Setenv("LINEAR_API_KEY", "")

	if projector := newTaskProjector(); projector != nil {
		t.Fatalf("a projector was built with no credential: %#v", projector)
	}
	if tracker := newTaskTracker(nil); tracker != nil {
		t.Fatalf("a tracker was built with no credential: %#v", tracker)
	}
}

// A key with no team is as unprojectable as no key, and silently so for the
// same reason.
func TestAKeyWithNoTeamIsNoProjectorEither(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CAPPY_LINEAR_API_KEY", "a-key")
	t.Setenv("CAPPY_LINEAR_TEAM", "")
	t.Setenv("LINEAR_TEAM", "")

	if projector := newTaskProjector(); projector != nil {
		t.Fatalf("a projector was built with no team: %#v", projector)
	}
}

func TestBothHalvesConfiguredBuildAProjector(t *testing.T) {
	t.Setenv("CAPPY_LINEAR_API_KEY", "a-key")
	t.Setenv("CAPPY_LINEAR_TEAM", "ENG")

	if newTaskProjector() == nil {
		t.Fatal("no projector with both halves configured")
	}
}

type fakeIssues struct {
	found    bool
	started  []string
	finished []string
	body     string
	issue    linearapp.Issue
	failed   error
}

func (f *fakeIssues) Find(context.Context, string) (linearapp.Issue, bool, error) {
	return linearapp.Issue{ID: "abc"}, f.found, f.failed
}

func (f *fakeIssues) CreateStarted(_ context.Context, _, body string) (linearapp.Issue, error) {
	f.body = body
	f.started = append(f.started, "new")
	return f.issue, nil
}

func (f *fakeIssues) Start(_ context.Context, id string) (linearapp.Issue, error) {
	f.started = append(f.started, id)
	return f.issue, nil
}

func (f *fakeIssues) CreateFinished(_ context.Context, _, body string) (linearapp.Issue, error) {
	f.body = body
	f.finished = append(f.finished, "new")
	return f.issue, nil
}

func (f *fakeIssues) Finish(_ context.Context, id string) (linearapp.Issue, error) {
	f.finished = append(f.finished, id)
	return f.issue, nil
}

func (f *fakeIssues) Create(_ context.Context, _, body string) (linearapp.Issue, error) {
	f.body = body
	return f.issue, nil
}

func (f *fakeIssues) Update(_ context.Context, _, _, body string) (linearapp.Issue, error) {
	f.body = body
	return f.issue, nil
}

// The composition root is where a saved task becomes the other context's
// value, because neither context may name the other's types.
func TestASavedTaskReachesTheTrackerAsItsOwnValue(t *testing.T) {
	issues := &fakeIssues{issue: linearapp.Issue{Identifier: "ENG-7", URL: "https://linear.app/x/ENG-7"}}
	task := agentrundomain.SavedTask{ID: "rerun-the-ci-matrix", Title: "Rerun the CI matrix", Prompt: "rerun it"}

	ref, err := linearTasks{issues: issues}.ProjectTask(context.Background(), task)
	if err != nil {
		t.Fatalf("ProjectTask: %v", err)
	}
	if ref != "ENG-7" {
		t.Fatalf("ref = %q, want the identifier a person types", ref)
	}
	if want := linearapp.Marker("rerun-the-ci-matrix"); !strings.Contains(issues.body, want) {
		t.Fatalf("body %q does not carry %q", issues.body, want)
	}
}

func TestARefusedProjectionIsReportedRatherThanNamedAnIssue(t *testing.T) {
	issues := &fakeIssues{failed: errors.New("boom")}

	ref, err := linearTasks{issues: issues}.ProjectTask(context.Background(), agentrundomain.SavedTask{ID: "a-slug"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if ref != "" {
		t.Fatalf("ref = %q", ref)
	}
}

// A claimed task reaches the tracker under the same marker a save wrote, so the
// issue a save opened is the one a claim moves.
func TestAClaimedTaskMovesTheIssueItsSaveOpened(t *testing.T) {
	issues := &fakeIssues{found: true, issue: linearapp.Issue{Identifier: "ENG-7"}}
	task := agentrundomain.Task{ID: "rerun-the-ci-matrix", Prompt: "rerun it"}

	ref, err := linearTasks{issues: issues}.ProjectStarted(context.Background(), task)
	if err != nil {
		t.Fatalf("ProjectStarted: %v", err)
	}
	if ref != "ENG-7" || len(issues.started) != 1 || issues.started[0] != "abc" {
		t.Fatalf("ref = %q, started = %v", ref, issues.started)
	}
}

// A launch that ended ok moves the same issue, found by the same marker, to
// finished.
func TestAFinishedLaunchMovesTheIssueItsSaveOpened(t *testing.T) {
	issues := &fakeIssues{found: true, issue: linearapp.Issue{Identifier: "ENG-7"}}
	task := agentrundomain.Task{ID: "rerun-the-ci-matrix", Prompt: "rerun it"}

	ref, err := linearTasks{issues: issues}.ProjectFinished(context.Background(), task)
	if err != nil {
		t.Fatalf("ProjectFinished: %v", err)
	}
	if ref != "ENG-7" || len(issues.finished) != 1 || issues.finished[0] != "abc" || len(issues.started) != 0 {
		t.Fatalf("ref = %q, finished = %v, started = %v", ref, issues.finished, issues.started)
	}
}

type fakeLibrary map[string]agentrundomain.SavedTask

func (f fakeLibrary) Get(id string) (agentrundomain.SavedTask, bool, error) {
	if id == "unreadable" {
		return agentrundomain.SavedTask{}, false, errors.New("disk on fire")
	}
	task, ok := f[id]
	return task, ok, nil
}

// A launch carries only its saved task's id, so the tracker reads the origin
// from the library: a task the loop wrote is neither started nor finished in
// the tracker, while a person's task keeps both moves.
func TestALaunchOfALoopTaskMovesNoIssue(t *testing.T) {
	library := fakeLibrary{
		"fix-red-main":  {ID: "fix-red-main", Origin: agentrundomain.OriginLoop},
		"a-person-said": {ID: "a-person-said", Origin: agentrundomain.OriginTerminal},
	}
	issues := &fakeIssues{found: true, issue: linearapp.Issue{Identifier: "ENG-7"}}
	tracker := linearTasks{issues: issues, library: library}
	ctx := context.Background()

	for _, move := range []func(context.Context, agentrundomain.Task) (string, error){tracker.ProjectStarted, tracker.ProjectFinished} {
		if ref, err := move(ctx, agentrundomain.Task{ID: "fix-red-main", Prompt: "fix it"}); err != nil || ref != "" {
			t.Fatalf("loop task: ref = %q, err = %v", ref, err)
		}
	}
	if len(issues.started)+len(issues.finished) != 0 {
		t.Fatalf("a loop task moved an issue: started %v, finished %v", issues.started, issues.finished)
	}

	for _, move := range []func(context.Context, agentrundomain.Task) (string, error){tracker.ProjectStarted, tracker.ProjectFinished} {
		if ref, err := move(ctx, agentrundomain.Task{ID: "a-person-said", Prompt: "do it"}); err != nil || ref != "ENG-7" {
			t.Fatalf("person's task: ref = %q, err = %v", ref, err)
		}
	}
	if len(issues.started) != 1 || len(issues.finished) != 1 {
		t.Fatalf("a person's task: started %v, finished %v", issues.started, issues.finished)
	}
}

// A library that cannot be read leaves the origin unknown, and unknown is not
// "a person's": the move is refused and said, never guessed.
func TestAnUnreadableLibraryRefusesTheMove(t *testing.T) {
	issues := &fakeIssues{found: true}
	tracker := linearTasks{issues: issues, library: fakeLibrary{}}

	if _, err := tracker.ProjectStarted(context.Background(), agentrundomain.Task{ID: "unreadable"}); err == nil {
		t.Fatal("expected the unread origin to refuse the move")
	}
	if len(issues.started) != 0 {
		t.Fatalf("moved anyway: %v", issues.started)
	}
}

// A saved task the loop wrote reaches no issue on save either.
func TestSavingALoopTaskCreatesNoIssue(t *testing.T) {
	issues := &fakeIssues{}
	task := agentrundomain.SavedTask{ID: "fix-red-main", Title: "Fix red main", Prompt: "fix it", Origin: agentrundomain.OriginLoop}

	ref, err := linearTasks{issues: issues}.ProjectTask(context.Background(), task)
	if err != nil || ref != "" || issues.body != "" {
		t.Fatalf("ref = %q, err = %v, body = %q", ref, err, issues.body)
	}
}
