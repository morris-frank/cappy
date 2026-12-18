package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/linear/app"
	"github.com/morris-frank/cappy/internal/platform/kernel/savedtask"
)

type fakeIssues struct {
	found    app.Issue
	exists   bool
	findErr  error
	marker   string
	created  []string
	updated  []string
	started  []string
	finished []string
	lastBody string
}

func (f *fakeIssues) Find(_ context.Context, marker string) (app.Issue, bool, error) {
	f.marker = marker
	return f.found, f.exists, f.findErr
}

func (f *fakeIssues) Create(_ context.Context, title, body string) (app.Issue, error) {
	f.created = append(f.created, title)
	f.lastBody = body
	return app.Issue{ID: "new", Identifier: "ENG-2", URL: "https://linear.app/x/ENG-2"}, nil
}

func (f *fakeIssues) Update(_ context.Context, id, title, body string) (app.Issue, error) {
	f.updated = append(f.updated, id+":"+title)
	f.lastBody = body
	return app.Issue{ID: id, Identifier: "ENG-1", URL: "https://linear.app/x/ENG-1"}, nil
}

func (f *fakeIssues) CreateStarted(_ context.Context, title, body string) (app.Issue, error) {
	f.created = append(f.created, title)
	f.started = append(f.started, "new")
	f.lastBody = body
	return app.Issue{ID: "new", Identifier: "ENG-2", URL: "https://linear.app/x/ENG-2"}, nil
}

func (f *fakeIssues) Start(_ context.Context, id string) (app.Issue, error) {
	f.started = append(f.started, id)
	return app.Issue{ID: id, Identifier: "ENG-1", URL: "https://linear.app/x/ENG-1"}, nil
}

func (f *fakeIssues) CreateFinished(_ context.Context, title, body string) (app.Issue, error) {
	f.created = append(f.created, title)
	f.finished = append(f.finished, "new")
	f.lastBody = body
	return app.Issue{ID: "new", Identifier: "ENG-2", URL: "https://linear.app/x/ENG-2"}, nil
}

func (f *fakeIssues) Finish(_ context.Context, id string) (app.Issue, error) {
	f.finished = append(f.finished, id)
	return app.Issue{ID: id, Identifier: "ENG-1", URL: "https://linear.app/x/ENG-1"}, nil
}

func task() app.Task {
	return app.Task{Slug: "rerun-the-ci-matrix", Title: "Rerun the CI matrix", Prompt: "rerun it"}
}

func TestATaskNothingHoldsYetIsCreated(t *testing.T) {
	issues := &fakeIssues{}
	issue, err := app.NewProjector(issues).Project(context.Background(), task())
	if err != nil {
		t.Fatalf("Project: %v", err)
	}
	if len(issues.created) != 1 || len(issues.updated) != 0 {
		t.Fatalf("expected one create and no update, got %v / %v", issues.created, issues.updated)
	}
	if issue.Identifier != "ENG-2" {
		t.Fatalf("identifier = %q", issue.Identifier)
	}
}

func TestTheSameTaskProjectedAgainAdaptsTheIssueItAlreadyHas(t *testing.T) {
	issues := &fakeIssues{found: app.Issue{ID: "abc"}, exists: true}
	if _, err := app.NewProjector(issues).Project(context.Background(), task()); err != nil {
		t.Fatalf("Project: %v", err)
	}
	if len(issues.created) != 0 {
		t.Fatalf("a second issue was created: %v", issues.created)
	}
	if len(issues.updated) != 1 || !strings.HasPrefix(issues.updated[0], "abc:") {
		t.Fatalf("updated = %v", issues.updated)
	}
}

// The match is the slug cappy wrote and nothing about the words, which is what
// keeps it a string comparison rather than a resemblance.
func TestTheIssueIsLookedUpByTheTasksOwnSlug(t *testing.T) {
	issues := &fakeIssues{}
	if _, err := app.NewProjector(issues).Project(context.Background(), task()); err != nil {
		t.Fatalf("Project: %v", err)
	}
	if issues.marker != app.Marker("rerun-the-ci-matrix") {
		t.Fatalf("marker = %q", issues.marker)
	}
	if !strings.Contains(issues.marker, "rerun-the-ci-matrix") || strings.Contains(issues.marker, "Rerun the CI matrix") {
		t.Fatalf("the marker is the slug and not the title: %q", issues.marker)
	}
}

// The body written and the marker searched for must be the same string, or the
// second projection of a task creates a second issue.
func TestTheBodyCarriesTheMarkerTheSearchLooksFor(t *testing.T) {
	issues := &fakeIssues{}
	if _, err := app.NewProjector(issues).Project(context.Background(), task()); err != nil {
		t.Fatalf("Project: %v", err)
	}
	if !strings.Contains(issues.lastBody, app.Marker("rerun-the-ci-matrix")) {
		t.Fatalf("body = %q", issues.lastBody)
	}
	if !strings.HasPrefix(issues.lastBody, "rerun it") {
		t.Fatalf("the request is what a reader reads first: %q", issues.lastBody)
	}
}

func TestAFailedLookupCreatesNothing(t *testing.T) {
	issues := &fakeIssues{findErr: errors.New("boom")}
	if _, err := app.NewProjector(issues).Project(context.Background(), task()); err == nil {
		t.Fatal("expected an error")
	}
	if len(issues.created) != 0 {
		t.Fatalf("created %v after a failed lookup", issues.created)
	}
}

