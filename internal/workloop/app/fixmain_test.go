package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/workloop/app"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

const redHead = "cd5a4273552b6347c748d74f56248bf67099f32d"

type fakeMainRuns struct {
	runs []domain.MainRun
	err  error
}

func (f fakeMainRuns) MainRuns(context.Context, string) ([]domain.MainRun, error) {
	return f.runs, f.err
}

// fakeLibrary is both ports over one list, so a saved task is read back.
type fakeLibrary struct {
	tasks   []domain.SavedTask
	readErr error
	saves   []string
}

func (l *fakeLibrary) SavedTasks(context.Context) ([]domain.SavedTask, error) {
	return l.tasks, l.readErr
}

func (l *fakeLibrary) SaveTask(_ context.Context, title, prompt string) (string, error) {
	l.saves = append(l.saves, prompt)
	l.tasks = append(l.tasks, domain.SavedTask{ID: title, Title: title, Prompt: prompt})
	return title, nil
}

func ciRun(conclusion string, jobs ...domain.RunJob) domain.MainRun {
	return domain.MainRun{
		Path: ".github/workflows/ci.yml", URL: "https://github.com/morris-frank/cappy/actions/runs/39005724329",
		Status: "completed", Conclusion: conclusion, Read: true, Jobs: jobs,
	}
}

var (
	realRun = ciRun("failure", domain.RunJob{Name: "Check", Conclusion: "failure", Steps: []domain.RunStep{
		{Name: "Set up job", Conclusion: "success"},
		{Name: "Run the repository definition of done", Conclusion: "failure"},
	}})
	// The spending limit refused the runner before any check step ran.
	infraRun = ciRun("failure", domain.RunJob{Name: "Check", Conclusion: "failure"})
	// Jobs created and none concluded: nobody can classify it.
	unknownRun = ciRun("cancelled", domain.RunJob{Name: "Check"})
	releaseRun = domain.MainRun{Path: ".github/workflows/release.yml", Status: "completed", Conclusion: "success", Read: true}
)

func TestARealRedHeadSavesOneFixMainTaskNamingRunJobAndStep(t *testing.T) {
	lib := &fakeLibrary{}
	fix := app.FixMain{Runs: fakeMainRuns{runs: []domain.MainRun{releaseRun, realRun}}, Tasks: lib, Saver: lib}

	first := fix.Ensure(context.Background(), redHead)
	second := fix.Ensure(context.Background(), redHead)

	if len(lib.saves) != 1 {
		t.Fatalf("saved %d tasks over two passes, want 1", len(lib.saves))
	}
	if lib.tasks[0].ID != "fix-main-cd5a427" {
		t.Errorf("id = %q", lib.tasks[0].ID)
	}
	for _, want := range []string{redHead, realRun.URL, "Check", "Run the repository definition of done"} {
		if !strings.Contains(lib.saves[0], want) {
			t.Errorf("the task's words do not name %q:\n%s", want, lib.saves[0])
		}
	}
	if !strings.Contains(first, "saved fix-main-cd5a427") || !strings.Contains(second, "already saved") {
		t.Errorf("lines = %q, %q", first, second)
	}
}

// Infra-red, not run and unknown heads save nothing, each said in one line,
// and an unread answer is said as unread and never as green.
func TestAHeadThatIsNotRealRedSavesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		runs fakeMainRuns
		want string
	}{
		"infra":   {fakeMainRuns{runs: []domain.MainRun{infraRun}}, "is infra; no fix-main task"},
		"not run": {fakeMainRuns{runs: []domain.MainRun{releaseRun}}, "no workflow that checks main ran"},
		"unknown": {fakeMainRuns{runs: []domain.MainRun{unknownRun}}, "is unknown; no fix-main task"},
		"unread":  {fakeMainRuns{err: errors.New("github: status 502")}, "unread (github: status 502); its health is unknown, not green"},
	} {
		lib := &fakeLibrary{}
		line := app.FixMain{Runs: tc.runs, Tasks: lib, Saver: lib}.Ensure(context.Background(), redHead)
		if len(lib.saves) != 0 {
			t.Errorf("%s: saved %d tasks", name, len(lib.saves))
		}
		if strings.Contains(line, "\n") || !strings.Contains(line, tc.want) {
			t.Errorf("%s: line = %q, want one line with %q", name, line, tc.want)
		}
	}
}

// A library that could not be read may already hold the task, so a real red
// head saves nothing over it rather than a second fix-main-<sha7>.
func TestAnUnreadLibrarySavesNoFixMainTask(t *testing.T) {
	lib := &fakeLibrary{readErr: errors.New("library: permission denied")}
	line := app.FixMain{Runs: fakeMainRuns{runs: []domain.MainRun{realRun}}, Tasks: lib, Saver: lib}.Ensure(context.Background(), redHead)
	if len(lib.saves) != 0 || !strings.Contains(line, "library is unread") {
		t.Errorf("saved %d, line %q", len(lib.saves), line)
	}
}