// A claimed task that was saved first already has an issue: it is moved, and
// its words are left as the save wrote them.
func TestAClaimedTaskMovesTheIssueItAlreadyHasToStarted(t *testing.T) {
	issues := &fakeIssues{found: app.Issue{ID: "abc"}, exists: true}
	if _, err := app.NewProjector(issues).Start(context.Background(), task()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if len(issues.started) != 1 || issues.started[0] != "abc" {
		t.Fatalf("started = %v", issues.started)
	}
	if len(issues.created) != 0 || len(issues.updated) != 0 {
		t.Fatalf("a claim rewrote or created: %v / %v", issues.created, issues.updated)
	}
	if issues.marker != app.Marker("rerun-the-ci-matrix") {
		t.Fatalf("marker = %q", issues.marker)
	}
}

func TestAClaimedTaskNothingHoldsIsCreatedAlreadyStarted(t *testing.T) {
	issues := &fakeIssues{}
	if _, err := app.NewProjector(issues).Start(context.Background(), task()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if len(issues.created) != 1 || len(issues.started) != 1 {
		t.Fatalf("created %v, started %v", issues.created, issues.started)
	}
	if !strings.Contains(issues.lastBody, app.Marker("rerun-the-ci-matrix")) {
		t.Fatalf("body = %q", issues.lastBody)
	}
}

// A launch that ended ok moves the issue it started, found by the marker, and
// rewrites nothing.
func TestAFinishedTaskMovesTheIssueItAlreadyHasToCompleted(t *testing.T) {
	issues := &fakeIssues{found: app.Issue{ID: "abc"}, exists: true}
	if _, err := app.NewProjector(issues).Finish(context.Background(), task()); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if len(issues.finished) != 1 || issues.finished[0] != "abc" {
		t.Fatalf("finished = %v", issues.finished)
	}
	if len(issues.created) != 0 || len(issues.updated) != 0 || len(issues.started) != 0 {
		t.Fatalf("a finish rewrote, created or restarted: %v / %v / %v", issues.created, issues.updated, issues.started)
	}
	if issues.marker != app.Marker("rerun-the-ci-matrix") {
		t.Fatalf("marker = %q", issues.marker)
	}
}

func TestAFinishedTaskNothingHoldsIsCreatedAlreadyCompleted(t *testing.T) {
	issues := &fakeIssues{}
	if _, err := app.NewProjector(issues).Finish(context.Background(), task()); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if len(issues.created) != 1 || len(issues.finished) != 1 {
		t.Fatalf("created %v, finished %v", issues.created, issues.finished)
	}
	if !strings.Contains(issues.lastBody, app.Marker("rerun-the-ci-matrix")) {
		t.Fatalf("body = %q", issues.lastBody)
	}
}

// A task the work loop wrote is the loop's own bookkeeping, not a request a
// person made, so it reaches no issue: none is looked up, created or moved,
// and an issue projected before this rule is left exactly where it is.
func TestATaskTheLoopWroteIsNeverProjected(t *testing.T) {
	ctx := context.Background()
	for _, origin := range []savedtask.Origin{savedtask.OriginLoop, savedtask.OriginLoop.By("mario")} {
		issues := &fakeIssues{exists: true, found: app.Issue{ID: "old"}}
		task := app.Task{Slug: "fix-red-main", Title: "Fix red main", Prompt: "fix it", Origin: origin}
		p := app.NewProjector(issues)

		for name, project := range map[string]func(context.Context, app.Task) (app.Issue, error){
			"Project": p.Project, "Start": p.Start, "Finish": p.Finish,
		} {
			issue, err := project(ctx, task)
			if err != nil || issue != (app.Issue{}) {
				t.Fatalf("%s(%s) = %+v, %v; want no issue and no error", name, origin, issue, err)
			}
		}
		if issues.marker != "" || len(issues.created)+len(issues.updated)+len(issues.started)+len(issues.finished) != 0 {
			t.Fatalf("origin %s touched the tracker: %+v", origin, issues)
		}
	}
}

// Every origin a person writes through keeps its issue and its moves, and so
// does a task whose origin was never recorded: unknown is not the loop.
func TestATaskAPersonWroteIsStillProjected(t *testing.T) {
	ctx := context.Background()
	for _, origin := range []savedtask.Origin{
		savedtask.OriginUnknown, savedtask.OriginTerminal, savedtask.OriginMicrophone,
		savedtask.OriginBoard, savedtask.OriginTelegram, savedtask.OriginChatReply,
		savedtask.OriginAPI.By("someone"), savedtask.OriginSlack.By("someone"),
	} {
		issues := &fakeIssues{}
		task := app.Task{Slug: "a-request", Title: "A request", Prompt: "do it", Origin: origin}
		p := app.NewProjector(issues)
		if _, err := p.Project(ctx, task); err != nil {
			t.Fatalf("Project(%s): %v", origin, err)
		}
		if _, err := p.Start(ctx, task); err != nil {
			t.Fatalf("Start(%s): %v", origin, err)
		}
		if _, err := p.Finish(ctx, task); err != nil {
			t.Fatalf("Finish(%s): %v", origin, err)
		}
		if len(issues.created) != 3 || len(issues.started) != 1 || len(issues.finished) != 1 {
			t.Fatalf("origin %q: created %v, started %v, finished %v", origin, issues.created, issues.started, issues.finished)
		}
	}
}
